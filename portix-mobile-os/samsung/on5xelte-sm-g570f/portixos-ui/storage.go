package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

const (
	storageConfFile     = "/etc/portix/storage.conf"
	storageStateFile    = "/run/portixos-storage-state"
	storageDegradedFile = "/run/portixos-storage-degraded"
	storageScriptBin    = "/usr/local/bin/portixos-storage"
	defaultDataMount    = "/mnt/portix-data"
)

type StorageConfig struct {
	Enabled bool
	UUID    string
	Label   string
	FSType  string
	Mount   string
	Targets map[string]string // docker|sites|backups|mysql|apps -> internal|sd
}

type StorageCategoryInfo struct {
	Key           string `json:"key"`
	Label         string `json:"label"`
	Path          string `json:"path"`
	Target        string `json:"target"`
	Mounted       bool   `json:"mounted"`
	SizeKB        int64  `json:"size_kb"`
	HasOld        bool   `json:"has_old"`
	OldKB         int64  `json:"old_kb"`
	RequiresPOSIX bool   `json:"requires_posix"`
}

type StorageStatus struct {
	Enabled         bool                  `json:"enabled"`
	State           string                `json:"state"`
	Degraded        bool                  `json:"degraded"`
	UUID            string                `json:"uuid"`
	Label           string                `json:"label"`
	FSType          string                `json:"fstype"`
	Mount           string                `json:"mount"`
	Mounted         bool                  `json:"mounted"`
	ReadOnly        bool                  `json:"readonly"`
	Device          string                `json:"device"`
	InternalTotalKB int64                 `json:"internal_total_kb"`
	InternalUsedKB  int64                 `json:"internal_used_kb"`
	InternalFreeKB  int64                 `json:"internal_free_kb"`
	SDTotalKB       int64                 `json:"sd_total_kb"`
	SDUsedKB        int64                 `json:"sd_used_kb"`
	SDFreeKB        int64                 `json:"sd_free_kb"`
	Categories      []StorageCategoryInfo `json:"categories"`
}

type SDDeviceInfo struct {
	Disk        string `json:"disk"`
	Dev         string `json:"dev"`
	SizeBytes   int64  `json:"size_bytes"`
	Model       string `json:"model"`
	IsPartition bool   `json:"is_partition"`
	UUID        string `json:"uuid"`
	Label       string `json:"label"`
	FSType      string `json:"fstype"`
	POSIX       bool   `json:"posix"`
	Configured  bool   `json:"configured"`
}

type FastStorageInfo struct {
	Enabled       bool
	Present       bool
	Mounted       bool
	Degraded      bool
	State         string
	Label         string
	FSType        string
	Mount         string
	UsedGB        float64
	TotGB         float64
	RawAvail      bool
	RawGB         float64
	ActiveTargets int
}

type procMountEntry struct {
	Device string
	FSType string
	Opts   string
}

func defaultStorageConfig() StorageConfig {
	return StorageConfig{
		Label:  "PORTIX_DATA",
		FSType: "ext4",
		Mount:  defaultDataMount,
		Targets: map[string]string{
			"docker":  "internal",
			"sites":   "internal",
			"backups": "internal",
			"mysql":   "internal",
			"apps":    "internal",
		},
	}
}

func parseStorageConf(raw string) StorageConfig {
	cfg := defaultStorageConfig()
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		kv := strings.SplitN(line, "=", 2)
		if len(kv) != 2 {
			continue
		}
		k := strings.TrimSpace(kv[0])
		v := strings.TrimSpace(kv[1])
		switch k {
		case "DATA_ENABLED":
			cfg.Enabled = (v == "1")
		case "DATA_UUID":
			cfg.UUID = v
		case "DATA_LABEL":
			if v != "" {
				cfg.Label = v
			}
		case "DATA_FSTYPE":
			switch v {
			case "ext4", "f2fs", "exfat", "vfat", "sdfat":
				cfg.FSType = v
			}
		case "DATA_MOUNT":
			if strings.HasPrefix(v, "/") {
				cfg.Mount = v
			}
		case "TARGET_DOCKER":
			if v == "internal" || v == "sd" {
				cfg.Targets["docker"] = v
			}
		case "TARGET_SITES":
			if v == "internal" || v == "sd" {
				cfg.Targets["sites"] = v
			}
		case "TARGET_BACKUPS":
			if v == "internal" || v == "sd" {
				cfg.Targets["backups"] = v
			}
		case "TARGET_MYSQL":
			if v == "internal" || v == "sd" {
				cfg.Targets["mysql"] = v
			}
		case "TARGET_APPS":
			if v == "internal" || v == "sd" {
				cfg.Targets["apps"] = v
			}
		}
	}
	return cfg
}

func parseStorageState(raw string) (code, uuid, fstype, mount string) {
	line := strings.TrimSpace(strings.SplitN(raw, "\n", 2)[0])
	if line == "" {
		return "INTERNAL_ONLY", "", "", ""
	}
	parts := strings.Split(line, "|")
	code = parts[0]
	if len(parts) > 1 {
		uuid = parts[1]
	}
	if len(parts) > 2 {
		fstype = parts[2]
	}
	if len(parts) > 3 {
		mount = parts[3]
	}
	return
}

func parseProcMounts(raw string) map[string]procMountEntry {
	out := make(map[string]procMountEntry)
	for _, line := range strings.Split(raw, "\n") {
		f := strings.Fields(line)
		if len(f) < 4 {
			continue
		}
		out[f[1]] = procMountEntry{
			Device: f[0],
			FSType: f[2],
			Opts:   f[3],
		}
	}
	return out
}

func detectExternalBlockSD(sysBlockDir string) (present bool, totalGB float64) {
	entries, err := os.ReadDir(sysBlockDir)
	if err != nil {
		return false, 0
	}
	for _, e := range entries {
		name := e.Name()
		if !strings.HasPrefix(name, "mmcblk") && !strings.HasPrefix(name, "sd") {
			continue
		}
		// Never count internal eMMC (mmcblk0 / mmcblk0boot* / mmcblk0rpmb*)
		if strings.HasPrefix(name, "mmcblk0") || strings.Contains(name, "boot") || strings.Contains(name, "rpmb") {
			continue
		}
		szBytes, err := os.ReadFile(filepath.Join(sysBlockDir, name, "size"))
		if err != nil {
			continue
		}
		sectors, err := strconv.ParseInt(strings.TrimSpace(string(szBytes)), 10, 64)
		if err != nil || sectors <= 0 {
			continue
		}
		gb := float64(sectors) * 512.0 / (1 << 30)
		if gb > totalGB {
			totalGB = gb
		}
		present = true
	}
	return present, totalGB
}

func LoadStorageConf() StorageConfig {
	b, err := os.ReadFile(storageConfFile)
	if err != nil {
		return defaultStorageConfig()
	}
	return parseStorageConf(string(b))
}

// ReadFastStorageTelemetry reads config, /run state, /proc/mounts, /sys/block, and Statfs with zero forks.
func ReadFastStorageTelemetry() FastStorageInfo {
	cfg := LoadStorageConf()
	info := FastStorageInfo{
		Enabled: cfg.Enabled,
		State:   "INTERNAL_ONLY",
		Label:   cfg.Label,
		FSType:  cfg.FSType,
		Mount:   cfg.Mount,
	}
	for _, v := range cfg.Targets {
		if v == "sd" {
			info.ActiveTargets++
		}
	}
	if b, err := os.ReadFile(storageStateFile); err == nil {
		code, _, fs, _ := parseStorageState(string(b))
		if code != "" {
			info.State = code
		}
		if fs != "" {
			info.FSType = fs
		}
	}
	if _, err := os.Stat(storageDegradedFile); err == nil {
		info.Degraded = true
	}
	extPresent, extGB := detectExternalBlockSD("/sys/block")
	info.Present = extPresent
	info.RawGB = extGB
	if extPresent && !cfg.Enabled {
		info.RawAvail = true
	}

	if mb, err := os.ReadFile("/proc/mounts"); err == nil {
		mounts := parseProcMounts(string(mb))
		if me, ok := mounts[cfg.Mount]; ok {
			info.Mounted = true
			if me.FSType != "" {
				info.FSType = me.FSType
			}
			var st syscall.Statfs_t
			if err := syscall.Statfs(cfg.Mount, &st); err == nil && st.Blocks > 0 {
				tot := float64(st.Blocks) * float64(st.Bsize)
				avail := float64(st.Bavail) * float64(st.Bsize)
				info.TotGB = tot / (1 << 30)
				info.UsedGB = (tot - avail) / (1 << 30)
			}
		}
	}
	return info
}

func (s StorageStatus) TotalOldKB() int64 {
	var tot int64
	for _, cat := range s.Categories {
		if cat.HasOld {
			tot += cat.OldKB
		}
	}
	return tot
}

func ReadDetailedStorageStatus() (StorageStatus, error) {
	out, err := exec.Command(storageScriptBin, "status", "--json").Output()
	if err != nil {
		return StorageStatus{}, fmt.Errorf("storage status: %w", err)
	}
	var st StorageStatus
	if err := json.Unmarshal(out, &st); err != nil {
		return StorageStatus{}, fmt.Errorf("storage status parse: %w", err)
	}
	return st, nil
}

func ScanStorageDevices() ([]SDDeviceInfo, error) {
	out, err := exec.Command(storageScriptBin, "scan", "--json").Output()
	if err != nil {
		return nil, fmt.Errorf("storage scan: %w", err)
	}
	var devs []SDDeviceInfo
	if err := json.Unmarshal(out, &devs); err != nil {
		return nil, fmt.Errorf("storage scan parse: %w", err)
	}
	return devs, nil
}

func runStorageCmd(args ...string) error {
	out, err := exec.Command(storageScriptBin, args...).CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			msg = err.Error()
		}
		return fmt.Errorf("%s", msg)
	}
	return nil
}

func FormatSDCard(dev string) error {
	return runStorageCmd("format", dev, "--yes-erase")
}

func AdoptSDCard(devOrUUID string) error {
	return runStorageCmd("use", devOrUUID)
}

func SetStorageTarget(category, target string, migrate bool) error {
	args := []string{"set", category, target}
	if migrate {
		args = append(args, "--migrate")
	}
	return runStorageCmd(args...)
}

func CleanupOldStorage(category string) error {
	if category == "" {
		category = "all"
	}
	return runStorageCmd("cleanup-old", category)
}

func SafeEjectSD() error {
	return runStorageCmd("eject")
}

func RetryMountSD() error {
	return runStorageCmd("mount-boot")
}

func formatKBCompact(kb int64) string {
	if kb <= 0 {
		return "0M"
	}
	mb := float64(kb) / 1024.0
	if mb >= 1024.0 {
		return fmt.Sprintf("%.1fG", mb/1024.0)
	}
	if mb >= 10.0 {
		return fmt.Sprintf("%.0fM", mb)
	}
	return fmt.Sprintf("%.1fM", mb)
}
