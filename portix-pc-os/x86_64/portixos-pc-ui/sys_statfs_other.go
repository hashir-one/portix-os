//go:build !linux

package main

func readRootDiskGB() (totalG, usedG float64) { return 0, 0 }
