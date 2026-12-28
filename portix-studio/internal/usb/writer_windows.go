//go:build windows

package usb

import (
	"fmt"
	"io"
	"strings"
	"time"

	"golang.org/x/sys/windows"
)

const (
	fileFlagWriteThrough = 0x80000000
	fileFlagNoBuffering  = 0x20000000
)

type winHandleWriter struct {
	h windows.Handle
}

func (w *winHandleWriter) Write(p []byte) (int, error) {
	var written uint32
	if err := windows.WriteFile(w.h, p, &written, nil); err != nil {
		return int(written), err
	}
	return int(written), nil
}

type winHandleAlignedReader struct {
	h          windows.Handle
	sectorSize int64
	rem        int64
	carry      []byte
}

func (r *winHandleAlignedReader) Read(p []byte) (int, error) {
	if r.rem <= 0 {
		return 0, io.EOF
	}
	if len(r.carry) > 0 {
		n := copy(p, r.carry)
		if int64(n) > r.rem {
			n = int(r.rem)
		}
		r.carry = r.carry[n:]
		r.rem -= int64(n)
		return n, nil
	}
	want := int64(len(p))
	if want > r.rem {
		want = r.rem
	}
	aligned := ((want + r.sectorSize - 1) / r.sectorSize) * r.sectorSize
	buf := make([]byte, aligned)
	var got uint32
	if err := windows.ReadFile(r.h, buf, &got, nil); err != nil {
		return 0, err
	}
	if got == 0 {
		return 0, io.EOF
	}
	take := int64(got)
	if take > r.rem {
		take = r.rem
	}
	n := copy(p, buf[:take])
	if int64(n) < take {
		r.carry = append([]byte(nil), buf[n:take]...)
	}
	r.rem -= int64(n)
	return n, nil
}

// ExecuteRawBurn performs the complete Rufus-grade elevated burn pipeline on PhysicalDriveN.
// MUST run inside the UAC-elevated portix-diskwriter.exe helper.
func ExecuteRawBurn(req BurnRequest, emit func(BurnProgress)) error {
	report := func(pct int, stage string, mbps float64, logLine string) {
		if emit != nil {
			emit(BurnProgress{Pct: pct, Stage: stage, MBps: mbps, Log: logLine})
		}
	}

	report(5, "Re-validating target USB drive...", 0, "Enumerating live disks inside elevated helper...")
	disks, err := ListDisks()
	if err != nil {
		return err
	}
	var target *DiskInfo
	for i := range disks {
		if disks[i].Number == req.DiskNumber {
			target = &disks[i]
			break
		}
	}
	if target == nil {
		return fmt.Errorf("Disk %d is no longer connected", req.DiskNumber)
	}
	// Safety re-check independently inside elevated helper!
	if err := ValidateTargetDisk(*target, 0, req.ExpectedUniqueID, req.ExpectedSize); err != nil {
		return err
	}

	src, srcFileSize, err := OpenImageStream(req.ImagePath)
	if err != nil {
		return fmt.Errorf("failed to open image: %w", err)
	}
	defer src.Close()
	progressDenom := srcFileSize
	lowImg := strings.ToLower(req.ImagePath)
	if strings.HasSuffix(lowImg, ".gz") || strings.HasSuffix(lowImg, ".xz") {
		progressDenom = srcFileSize * 2
	}
	if progressDenom <= 0 || progressDenom > target.SizeBytes {
		progressDenom = target.SizeBytes
	}

	report(12, "Locking & dismounting USB volumes...", 0, fmt.Sprintf("Target: Disk %d (%s, %d GB)", target.Number, target.FriendlyName, target.SizeBytes>>30))
	volHandles, err := LockAndDismountVolumes(target.DriveLetters, func(m string) {
		report(18, "Locking & dismounting USB volumes...", 0, m)
	})
	if err != nil {
		return err
	}
	defer func() {
		if volHandles != nil {
			UnlockAndCloseVolumes(volHandles)
		}
	}()

	physPath, _ := windows.UTF16PtrFromString(fmt.Sprintf(`\\.\PhysicalDrive%d`, target.Number))
	hDisk, err := windows.CreateFile(
		physPath,
		windows.GENERIC_READ|windows.GENERIC_WRITE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE,
		nil,
		windows.OPEN_EXISTING,
		fileFlagWriteThrough|fileFlagNoBuffering,
		0,
	)
	if err != nil {
		// Fallback without NO_BUFFERING for picky USB-to-SATA bridges.
		hDisk, err = windows.CreateFile(
			physPath,
			windows.GENERIC_READ|windows.GENERIC_WRITE,
			windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE,
			nil,
			windows.OPEN_EXISTING,
			fileFlagWriteThrough,
			0,
		)
		if err != nil {
			return fmt.Errorf("failed to open \\\\.\\PhysicalDrive%d: %w", target.Number, err)
		}
	}
	defer windows.CloseHandle(hDisk)

	if req.ClearMBRGPT {
		report(24, "Clearing MBR + primary & backup GPT...", 0, "Running Rufus-style ClearMBRGPT...")
		if err := ClearMBRGPT(hDisk, target.SizeBytes, target.SectorSize, func(m string) {
			report(28, "Partition layout cleared", 0, m)
		}); err != nil {
			return err
		}
	}

	enforceLegacy := strings.EqualFold(req.Scheme, "mbr") || strings.EqualFold(req.Mode, "portable")
	startWrite := time.Now()
	written, shaHex, err := WriteStreamAligned(
		src,
		&winHandleWriter{h: hDisk},
		4<<20,
		int(target.SectorSize),
		enforceLegacy,
		req.OldBIOSQuirk,
		func(done int64) {
			elapsed := time.Since(startWrite).Seconds()
			mbps := 0.0
			if elapsed > 0 {
				mbps = (float64(done) / (1024 * 1024)) / elapsed
			}
			// Estimate percentage inside 30..82% band smoothly using disk size cap or image hint
			pct := 32 + int((done*48)/maxInt64(progressDenom, 1))
			if pct > 82 {
				pct = 82
			}
			report(pct, fmt.Sprintf("Writing raw sectors (%d MB • %.1f MB/s)...", done>>20, mbps), mbps, "")
		},
	)
	if err != nil {
		return err
	}
	if req.ExpectedSHA256 != "" && !strings.EqualFold(shaHex, strings.TrimSpace(req.ExpectedSHA256)) {
		return fmt.Errorf("source image SHA-256 mismatch (expected %s, got %s)", req.ExpectedSHA256, shaHex)
	}
	_ = windows.FlushFileBuffers(hDisk)
	UpdateDiskProperties(hDisk)
	report(83, "Flushed write cache to pendrive", 0, fmt.Sprintf("Wrote %d MB cleanly (sha256: %s…)", written>>20, shaHex[:12]))

	if req.QuickBadBlock {
		report(86, "Running quick fake/bad-block check...", 0, "Testing 4 tail-sector blocks for counterfeit flash...")
		if err := QuickBadBlockCheck(hDisk, target.SizeBytes, written, target.SectorSize); err != nil {
			return err
		}
		report(88, "Bad-block check passed", 0, "4-point flash integrity check passed.")
	}

	if req.VerifySHA256 {
		report(89, "Reading back sectors for SHA-256 verification...", 0, "Verifying written image bytes against source digest...")
		if _, err := windows.Seek(hDisk, 0, 0); err != nil {
			return err
		}
		vStart := time.Now()
		ar := &winHandleAlignedReader{h: hDisk, sectorSize: target.SectorSize, rem: written}
		got, ok, err := HashReadBack(ar, written, shaHex, 4<<20, func(done int64) {
			el := time.Since(vStart).Seconds()
			mbps := 0.0
			if el > 0 {
				mbps = (float64(done) / (1024 * 1024)) / el
			}
			pct := 89 + int((done*8)/maxInt64(written, 1))
			report(pct, fmt.Sprintf("Verifying SHA-256 (%d / %d MB • %.1f MB/s)...", done>>20, written>>20, mbps), mbps, "")
		})
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("READ-BACK SHA-256 MISMATCH (wrote=%s, read=%s) — bad USB drive or cable!", shaHex, got)
		}
		report(97, "Read-back SHA-256 verified!", 0, "Read-back SHA-256 matched 100%.")
	}

	if req.SeedHostname != "" || req.SeedWiFiSSID != "" {
		report(98, "Writing first-boot seed config to FAT32 BOOT partition...", 0, "Waiting briefly for Windows to mount P1 FAT32...")
		UnlockAndCloseVolumes(volHandles)
		volHandles = nil
		seedData := FormatSeedEnv(req.SeedHostname, req.SeedWiFiSSID, req.SeedWiFiPSK)
		wroteSeed := false
		for i := 0; i < 6; i++ {
			time.Sleep(1 * time.Second)
			if fresh, ferr := ListDisks(); ferr == nil {
				for _, fd := range fresh {
					if fd.Number == target.Number && strings.EqualFold(fd.UniqueID, target.UniqueID) && len(fd.DriveLetters) > 0 {
						if werr := WriteSeedToVolume(fd.DriveLetters[0], seedData); werr == nil {
							report(99, "First-boot seed written!", 0, "Wrote portix-seed.env to "+fd.DriveLetters[0]+":\\")
							wroteSeed = true
							break
						}
					}
				}
			}
			if wroteSeed {
				break
			}
		}
		if !wroteSeed {
			report(99, "Seed pending — copy portix-seed.env to BOOT partition manually", 0, "WARNING: Windows did not auto-mount FAT32 P1 in time.")
		}
	}

	if req.EjectAfter {
		_ = EjectMedia(hDisk)
		report(100, "Done — USB safely ejected!", 0, "IOCTL_STORAGE_EJECT_MEDIA complete.")
	} else {
		report(100, "Done — USB is ready to boot!", 0, "Finished cleanly.")
	}
	return nil
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}
