//go:build linux

package main

import (
	"fmt"
	"runtime"
	"strings"
	"syscall"
	"unsafe"
)

const (
	linuxRebootMagic1      = 0xfee1dead
	linuxRebootMagic2      = 0x28121969
	linuxRebootCmdRestart2 = 0xa1b2c3d4
)

var rebootSyscallFn = func(argBuf []byte) error {
	syscall.Sync()
	_, _, errno := syscall.Syscall6(
		syscall.SYS_REBOOT,
		linuxRebootMagic1,
		linuxRebootMagic2,
		linuxRebootCmdRestart2,
		uintptr(unsafe.Pointer(&argBuf[0])),
		0,
		0,
	)
	runtime.KeepAlive(argBuf)
	if errno != 0 {
		return errno
	}
	return nil
}

func prepareRebootArg(arg string) ([]byte, error) {
	trimmed := strings.TrimSpace(arg)
	if trimmed == "" {
		return nil, fmt.Errorf("reboot argument cannot be empty")
	}
	return append([]byte(trimmed), 0), nil
}

// rebootWithArg performs a direct Linux SYS_REBOOT (RESTART2) syscall with a target
// string (e.g. "recovery"), bypassing BusyBox reboot which ignores extra arguments.
func rebootWithArg(arg string) error {
	buf, err := prepareRebootArg(arg)
	if err != nil {
		return err
	}
	return rebootSyscallFn(buf)
}
