//go:build windows

package usb

import (
	"fmt"

	"golang.org/x/sys/windows"
)

const (
	ioctlDiskDeleteDriveLayout = 0x0007C100
	ioctlDiskUpdateProperties  = 0x00070140
	ioctlStorageEjectMedia     = 0x002D4808
)

// ClearMBRGPT mirrors Rufus's DD-mode pre-wipe: explicitly zeroes the first 2 MiB
// (MBR + primary GPT) AND the last 2 MiB (backup GPT) in safe 512 KiB chunks to
// eliminate ghost partitions WITHOUT calling IOCTL_DISK_DELETE_DRIVE_LAYOUT or
// IOCTL_DISK_UPDATE_PROPERTIES mid-write (which race with VDS/partmgr and can
// drop USB 3.0 handles with ERROR_DEV_NOT_EXIST on controllers like SanDisk Ultra).
func ClearMBRGPT(hDisk windows.Handle, diskSize int64, sectorSize int64, logFn func(string)) error {
	if sectorSize <= 0 {
		sectorSize = 512
	}
	const wipeLen = int64(2 << 20)   // 2 MiB
	const chunk = int64(512 << 10)   // 512 KiB safe USB transfer size
	zeros := make([]byte, chunk)

	writeZeros := func(startOff int64, length int64, label string) error {
		if _, err := windows.Seek(hDisk, startOff, 0); err != nil {
			return err
		}
		var rem = length
		for rem > 0 {
			n := chunk
			if rem < n {
				n = rem
			}
			var written uint32
			if err := windows.WriteFile(hDisk, zeros[:n], &written, nil); err != nil {
				return fmt.Errorf("failed clearing %s at offset %d: %w", label, startOff+(length-rem), err)
			}
			rem -= int64(written)
			if written == 0 {
				return fmt.Errorf("zero-byte write clearing %s", label)
			}
		}
		return nil
	}

	// Zero head (LBA 0 .. 2 MiB)
	if err := writeZeros(0, wipeLen, "head MBR/GPT sectors"); err != nil {
		return err
	}

	// Zero backup GPT tail (last 2 MiB, sector-aligned; best-effort)
	if diskSize > wipeLen*2 {
		tailOff := ((diskSize - wipeLen) / sectorSize) * sectorSize
		_ = writeZeros(tailOff, wipeLen, "backup GPT tail")
	}

	_ = windows.FlushFileBuffers(hDisk)
	if _, err := windows.Seek(hDisk, 0, 0); err != nil {
		return err
	}

	if logFn != nil {
		logFn("Zeroed head (2 MB) + backup GPT tail (2 MB) in 512 KB chunks (no premature VDS refresh).")
	}
	return nil
}

// UpdateDiskProperties forces Windows storage stack to re-read partition table without reboot.
func UpdateDiskProperties(hDisk windows.Handle) {
	var br uint32
	_ = windows.DeviceIoControl(hDisk, ioctlDiskUpdateProperties, nil, 0, nil, 0, &br, nil)
}

// EjectMedia safely sends IOCTL_STORAGE_EJECT_MEDIA to the USB handle.
func EjectMedia(hDisk windows.Handle) error {
	var br uint32
	if err := windows.DeviceIoControl(hDisk, ioctlStorageEjectMedia, nil, 0, nil, 0, &br, nil); err != nil {
		return err
	}
	return nil
}

// QuickBadBlockCheck runs a fast, non-destructive 4-point write+read check in the unallocated
// tail area of a USB drive (detects classic fake-capacity/failing pendrives without slowing full writes).
func QuickBadBlockCheck(hDisk windows.Handle, diskSize int64, imageBytes int64, sectorSize int64) error {
	if sectorSize <= 0 {
		sectorSize = 512
	}
	const block = int64(64 * 1024)
	freeStart := ((imageBytes + (16 << 20)) / sectorSize) * sectorSize
	if diskSize-freeStart < block*4 {
		return nil // not enough free tail space to safely sample
	}
	offsets := []int64{
		freeStart,
		freeStart + (diskSize-freeStart)/3,
		freeStart + ((diskSize-freeStart)*2)/3,
		diskSize - (4 << 20),
	}
	pat := make([]byte, block)
	for i := range pat {
		pat[i] = byte((i*37 + 0xA5) & 0xFF)
	}
	rb := make([]byte, block)
	for _, rawOff := range offsets {
		off := (rawOff / sectorSize) * sectorSize
		if off+block > diskSize {
			continue
		}
		if _, err := windows.Seek(hDisk, off, 0); err != nil {
			return err
		}
		var n uint32
		if err := windows.WriteFile(hDisk, pat, &n, nil); err != nil {
			return fmt.Errorf("bad-block write failed at offset %d MB: %w", off>>20, err)
		}
		_ = windows.FlushFileBuffers(hDisk)
		if _, err := windows.Seek(hDisk, off, 0); err != nil {
			return err
		}
		if err := windows.ReadFile(hDisk, rb, &n, nil); err != nil {
			return fmt.Errorf("bad-block read failed at offset %d MB: %w", off>>20, err)
		}
		for i := range pat {
			if rb[i] != pat[i] {
				return fmt.Errorf("USB integrity check failed at offset %d MB (possible counterfeit or failing flash!)", off>>20)
			}
		}
	}
	return nil
}
