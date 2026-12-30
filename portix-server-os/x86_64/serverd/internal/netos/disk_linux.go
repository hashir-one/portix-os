//go:build linux

package netos

import "syscall"

func readRootDiskGB() (totalGB, usedGB float64) {
	var st syscall.Statfs_t
	if err := syscall.Statfs("/", &st); err != nil || st.Blocks == 0 {
		return 0, 0
	}
	bs := float64(st.Frsize)
	if bs <= 0 {
		bs = float64(st.Bsize)
	}
	tot := float64(st.Blocks) * bs / float64(1<<30)
	free := float64(st.Bfree) * bs / float64(1<<30)
	if tot < free {
		free = tot
	}
	return tot, tot - free
}
