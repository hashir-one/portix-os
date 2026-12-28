package usb

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// MBREntry represents one 16-byte primary MBR partition entry.
type MBREntry struct {
	BootFlag byte
	Type     byte
	StartLBA uint32
	Sectors  uint32
}

// ParseMBR reads the 4 primary partition entries and validates 0x55AA signature.
func ParseMBR(sector0 []byte) (entries [4]MBREntry, diskSig uint32, valid bool) {
	if len(sector0) < 512 {
		return entries, 0, false
	}
	if sector0[510] != 0x55 || sector0[511] != 0xAA {
		return entries, 0, false
	}
	diskSig = binary.LittleEndian.Uint32(sector0[440:444])
	for i := 0; i < 4; i++ {
		off := 446 + i*16
		entries[i] = MBREntry{
			BootFlag: sector0[off],
			Type:     sector0[off+4],
			StartLBA: binary.LittleEndian.Uint32(sector0[off+8 : off+12]),
			Sectors:  binary.LittleEndian.Uint32(sector0[off+12 : off+16]),
		}
	}
	return entries, diskSig, true
}

// EnsureLegacyBIOSFlags enforces active boot flag (0x80) on Partition 1 (clearing others)
// and optional Rufus-style old-BIOS compatibility layout marker without touching boot code
// or disk signature (0x1B8..0x1BB).
func EnsureLegacyBIOSFlags(sector0 []byte, oldBIOSQuirk bool) ([]byte, bool, error) {
	if len(sector0) < 512 {
		return nil, false, fmt.Errorf("MBR buffer must be >= 512 bytes")
	}
	out := make([]byte, len(sector0))
	copy(out, sector0)
	entries, _, valid := ParseMBR(out)
	if !valid {
		return out, false, fmt.Errorf("sector 0 does not contain a valid MBR 0x55AA signature")
	}
	// Skip protective GPT MBR (type 0xEE) — never flip active flag on protective GPT!
	if entries[0].Type == 0xEE {
		return out, false, nil
	}
	changed := false
	// Ensure Partition 1 exists and mark active (0x80); clear 0x80 from P2..P4.
	if entries[0].Sectors > 0 && entries[0].Type != 0x00 && out[446] != 0x80 {
		out[446] = 0x80
		changed = true
	}
	for i := 1; i < 4; i++ {
		off := 446 + i*16
		if out[off] == 0x80 {
			out[off] = 0x00
			changed = true
		}
	}
	// Old-BIOS quirk (2006–2012 AMI/Award BIOSes): if disk signature is 0x00000000, populate a stable non-zero signature.
	if oldBIOSQuirk && binary.LittleEndian.Uint32(out[440:444]) == 0 {
		binary.LittleEndian.PutUint32(out[440:444], 0x504F5254) // "PORT"
		changed = true
	}
	out[510] = 0x55
	out[511] = 0xAA
	return out, changed, nil
}

// InspectImage inspects MBR/GPT/isohybrid/El Torito/Windows large-WIM headers (supports raw, .gz, .xz).
func InspectImage(imagePath string) (ImageInspection, error) {
	st, err := os.Stat(imagePath)
	if err != nil {
		return ImageInspection{}, err
	}
	ins := ImageInspection{
		Path:      imagePath,
		SizeBytes: st.Size(),
	}
	low := strings.ToLower(filepath.Base(imagePath))
	switch {
	case strings.HasSuffix(low, ".gz"):
		ins.Compression = "gzip"
	case strings.HasSuffix(low, ".xz"):
		ins.Compression = "xz"
	default:
		ins.Compression = "none"
	}

	rc, _, err := OpenImageStream(imagePath)
	if err != nil {
		return ins, err
	}
	defer rc.Close()

	// Read first 128 KB (covers LBA 0 MBR, LBA 1 GPT, ISO9660 PVD at 0x8000, El Torito at 0x8800).
	head := make([]byte, 128*1024)
	n, _ := readAtMost(rc, head)
	head = head[:n]

	if entries, _, ok := ParseMBR(head); ok {
		ins.HasMBR = true
		nonEmpty := 0
		hasFAT := false
		hasLinux := false
		for _, e := range entries {
			if e.Sectors == 0 || e.Type == 0 {
				continue
			}
			nonEmpty++
			if e.BootFlag == 0x80 {
				ins.HasActiveMBR = true
			}
			if e.Type == 0x0B || e.Type == 0x0C || e.Type == 0x0E || e.Type == 0xEF {
				hasFAT = true
			}
			if e.Type == 0x83 {
				hasLinux = true
			}
		}
		if nonEmpty >= 2 && hasFAT && hasLinux && !hasISO9660Magic(head) {
			ins.IsPortableDual = true
		}
	}

	if len(head) >= 520 && bytes.Equal(head[512:520], []byte("EFI PART")) {
		ins.HasGPT = true
	}

	if hasISO9660Magic(head) {
		ins.HasISO9660 = true
		// El Torito Boot Record Volume Descriptor sits at sector 17 (0x8800) with "CD001" and "EL TORITO SPECIFICATION".
		if len(head) >= 0x8828 && bytes.Equal(head[0x8801:0x8806], []byte("CD001")) &&
			bytes.Contains(head[0x8807:0x8828], []byte("EL TORITO SPECIFICATION")) {
			ins.HasElTorito = true
		}
		if ins.HasMBR && ins.HasActiveMBR {
			ins.IsIsohybrid = true
		}
		if ins.Compression == "none" {
			wimFound, wimSize := scanISO9660ForInstallWIM(imagePath, head)
			if wimFound {
				ins.IsWindowsISO = true
				ins.HasLargeWIM = wimSize >= int64(4<<30)-1
			}
		}
	}

	switch {
	case ins.IsPortableDual:
		ins.RecommendedMode = "portable_mbr"
		ins.BootSummary = "Portable Dual-Partition Image (MBR FAT32 + Linux ext4)"
		ins.Notes = "Ready for Mode 2 (Install to Pendrive): boots on Legacy BIOS/MBR and modern UEFI."
	case ins.IsWindowsISO && ins.HasLargeWIM:
		ins.RecommendedMode = "uefi_ntfs_v11"
		ins.BootSummary = "Windows Installer ISO (install.wim > 4 GB)"
		ins.Notes = "Requires Rufus-style NTFS + UEFI:NTFS dual-partition Extract Mode (scheduled for Portix Studio v1.1)."
	case ins.IsIsohybrid:
		ins.RecommendedMode = "dd_raw"
		ins.BootSummary = "Hybrid BIOS/UEFI ISO (isohybrid MBR 0x80 + El Torito)"
		ins.Notes = "Recommended: DD Raw Mode preserves both Legacy BIOS and modern UEFI boot."
	case ins.HasMBR && !ins.HasGPT:
		ins.RecommendedMode = "dd_raw"
		ins.BootSummary = "MBR Disk Image (Legacy BIOS bootable)"
		ins.Notes = "Use MBR scheme (active flag 0x80 + optional old-BIOS quirk fix)."
	case ins.HasGPT:
		ins.RecommendedMode = "dd_raw"
		ins.BootSummary = "GPT Disk Image (UEFI)"
	case ins.HasISO9660:
		ins.RecommendedMode = "dd_raw"
		ins.BootSummary = "ISO9660 Optical Image"
		ins.Notes = "Non-hybrid ISO detected — confirm target image supports USB booting."
	default:
		ins.RecommendedMode = "dd_raw"
		ins.BootSummary = "Raw Disk Image / Compressed Archive"
	}

	return ins, nil
}

func hasISO9660Magic(head []byte) bool {
	return len(head) >= 0x8006 && bytes.Equal(head[0x8001:0x8006], []byte("CD001"))
}

// scanISO9660ForInstallWIM walks PVD root -> SOURCES -> INSTALL.WIM/INSTALL.ESD without loading the ISO into RAM.
// Sums ISO9660 multi-extent directory entries (flag bit 0x80) so files > 4 GiB (e.g. Win11 install.wim) are measured accurately.
func scanISO9660ForInstallWIM(imagePath string, head []byte) (found bool, maxSize int64) {
	if len(head) < 0x80A0+34 {
		return false, 0
	}
	rootRec := head[0x809C : 0x809C+34]
	rootLBA := int64(binary.LittleEndian.Uint32(rootRec[2:6]))
	rootLen := int64(binary.LittleEndian.Uint32(rootRec[10:14]))
	f, err := os.Open(imagePath)
	if err != nil {
		return false, 0
	}
	defer f.Close()
	srcLBA, srcLen, ok := findISOEntry(f, rootLBA, rootLen, "SOURCES")
	if !ok {
		return false, 0
	}
	for _, target := range []string{"INSTALL.WIM", "INSTALL.ESD"} {
		if _, sz, hit := findISOEntry(f, srcLBA, srcLen, target); hit {
			found = true
			if sz > maxSize {
				maxSize = sz
			}
		}
	}
	return found, maxSize
}

func findISOEntry(f *os.File, dirLBA, dirLen int64, want string) (lba int64, size int64, ok bool) {
	if dirLen <= 0 || dirLen > 4<<20 {
		return 0, 0, false
	}
	buf := make([]byte, dirLen)
	if _, err := f.ReadAt(buf, dirLBA*2048); err != nil {
		return 0, 0, false
	}
	want = strings.ToUpper(want)
	off := 0
	for off < len(buf) {
		recLen := int(buf[off])
		if recLen == 0 {
			nextSector := ((off / 2048) + 1) * 2048
			if nextSector <= off {
				break
			}
			off = nextSector
			continue
		}
		if off+recLen > len(buf) || recLen < 34 {
			break
		}
		nameLen := int(buf[off+32])
		if off+33+nameLen > len(buf) {
			break
		}
		name := string(buf[off+33 : off+33+nameLen])
		if idx := strings.IndexByte(name, ';'); idx >= 0 {
			name = name[:idx]
		}
		if strings.EqualFold(name, want) {
			entryLBA := int64(binary.LittleEndian.Uint32(buf[off+2 : off+6]))
			entryLen := int64(binary.LittleEndian.Uint32(buf[off+10 : off+14]))
			if !ok {
				lba = entryLBA
				ok = true
			}
			size += entryLen
		}
		off += recLen
	}
	return lba, size, ok
}

func readAtMost(r interface{ Read([]byte) (int, error) }, dst []byte) (int, error) {
	total := 0
	for total < len(dst) {
		n, err := r.Read(dst[total:])
		total += n
		if err != nil {
			return total, err
		}
	}
	return total, nil
}
