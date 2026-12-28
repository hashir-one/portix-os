package samsung

import (
	"archive/tar"
	"bytes"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestValidateBootImageMagic(t *testing.T) {
	tmp := t.TempDir()
	good := filepath.Join(tmp, "twrp.img")
	bad := filepath.Join(tmp, "error.img")
	_ = os.WriteFile(good, append([]byte("ANDROID!"), make([]byte, 64)...), 0644)
	_ = os.WriteFile(bad, []byte("<!DOCTYPE html>404"), 0644)

	if err := ValidateBootImageMagic(good); err != nil {
		t.Fatalf("expected valid ANDROID! image: %v", err)
	}
	if err := ValidateBootImageMagic(bad); err == nil {
		t.Fatal("expected rejection of HTML error page")
	}
}

func TestPackTWRPTar(t *testing.T) {
	tmp := t.TempDir()
	img := filepath.Join(tmp, "twrp.img")
	tarPath := filepath.Join(tmp, "twrp.tar")
	payload := append([]byte("ANDROID!"), bytes.Repeat([]byte{0x42}, 512)...)
	_ = os.WriteFile(img, payload, 0644)

	if err := PackTWRPTar(img, tarPath); err != nil {
		t.Fatalf("PackTWRPTar: %v", err)
	}
	f, err := os.Open(tarPath)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	tr := tar.NewReader(f)
	hdr, err := tr.Next()
	if err != nil || hdr.Name != "recovery.img" {
		t.Fatalf("expected recovery.img tar entry, got hdr=%+v err=%v", hdr, err)
	}
	got, _ := io.ReadAll(tr)
	if !bytes.Equal(got, payload) {
		t.Fatal("tar payload mismatch")
	}
}

func TestParsePITForPartitionAndDriverClass(t *testing.T) {
	pit := `--- Entry #10 ---
Partition Name: BOOT
Flash Filename: boot.img
--- Entry #11 ---
Partition Name: RECOVERY
Flash Filename: recovery.img
`
	found, file := ParsePITForPartition(pit, "RECOVERY")
	if !found || file != "recovery.img" {
		t.Fatalf("unexpected PIT parse: found=%v file=%s", found, file)
	}
	if ClassifyDriverService("WinUSB") != "winusb" {
		t.Fatal("expected winusb")
	}
	if ClassifyDriverService("dg_ssudbus") != "samsung" {
		t.Fatal("expected samsung")
	}
}
