//go:build !windows

package handlers

import "syscall"

func getDiskUsage(path string) (total, used, free uint64, err error) {
	var st syscall.Statfs_t
	if err = syscall.Statfs(path, &st); err != nil {
		return 0, 0, 0, err
	}
	bsize := uint64(st.Bsize)
	total = st.Blocks * bsize
	free = st.Bavail * bsize
	if total >= st.Bfree*bsize {
		used = total - (st.Bfree * bsize)
	}
	return total, used, free, nil
}
