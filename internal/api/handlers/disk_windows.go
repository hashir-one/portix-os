//go:build windows

package handlers

func getDiskUsage(_ string) (total, used, free uint64, err error) {
	return 0, 0, 0, nil
}
