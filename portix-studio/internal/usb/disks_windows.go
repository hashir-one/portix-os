//go:build windows

package usb

import (
	"fmt"
	"os/exec"
	"syscall"
)

// ListDisks queries physical disks read-only via Windows Storage cmdlets (no admin required).
func ListDisks() ([]DiskInfo, error) {
	ps := `
$disks = Get-Disk | Sort-Object Number
$out = foreach ($d in $disks) {
  $parts = Get-Partition -DiskNumber $d.Number -ErrorAction SilentlyContinue
  $letters = @($parts | Where-Object { $_.DriveLetter } | ForEach-Object { [string]$_.DriveLetter })
  [PSCustomObject]@{
    number          = [int]$d.Number
    friendly_name   = [string]$d.FriendlyName
    serial_number   = [string]$d.SerialNumber
    unique_id       = [string]$d.UniqueId
    bus_type        = [string]$d.BusType
    size_bytes      = [int64]$d.Size
    sector_size     = [int64]$d.LogicalSectorSize
    is_boot         = [bool]$d.IsBoot
    is_system       = [bool]$d.IsSystem
    is_read_only    = [bool]$d.IsReadOnly
    is_offline      = [bool]$d.IsOffline
    drive_letters   = $letters
    partition_style = [string]$d.PartitionStyle
  }
}
$out | ConvertTo-Json -Depth 4 -Compress
`
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command", ps)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	raw, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("failed to enumerate disks: %w", err)
	}
	return ParsePowerShellDiskJSON(raw)
}
