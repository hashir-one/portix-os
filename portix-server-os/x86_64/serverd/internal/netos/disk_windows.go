//go:build !linux

package netos

func readRootDiskGB() (totalGB, usedGB float64) {
	return 0, 0
}
