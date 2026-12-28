//go:build windows

package filemanager

import "os"

func ensureWebOwnership(_ string) {}

func ensureWebDir(dir string, mode os.FileMode) error {
	return os.MkdirAll(dir, mode)
}

func EnsureLaravelWritable(_ string) {}
