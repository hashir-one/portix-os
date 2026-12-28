package usb

// DiskInfo describes one physical disk reported by the OS storage subsystem.
type DiskInfo struct {
	Number         int      `json:"number"`
	FriendlyName   string   `json:"friendly_name"`
	SerialNumber   string   `json:"serial_number,omitempty"`
	UniqueID       string   `json:"unique_id,omitempty"`
	BusType        string   `json:"bus_type"` // USB | NVMe | SATA | RAID | SAS | Spaces | ...
	SizeBytes      int64    `json:"size_bytes"`
	SectorSize     int64    `json:"sector_size"`
	IsBoot         bool     `json:"is_boot"`
	IsSystem       bool     `json:"is_system"`
	IsReadOnly     bool     `json:"is_read_only"`
	IsOffline      bool     `json:"is_offline"`
	DriveLetters   []string `json:"drive_letters,omitempty"`
	PartitionStyle string   `json:"partition_style,omitempty"`
	Allowed        bool     `json:"allowed"`
	BlockReason    string   `json:"block_reason,omitempty"`
}

// ImageInspection describes detected boot structures and recommended burn mode.
type ImageInspection struct {
	Path            string `json:"path"`
	Compression     string `json:"compression"` // none | gzip | xz
	SizeBytes       int64  `json:"size_bytes"`
	HasMBR          bool   `json:"has_mbr"`
	HasActiveMBR    bool   `json:"has_active_mbr"`
	HasGPT          bool   `json:"has_gpt"`
	HasISO9660      bool   `json:"has_iso9660"`
	HasElTorito     bool   `json:"has_el_torito"`
	IsIsohybrid     bool   `json:"is_isohybrid"`
	IsPortableDual  bool   `json:"is_portable_dual"`
	IsWindowsISO    bool   `json:"is_windows_iso"`
	HasLargeWIM     bool   `json:"has_large_wim"`
	RecommendedMode string `json:"recommended_mode"` // dd_raw | portable_mbr | uefi_ntfs_v11
	BootSummary     string `json:"boot_summary"`
	Notes           string `json:"notes,omitempty"`
}

// BurnRequest captures all validated parameters passed to the elevated writer helper.
type BurnRequest struct {
	DiskNumber       int    `json:"disk_number"`
	ExpectedUniqueID string `json:"expected_unique_id"`
	ExpectedSize     int64  `json:"expected_size"`
	ImagePath        string `json:"image_path"`
	ExpectedSHA256   string `json:"expected_sha256,omitempty"`
	Mode             string `json:"mode"`   // installer | portable
	Scheme           string `json:"scheme"` // mbr | hybrid | gpt
	ClearMBRGPT      bool   `json:"clear_mbr_gpt"`
	OldBIOSQuirk     bool   `json:"old_bios_quirk"`
	VerifySHA256     bool   `json:"verify_sha256"`
	QuickBadBlock    bool   `json:"quick_bad_block"`
	EjectAfter       bool   `json:"eject_after"`
	SeedHostname     string `json:"seed_hostname,omitempty"`
	SeedWiFiSSID     string `json:"seed_wifi_ssid,omitempty"`
	SeedWiFiPSK      string `json:"seed_wifi_psk,omitempty"`
}

// BurnProgress is emitted over IPC from portix-diskwriter.exe to Portix Studio UI.
type BurnProgress struct {
	Pct   int     `json:"pct"`
	Stage string  `json:"stage"`
	MBps  float64 `json:"mbps"`
	Log   string  `json:"log,omitempty"`
	Done  bool    `json:"done,omitempty"`
	Error string  `json:"error,omitempty"`
}
