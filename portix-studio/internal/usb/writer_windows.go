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
	fileFlagWriteThrough   = 0x80000000
	fileFlagSequentialScan = 0x08000000
	usbWriteChunkBytes     = 512 << 10 // 512 KiB — safe for SanDisk Ultra & picky USB 3.0 controllers
	usbRetrySubChunkBytes  = 128 << 10 // 128 KiB fallback sub-chunk on transient errors
	errDevNotExist         = windows.Errno(1167)
	errBadDevNotExist      = windows.Errno(433)
)

type winHandleWriter struct {
	h          windows.Handle
	diskNumber int
	uniqueID   string
	sizeBytes  int64
	offset     int64
	logFn      func(string)
}

func openPhysicalDisk(diskNumber int) (windows.Handle, error) {
	physPath, _ := windows.UTF16PtrFromString(fmt.Sprintf(`\\.\PhysicalDrive%d`, diskNumber))
	// Rufus-style flags: WRITE_THROUGH + SEQUENTIAL_SCAN (skip NO_BUFFERING so USB 3.0 bridges
	// like SanDisk Ultra don't stall or throw ERROR_DEV_NOT_EXIST on large raw transfers).
	return windows.CreateFile(
		physPath,
		windows.GENERIC_READ|windows.GENERIC_WRITE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE,
		nil,
		windows.OPEN_EXISTING,
		fileFlagWriteThrough|fileFlagSequentialScan,
		0,
	)
}

func isTransientUSBWriteErr(err error) bool {
	return err == errBadDevNotExist || err == errDevNotExist ||
		err == windows.ERROR_NOT_READY || err == windows.ERROR_BUSY ||
		err == windows.ERROR_SEM_TIMEOUT || err == windows.ERROR_IO_DEVICE ||
		err == windows.ERROR_INVALID_PARAMETER
}

func (w *winHandleWriter) reopenVerified() error {
	time.Sleep(600 * time.Millisecond)
	disks, err := ListDisks()
	if err != nil {
		return fmt.Errorf("re-probe failed: %w", err)
	}
	var match *DiskInfo
	for i := range disks {
		if disks[i].Number == w.diskNumber {
			match = &disks[i]
			break
		}
	}
	if match == nil {
		return fmt.Errorf("Disk %d vanished from USB bus", w.diskNumber)
	}
	if err := ValidateTargetDisk(*match, 0, w.uniqueID, w.sizeBytes); err != nil {
		return err
	}
	_ = windows.CloseHandle(w.h)
	nh, err := openPhysicalDisk(w.diskNumber)
	if err != nil {
		return err
	}
	if _, err := windows.Seek(nh, w.offset, 0); err != nil {
		_ = windows.CloseHandle(nh)
		return err
	}
	w.h = nh
	if w.logFn != nil {
		w.logFn(fmt.Sprintf("Reopened PhysicalDrive%d cleanly at offset %d MB after transient USB reset (UniqueId verified).", w.diskNumber, w.offset>>20))
	}
	return nil
}

func (w *winHandleWriter) Write(p []byte) (int, error) {
	total := 0
	for total < len(p) {
		var written uint32
		err := windows.WriteFile(w.h, p[total:], &written, nil)
		if err == nil {
			if written == 0 {
				return total, fmt.Errorf("zero-byte WriteFile at offset %d", w.offset)
			}
			total += int(written)
			w.offset += int64(written)
			continue
		}
		if !isTransientUSBWriteErr(err) {
			return total, err
		}
		// Retry once by re-verifying UniqueId/Size and stepping down to 128 KiB sub-chunks.
		if w.logFn != nil {
			w.logFn(fmt.Sprintf("USB controller error at %d MB (%v) — verifying drive identity & retrying in 128 KB chunks...", w.offset>>20, err))
		}
		reopenErr := w.reopenVerified()
		if reopenErr != nil {
			return total, fmt.Errorf("%w (USB reset/disconnect — try a rear motherboard USB port: %v)", err, reopenErr)
		}
		if _, seekErr := windows.Seek(w.h, w.offset, 0); seekErr != nil {
			return total, seekErr
		}
		rem := p[total:]
		subDone := 0
		for subDone < len(rem) {
			end := subDone + usbRetrySubChunkBytes
			if end > len(rem) {
				end = len(rem)
			}
			var subW uint32
			if serr := windows.WriteFile(w.h, rem[subDone:end], &subW, nil); serr != nil {
				return total + subDone, fmt.Errorf("%w (persisted in 128 KB fallback — try a rear USB 2.0/3.0 port or another pendrive)", serr)
			}
			if subW == 0 {
				return total + subDone, fmt.Errorf("zero-byte fallback write at offset %d", w.offset)
			}
			subDone += int(subW)
			w.offset += int64(subW)
		}
		total += subDone
	}
	return total, nil
}

type winHandleAlignedReader struct {
	h          windows.Handle
	sectorSize int64
	rem        int64
	carry      []byte
	scratch    []byte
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
	if int64(cap(r.scratch)) < aligned {
		r.scratch = make([]byte, aligned)
	}
	buf := r.scratch[:aligned]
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

	hDisk, err := openPhysicalDisk(target.Number)
	if err != nil {
		return fmt.Errorf("failed to open \\\\.\\PhysicalDrive%d: %w", target.Number, err)
	}
	writer := &winHandleWriter{
		h:          hDisk,
		diskNumber: target.Number,
		uniqueID:   target.UniqueID,
		sizeBytes:  target.SizeBytes,
		logFn:      func(m string) { report(45, "Recovering USB write...", 0, m) },
	}
	defer func() {
		_ = windows.CloseHandle(writer.h)
	}()

	if req.ClearMBRGPT {
		report(24, "Zeroing MBR + primary & backup GPT...", 0, "Running Rufus-style 512 KB ClearMBRGPT...")
		if err := ClearMBRGPT(writer.h, target.SizeBytes, target.SectorSize, func(m string) {
			report(28, "Partition layout cleared", 0, m)
		}); err != nil {
			return err
		}
	}

	enforceLegacy := strings.EqualFold(req.Scheme, "mbr") || strings.EqualFold(req.Mode, "portable")
	startWrite := time.Now()
	lastReport := time.Time{}
	written, shaHex, err := WriteStreamAligned(
		src,
		writer,
		usbWriteChunkBytes,
		int(target.SectorSize),
		enforceLegacy,
		req.OldBIOSQuirk,
		func(done int64) {
			if time.Since(lastReport) < 120*time.Millisecond {
				return
			}
			lastReport = time.Now()
			elapsed := time.Since(startWrite).Seconds()
			mbps := 0.0
			if elapsed > 0 {
				mbps = (float64(done) / (1024 * 1024)) / elapsed
			}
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
	_ = windows.FlushFileBuffers(writer.h)
	report(83, "Flushed write cache to pendrive", 0, fmt.Sprintf("Wrote %d MB cleanly (sha256: %s…)", written>>20, shaHex[:12]))

	if req.QuickBadBlock {
		report(86, "Running quick fake/bad-block check...", 0, "Testing 4 tail-sector blocks for counterfeit flash...")
		if err := QuickBadBlockCheck(writer.h, target.SizeBytes, written, target.SectorSize); err != nil {
			return err
		}
		report(88, "Bad-block check passed", 0, "4-point flash integrity check passed.")
	}

	if req.VerifySHA256 {
		report(89, "Reading back sectors for SHA-256 verification...", 0, "Verifying written image bytes against source digest...")
		if _, err := windows.Seek(writer.h, 0, 0); err != nil {
			return err
		}
		vStart := time.Now()
		lastV := time.Time{}
		ar := &winHandleAlignedReader{h: writer.h, sectorSize: target.SectorSize, rem: written}
		got, ok, err := HashReadBack(ar, written, shaHex, usbWriteChunkBytes, func(done int64) {
			if done < written && time.Since(lastV) < 120*time.Millisecond {
				return
			}
			lastV = time.Now()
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

	// Only notify Windows to re-read the partition table AFTER raw write & read-back verify finish!
	UpdateDiskProperties(writer.h)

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
		_ = EjectMedia(writer.h)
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
