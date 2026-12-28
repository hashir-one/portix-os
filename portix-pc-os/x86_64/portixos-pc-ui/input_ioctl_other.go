//go:build !linux

package main

import "os"

func getAbsRange(_ *os.File, _ uint16) (int32, int32, bool) {
	return 0, 0, false
}

func isTouchpadDevice(_ *os.File) bool {
	return false
}
