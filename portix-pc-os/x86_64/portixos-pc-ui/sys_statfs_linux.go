//go:build linux

package main

import "syscall"

func readRootDiskGB() (totalG, usedG float64) {
	var st syscall.Statfs_t
	if err := syscall.Statfs("/", &st); err != nil {
		return 0, 0
	}
	tot := float64(st.Blocks) * float64(st.Bsize)
	free := float64(st.Bfree) * float64(st.Bsize)
	return tot / (1 << 30), (tot - free) / (1 << 30)
}
