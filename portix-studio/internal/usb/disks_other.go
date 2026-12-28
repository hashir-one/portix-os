//go:build !windows

package usb

import "errors"

// ListDisks is implemented on Windows only.
func ListDisks() ([]DiskInfo, error) {
	return nil, errors.New("USB physical disk enumeration is supported on Windows only")
}
