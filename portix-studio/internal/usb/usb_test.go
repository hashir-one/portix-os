package usb

import (
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

func TestSafetyRejectsInternalAndDriftedDisks(t *testing.T) {
	cases := []struct {
		name string
		disk DiskInfo
		want bool
	}{
		{"NVMe internal", DiskInfo{Number: 0, BusType: "NVMe", SizeBytes: 512 << 30}, false},
		{"SATA internal", DiskInfo{Number: 1, BusType: "SATA", SizeBytes: 1 << 40}, false},
		{"System flag", DiskInfo{Number: 2, BusType: "USB", IsSystem: true, SizeBytes: 32 << 30}, false},
		{"Boot flag", DiskInfo{Number: 2, BusType: "USB", IsBoot: true, SizeBytes: 32 << 30}, false},
		{"C drive mounted", DiskInfo{Number: 2, BusType: "USB", DriveLetters: []string{"C"}, SizeBytes: 32 << 30}, false},
		{"ReadOnly USB", DiskInfo{Number: 2, BusType: "USB", IsReadOnly: true, SizeBytes: 32 << 30}, false},
		{"Valid USB", DiskInfo{Number: 2, BusType: "USB", DriveLetters: []string{"E"}, SizeBytes: 32 << 30, UniqueID: "UID-123"}, true},
	}
	for _, tc := range cases {
		res := EvaluateDiskSafety(tc.disk)
		if res.Allowed != tc.want {
			t.Errorf("%s: got Allowed=%v (%s), want %v", tc.name, res.Allowed, res.BlockReason, tc.want)
		}
	}

	valid := DiskInfo{Number: 2, BusType: "USB", DriveLetters: []string{"E"}, SizeBytes: 32 << 30, UniqueID: "UID-123"}
	if err := ValidateTargetDisk(valid, 1<<30, "UID-999", 32<<30); err == nil {
		t.Fatal("must reject UniqueId drift")
	}
	if err := ValidateTargetDisk(valid, 64<<30, "UID-123", 32<<30); err == nil {
		t.Fatal("must reject undersized USB drive")
	}
	if err := ValidateTargetDisk(valid, 1<<30, "UID-123", 32<<30); err != nil {
		t.Fatalf("expected valid USB disk pass: %v", err)
	}
}

func TestMBRAndLegacyBIOSFlags(t *testing.T) {
	mbr := make([]byte, 512)
	mbr[446] = 0x00 // inactive P1
	mbr[446+4] = 0x0C
	binary.LittleEndian.PutUint32(mbr[446+8:446+12], 2048)
	binary.LittleEndian.PutUint32(mbr[446+12:446+16], 1024000)
	mbr[462] = 0x80 // stray active P2
	mbr[510] = 0x55
	mbr[511] = 0xAA

	patched, changed, err := EnsureLegacyBIOSFlags(mbr, true)
	if err != nil || !changed {
		t.Fatalf("expected MBR patch: changed=%v err=%v", changed, err)
	}
	if patched[446] != 0x80 || patched[462] != 0x00 {
		t.Fatalf("active flag fix failed: P1=0x%x P2=0x%x", patched[446], patched[462])
	}
	if binary.LittleEndian.Uint32(patched[440:444]) == 0 {
		t.Fatal("expected old-BIOS non-zero disk signature")
	}
}

func TestInspectHybridPortableAndStreamVerify(t *testing.T) {
	tmp := t.TempDir()

	// Build synthetic Portable dual-partition image (FAT32 + Linux ext4) compressed as .img.gz
	raw := make([]byte, 128*1024)
	raw[446] = 0x80
	raw[446+4] = 0x0C // FAT32 LBA
	binary.LittleEndian.PutUint32(raw[446+8:446+12], 2048)
	binary.LittleEndian.PutUint32(raw[446+12:446+16], 1048576)
	raw[462+4] = 0x83 // Linux ext4
	binary.LittleEndian.PutUint32(raw[462+8:462+12], 1050624)
	binary.LittleEndian.PutUint32(raw[462+12:462+16], 2097152)
	raw[510] = 0x55
	raw[511] = 0xAA

	gzPath := filepath.Join(tmp, "portix-portable.img.gz")
	f, _ := os.Create(gzPath)
	gw := gzip.NewWriter(f)
	_, _ = gw.Write(raw)
	_ = gw.Close()
	_ = f.Close()

	ins, err := InspectImage(gzPath)
	if err != nil {
		t.Fatalf("InspectImage: %v", err)
	}
	if !ins.IsPortableDual || ins.Compression != "gzip" || ins.RecommendedMode != "portable_mbr" {
		t.Fatalf("unexpected inspection: %+v", ins)
	}

	// Stream dry-run + SHA-256 read-back
	rc, _, err := OpenImageStream(gzPath)
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	var dst bytes.Buffer
	written, sha, err := WriteStreamAligned(rc, &dst, 64*1024, 512, true, true, nil)
	if err != nil || written != int64(len(raw)) {
		t.Fatalf("WriteStreamAligned: written=%d err=%v", written, err)
	}
	got, ok, err := HashReadBack(bytes.NewReader(dst.Bytes()), written, sha, 64*1024, nil)
	if err != nil || !ok {
		t.Fatalf("HashReadBack mismatch: got=%s exp=%s err=%v", got, sha, err)
	}
}

func TestInspectIsohybrid(t *testing.T) {
	tmp := t.TempDir()
	iso := make([]byte, 128*1024)
	iso[446] = 0x80
	iso[446+4] = 0x17
	binary.LittleEndian.PutUint32(iso[446+12:446+16], 100000)
	iso[510] = 0x55
	iso[511] = 0xAA
	copy(iso[0x8001:], "CD001")
	copy(iso[0x8801:], "CD001")
	copy(iso[0x8807:], "EL TORITO SPECIFICATION")
	p := filepath.Join(tmp, "test.iso")
	_ = os.WriteFile(p, iso, 0644)

	ins, err := InspectImage(p)
	if err != nil {
		t.Fatal(err)
	}
	if !ins.IsIsohybrid || !ins.HasElTorito || ins.RecommendedMode != "dd_raw" {
		t.Fatalf("expected isohybrid detection, got %+v", ins)
	}
}

func TestInspectWindowsISOMultiExtentLargeWIM(t *testing.T) {
	tmp := t.TempDir()
	// Sectors: 16=PVD (0x8000), 20=root dir, 21=SOURCES dir
	iso := make([]byte, 24*2048)
	copy(iso[0x8001:], "CD001")
	// Root directory record at PVD offset 156 (0x809C)
	iso[0x809C] = 34
	binary.LittleEndian.PutUint32(iso[0x809C+2:0x809C+6], 20)
	binary.LittleEndian.PutUint32(iso[0x809C+10:0x809C+14], 2048)

	// Root dir sector 20 contains "SOURCES"
	rOff := 20 * 2048
	iso[rOff] = 34 + 7
	binary.LittleEndian.PutUint32(iso[rOff+2:rOff+6], 21)
	binary.LittleEndian.PutUint32(iso[rOff+10:rOff+14], 2048)
	iso[rOff+32] = 7
	copy(iso[rOff+33:], "SOURCES")

	// SOURCES dir sector 21 contains two multi-extent INSTALL.WIM;1 entries (3 GiB + 2 GiB = 5 GiB)
	sOff := 21 * 2048
	writeRec := func(pos int, name string, lba uint32, sz uint32) int {
		rl := 34 + len(name)
		iso[pos] = byte(rl)
		binary.LittleEndian.PutUint32(iso[pos+2:pos+6], lba)
		binary.LittleEndian.PutUint32(iso[pos+10:pos+14], sz)
		iso[pos+32] = byte(len(name))
		copy(iso[pos+33:], name)
		return pos + rl
	}
	next := writeRec(sOff, "INSTALL.WIM;1", 100, 3<<30)
	writeRec(next, "INSTALL.WIM;1", 200, 2<<30)

	p := filepath.Join(tmp, "win11.iso")
	_ = os.WriteFile(p, iso, 0644)

	ins, err := InspectImage(p)
	if err != nil {
		t.Fatal(err)
	}
	if !ins.IsWindowsISO || !ins.HasLargeWIM || ins.RecommendedMode != "uefi_ntfs_v11" {
		t.Fatalf("expected large Windows ISO detection, got %+v", ins)
	}
}
