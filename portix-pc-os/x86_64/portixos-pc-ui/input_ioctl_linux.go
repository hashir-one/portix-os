//go:build linux

package main

import (
	"os"
	"syscall"
	"unsafe"
)

type inputAbsInfo struct {
	Value      int32
	Minimum    int32
	Maximum    int32
	Fuzz       int32
	Flat       int32
	Resolution int32
}

// ioctlReq EVIOCGABS(axis) = _IOR('E', 0x40 + axis, struct input_absinfo) (size 24)
func getAbsRange(f *os.File, axis uint16) (minVal, maxVal int32, ok bool) {
	var info inputAbsInfo
	req := uintptr((2 << 30) | (24 << 16) | ('E' << 8) | (0x40 + uint32(axis)))
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), req, uintptr(unsafe.Pointer(&info)))
	if errno != 0 || info.Maximum <= info.Minimum {
		return 0, 0, false
	}
	return info.Minimum, info.Maximum, true
}
