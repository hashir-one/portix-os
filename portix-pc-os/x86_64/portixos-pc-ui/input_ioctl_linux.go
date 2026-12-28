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

// isTouchpadDevice detects laptop trackpads (BTN_TOOL_FINGER / INPUT_PROP_POINTER without DIRECT)
// so we drive them with smooth relative deltas instead of jumping to absolute tablet coordinates.
func isTouchpadDevice(f *os.File) bool {
	// EVIOCGPROP(8) = _IOR('E', 0x09, 8)
	var props [8]byte
	reqProp := uintptr((2 << 30) | (8 << 16) | ('E' << 8) | 0x09)
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), reqProp, uintptr(unsafe.Pointer(&props[0]))); errno == 0 {
		const propPointer = 0x00 // INPUT_PROP_POINTER
		const propDirect = 0x01  // INPUT_PROP_DIRECT
		hasPtr := (props[0] & (1 << propPointer)) != 0
		hasDir := (props[0] & (1 << propDirect)) != 0
		if hasDir {
			return false
		}
		if hasPtr {
			return true
		}
	}
	// EVIOCGBIT(EV_KEY=1, 96) = _IOR('E', 0x20+1, 96)
	var keyBits [96]byte
	reqKey := uintptr((2 << 30) | (96 << 16) | ('E' << 8) | 0x21)
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), reqKey, uintptr(unsafe.Pointer(&keyBits[0]))); errno == 0 {
		const btnToolFinger = 325 // 0x145
		if (keyBits[btnToolFinger/8] & (1 << (btnToolFinger % 8))) != 0 {
			return true
		}
	}
	return false
}
