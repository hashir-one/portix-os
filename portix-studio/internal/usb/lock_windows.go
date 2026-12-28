//go:build windows

package usb

import (
	"fmt"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	fsctlAllowExtendedDASDIO = 0x00090083
	fsctlLockVolume          = 0x00090018
	fsctlUnlockVolume        = 0x0009001C
	fsctlDismountVolume      = 0x00090020
)

var (
	modRstrtmgr              = windows.NewLazySystemDLL("rstrtmgr.dll")
	procRmStartSession       = modRstrtmgr.NewProc("RmStartSession")
	procRmRegisterResources  = modRstrtmgr.NewProc("RmRegisterResources")
	procRmGetList            = modRstrtmgr.NewProc("RmGetList")
	procRmEndSession         = modRstrtmgr.NewProc("RmEndSession")
)

type rmUniqueProcess struct {
	DwProcessId      uint32
	ProcessStartTime windows.Filetime
}

type rmProcessInfo struct {
	Process          rmUniqueProcess
	StrAppName       [256]uint16
	StrServiceShort  [64]uint16
	ApplicationType  uint32
	AppStatus        uint32
	TSSessionId      uint32
	BRestartable     int32
}

// LockAndDismountVolumes locks and dismounts every mounted drive letter belonging to disk.
// On persistent SHARING_VIOLATION, uses Windows Restart Manager to name blocking apps (Rufus GetProcessSearch equivalent).
// Caller MUST close all returned handles AFTER raw writes finish.
func LockAndDismountVolumes(driveLetters []string, logFn func(string)) ([]windows.Handle, error) {
	var handles []windows.Handle
	closeAll := func() {
		for _, h := range handles {
			var br uint32
			_ = windows.DeviceIoControl(h, fsctlUnlockVolume, nil, 0, nil, 0, &br, nil)
			_ = windows.CloseHandle(h)
		}
	}

	for _, rawLetter := range driveLetters {
		dl := strings.ToUpper(strings.TrimSuffix(strings.TrimSpace(rawLetter), ":"))
		if len(dl) != 1 || dl[0] < 'D' || dl[0] > 'Z' {
			continue
		}
		volPath, _ := windows.UTF16PtrFromString(`\\.\` + dl + `:`)
		h, err := windows.CreateFile(
			volPath,
			windows.GENERIC_READ|windows.GENERIC_WRITE,
			windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE,
			nil,
			windows.OPEN_EXISTING,
			0,
			0,
		)
		if err != nil {
			closeAll()
			return nil, fmt.Errorf("failed to open volume %s: %w", dl, err)
		}
		handles = append(handles, h)

		var bytesRet uint32
		// Rufus step: disable strict volume boundary checks for raw writes.
		_ = windows.DeviceIoControl(h, fsctlAllowExtendedDASDIO, nil, 0, nil, 0, &bytesRet, nil)

		locked := false
		for attempt := 0; attempt < 12; attempt++ {
			if err := windows.DeviceIoControl(h, fsctlLockVolume, nil, 0, nil, 0, &bytesRet, nil); err == nil {
				locked = true
				break
			}
			time.Sleep(250 * time.Millisecond)
		}
		if !locked {
			blockers := findLockingProcesses(dl + `:\`)
			// Try dismounting anyway only if reporting blockers fails; better to abort cleanly with exact app list.
			msg := fmt.Sprintf("volume %s: is busy and could not be locked exclusively", dl)
			if len(blockers) > 0 {
				msg += " — held by: " + strings.Join(blockers, ", ")
			} else {
				msg += " — close Explorer windows, terminals, or antivirus scanning this USB drive"
			}
			closeAll()
			return nil, fmt.Errorf("%s", msg)
		}
		if err := windows.DeviceIoControl(h, fsctlDismountVolume, nil, 0, nil, 0, &bytesRet, nil); err != nil {
			closeAll()
			return nil, fmt.Errorf("failed to dismount volume %s: %w", dl, err)
		}
		if logFn != nil {
			logFn(fmt.Sprintf("Locked & dismounted %s:\\ (DASD_IO + LOCK + DISMOUNT OK)", dl))
		}
	}
	return handles, nil
}

// UnlockAndCloseVolumes releases volume locks cleanly after raw write/verify completes.
func UnlockAndCloseVolumes(handles []windows.Handle) {
	for _, h := range handles {
		var br uint32
		_ = windows.DeviceIoControl(h, fsctlUnlockVolume, nil, 0, nil, 0, &br, nil)
		_ = windows.CloseHandle(h)
	}
}

func findLockingProcesses(rootPath string) []string {
	var session uint32
	key := make([]uint16, 64)
	r1, _, _ := procRmStartSession.Call(
		uintptr(unsafe.Pointer(&session)),
		0,
		uintptr(unsafe.Pointer(&key[0])),
	)
	if r1 != 0 {
		return nil
	}
	defer procRmEndSession.Call(uintptr(session))

	resPtr, err := windows.UTF16PtrFromString(rootPath)
	if err != nil {
		return nil
	}
	files := []*uint16{resPtr}
	r2, _, _ := procRmRegisterResources.Call(
		uintptr(session),
		1, uintptr(unsafe.Pointer(&files[0])),
		0, 0,
		0, 0,
	)
	if r2 != 0 {
		return nil
	}

	var needed, count, rebootReasons uint32
	count = 16
	infos := make([]rmProcessInfo, count)
	r3, _, _ := procRmGetList.Call(
		uintptr(session),
		uintptr(unsafe.Pointer(&needed)),
		uintptr(unsafe.Pointer(&count)),
		uintptr(unsafe.Pointer(&infos[0])),
		uintptr(unsafe.Pointer(&rebootReasons)),
	)
	if r3 != 0 && r3 != uintptr(syscall.ERROR_MORE_DATA) {
		return nil
	}
	var out []string
	for i := uint32(0); i < count && int(i) < len(infos); i++ {
		name := windows.UTF16ToString(infos[i].StrAppName[:])
		pid := infos[i].Process.DwProcessId
		if name != "" {
			out = append(out, fmt.Sprintf("%s (PID %d)", name, pid))
		}
	}
	return out
}
