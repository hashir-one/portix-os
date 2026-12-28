package usb

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

// EvaluateDiskSafety annotates DiskInfo with Allowed and BlockReason.
// Internal, system, boot, read-only, and non-USB buses are permanently blocked.
func EvaluateDiskSafety(d DiskInfo) DiskInfo {
	sysDrive := strings.ToUpper(strings.TrimSuffix(os.Getenv("SystemDrive"), ":"))
	if sysDrive == "" {
		sysDrive = "C"
	}
	bus := strings.ToUpper(strings.TrimSpace(d.BusType))
	d.Allowed = false
	switch {
	case d.IsSystem:
		d.BlockReason = "System disk (Windows OS)"
	case d.IsBoot:
		d.BlockReason = "Boot disk"
	case containsDrive(d.DriveLetters, sysDrive):
		d.BlockReason = "Contains " + sysDrive + ": Windows drive"
	case bus != "USB":
		if bus == "" {
			bus = "Unknown"
		}
		d.BlockReason = "Non-USB internal/virtual bus (" + bus + ")"
	case d.IsReadOnly:
		d.BlockReason = "Write-protected / read-only media"
	case d.SizeBytes <= 0:
		d.BlockReason = "No media inserted or zero capacity"
	default:
		d.Allowed = true
		d.BlockReason = ""
	}
	return d
}

// ValidateTargetDisk is enforced independently in BOTH the GUI and the elevated helper.
func ValidateTargetDisk(d DiskInfo, imgSizeBytes int64, expectedUniqueID string, expectedSize int64) error {
	d = EvaluateDiskSafety(d)
	if !d.Allowed {
		return fmt.Errorf("REFUSED Disk %d (%s): %s", d.Number, d.FriendlyName, d.BlockReason)
	}
	if strings.TrimSpace(expectedUniqueID) != "" && !strings.EqualFold(strings.TrimSpace(d.UniqueID), strings.TrimSpace(expectedUniqueID)) {
		return fmt.Errorf("REFUSED Disk %d: UniqueId changed since selection (possible drive swap)", d.Number)
	}
	if expectedSize > 0 && d.SizeBytes != expectedSize {
		return fmt.Errorf("REFUSED Disk %d: disk size changed (%d != %d bytes)", d.Number, d.SizeBytes, expectedSize)
	}
	if imgSizeBytes > 0 && d.SizeBytes < imgSizeBytes {
		return fmt.Errorf("REFUSED Disk %d: image (%d MB) is larger than USB drive (%d MB)", d.Number, imgSizeBytes>>20, d.SizeBytes>>20)
	}
	return nil
}

func containsDrive(letters []string, target string) bool {
	target = strings.ToUpper(strings.TrimSuffix(strings.TrimSpace(target), ":"))
	for _, l := range letters {
		if strings.ToUpper(strings.TrimSuffix(strings.TrimSpace(l), ":")) == target {
			return true
		}
	}
	return false
}

// ParsePowerShellDiskJSON handles PowerShell ConvertTo-Json returning either {...} or [...].
func ParsePowerShellDiskJSON(raw []byte) ([]DiskInfo, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil, nil
	}
	var list []DiskInfo
	if strings.HasPrefix(trimmed, "[") {
		if err := json.Unmarshal([]byte(trimmed), &list); err != nil {
			return nil, err
		}
	} else {
		var single DiskInfo
		if err := json.Unmarshal([]byte(trimmed), &single); err != nil {
			return nil, err
		}
		list = []DiskInfo{single}
	}
	for i := range list {
		if list[i].SectorSize == 0 {
			list[i].SectorSize = 512
		}
		list[i] = EvaluateDiskSafety(list[i])
	}
	return list, nil
}
