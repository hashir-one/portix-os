//go:build !windows

package usb

import "errors"

func FindDiskWriter() string { return "" }

func LaunchElevatedBurn(_ BurnRequest, _ string, _ func(BurnProgress)) error {
	return errors.New("elevated USB burn is supported on Windows only")
}
