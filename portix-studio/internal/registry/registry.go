package registry

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

//go:embed devices.json
var embeddedFS embed.FS

// DefaultCatalogURL points to the master devices.json on GitHub.
const DefaultCatalogURL = "https://raw.githubusercontent.com/hashir-one/portix-os/main/devices.json"

// TWRPConfig holds verified official TWRP & Samsung Download Mode metadata.
type TWRPConfig struct {
	Filename          string `json:"filename"`
	URL               string `json:"url"`
	Referer           string `json:"referer,omitempty"`
	SHA256            string `json:"sha256,omitempty"`
	DownloadModeVID   string `json:"download_mode_vid,omitempty"`
	DownloadModePID   string `json:"download_mode_pid,omitempty"`
	RecoveryPartition string `json:"recovery_partition,omitempty"`
}

// PartitionMap maps logical partition names to block devices.
type PartitionMap struct {
	EFS      string `json:"efs,omitempty"`
	Boot     string `json:"boot,omitempty"`
	Recovery string `json:"recovery,omitempty"`
	System   string `json:"system,omitempty"`
	Userdata string `json:"userdata,omitempty"`
}

// DeviceProfile declaratively describes one supported device or OS target.
type DeviceProfile struct {
	ID                string       `json:"id"`
	Name              string       `json:"name"`
	Subtitle          string       `json:"subtitle,omitempty"`
	Category          string       `json:"category"` // mobile | pc | sbc
	Status            string       `json:"status"`   // stable | preview | ready | coming_soon | custom
	Folder            string       `json:"folder,omitempty"`
	Repo              string       `json:"repo,omitempty"`
	TagPrefixes       []string     `json:"tag_prefixes,omitempty"`
	AssetGlob         string       `json:"asset_glob,omitempty"`
	PortableAssetGlob string       `json:"portable_asset_glob,omitempty"`
	ChecksumAsset     string       `json:"checksum_asset,omitempty"`
	FlashMethod       string       `json:"flash_method"` // twrp_adb | usb_dual
	Matchers          []string     `json:"matchers,omitempty"`
	ExcludeMatchers   []string     `json:"exclude_matchers,omitempty"`
	MinDataMB         int64        `json:"min_data_mb,omitempty"`
	MinBatteryPct     int          `json:"min_battery_pct,omitempty"`
	MinDiskGB         int          `json:"min_disk_gb,omitempty"`
	Partitions        PartitionMap `json:"partitions,omitempty"`
	RescueURL         string       `json:"rescue_url,omitempty"`
	TWRP              *TWRPConfig  `json:"twrp,omitempty"`
	Notes             string       `json:"notes,omitempty"`
	Custom            bool         `json:"custom,omitempty"`
}

// Catalog wraps devices.json.
type Catalog struct {
	SchemaVersion int             `json:"schema_version"`
	UpdatedAt     string          `json:"updated_at,omitempty"`
	CatalogName   string          `json:"catalog_name,omitempty"`
	Maintainer    string          `json:"maintainer,omitempty"`
	Devices       []DeviceProfile `json:"devices"`
}

var idRe = regexp.MustCompile(`^[a-z0-9][a-z0-9\-_]{0,48}$`)
var repoRe = regexp.MustCompile(`^[A-Za-z0-9_.\-]+/[A-Za-z0-9_.\-]+$`)

// DataDir returns %LOCALAPPDATA%\PortixStudio (or XDG equivalent).
func DataDir() string {
	if lad := os.Getenv("LOCALAPPDATA"); lad != "" {
		return filepath.Join(lad, "PortixStudio")
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".config", "PortixStudio")
	}
	return filepath.Join(os.TempDir(), "PortixStudio")
}

// LoadEmbedded parses the compiled-in devices.json fallback.
func LoadEmbedded() (*Catalog, error) {
	raw, err := embeddedFS.ReadFile("devices.json")
	if err != nil {
		return nil, err
	}
	var cat Catalog
	if err := json.Unmarshal(raw, &cat); err != nil {
		return nil, fmt.Errorf("invalid embedded devices.json: %w", err)
	}
	return &cat, nil
}

// ValidateProfile checks a DeviceProfile before saving or trusting remote entries.
func ValidateProfile(p DeviceProfile) error {
	p.ID = strings.TrimSpace(strings.ToLower(p.ID))
	if !idRe.MatchString(p.ID) {
		return fmt.Errorf("invalid device id %q (use lowercase letters, digits, - or _)", p.ID)
	}
	if strings.TrimSpace(p.Name) == "" {
		return errors.New("device name is required")
	}
	switch p.Category {
	case "mobile", "pc", "sbc":
	default:
		return fmt.Errorf("invalid category %q (expected mobile, pc, or sbc)", p.Category)
	}
	switch p.FlashMethod {
	case "twrp_adb", "usb_dual":
	default:
		return fmt.Errorf("invalid flash_method %q", p.FlashMethod)
	}
	if p.Repo != "" && !repoRe.MatchString(strings.TrimSpace(p.Repo)) {
		return fmt.Errorf("invalid GitHub repo %q (expected owner/name)", p.Repo)
	}
	if p.TWRP != nil && p.TWRP.URL != "" && !strings.HasPrefix(p.TWRP.URL, "https://") {
		return fmt.Errorf("TWRP URL must use https://")
	}
	return nil
}

// SyncRemote downloads catalogURL, validates every device entry, and saves a local cache.
func SyncRemote(catalogURL string) (*Catalog, error) {
	if strings.TrimSpace(catalogURL) == "" {
		catalogURL = DefaultCatalogURL
	}
	if !strings.HasPrefix(catalogURL, "https://") && !strings.HasPrefix(catalogURL, "http://127.0.0.1") {
		return nil, fmt.Errorf("catalog URL must use https://")
	}
	client := &http.Client{Timeout: 12 * time.Second}
	req, err := http.NewRequest("GET", catalogURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "PortixStudio/1.0")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("catalog HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return nil, err
	}
	var cat Catalog
	if err := json.Unmarshal(data, &cat); err != nil {
		return nil, fmt.Errorf("invalid remote catalog JSON: %w", err)
	}
	if cat.SchemaVersion != 1 {
		return nil, fmt.Errorf("unsupported catalog schema_version %d", cat.SchemaVersion)
	}
	valid := make([]DeviceProfile, 0, len(cat.Devices))
	for _, d := range cat.Devices {
		if err := ValidateProfile(d); err != nil {
			continue
		}
		valid = append(valid, d)
	}
	if len(valid) == 0 {
		return nil, errors.New("remote catalog contained no valid device profiles")
	}
	cat.Devices = valid

	cachePath := filepath.Join(DataDir(), "remote-devices.json")
	if err := os.MkdirAll(filepath.Dir(cachePath), 0755); err == nil {
		_ = writeFileAtomic(cachePath, data)
	}
	return &cat, nil
}

// LoadCustomDevices loads user-registered profiles from customPath.
func LoadCustomDevices(customPath string) ([]DeviceProfile, error) {
	if customPath == "" {
		customPath = filepath.Join(DataDir(), "custom-devices.json")
	}
	raw, err := os.ReadFile(customPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var devs []DeviceProfile
	if err := json.Unmarshal(raw, &devs); err != nil {
		return nil, err
	}
	for i := range devs {
		devs[i].Custom = true
	}
	return devs, nil
}

// SaveCustomDevices persists custom profiles atomically.
func SaveCustomDevices(customPath string, devs []DeviceProfile) error {
	if customPath == "" {
		customPath = filepath.Join(DataDir(), "custom-devices.json")
	}
	if err := os.MkdirAll(filepath.Dir(customPath), 0755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(devs, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(customPath, data)
}

// MergeCatalogs combines base catalog (embedded or remote) with custom profiles.
// Custom entries override matching IDs or append cleanly.
func MergeCatalogs(base *Catalog, custom []DeviceProfile) []DeviceProfile {
	out := make([]DeviceProfile, 0, len(base.Devices)+len(custom))
	idxByID := make(map[string]int, len(base.Devices))
	for _, d := range base.Devices {
		idxByID[d.ID] = len(out)
		out = append(out, d)
	}
	for _, c := range custom {
		c.Custom = true
		if c.Status == "" {
			c.Status = "custom"
		}
		if idx, exists := idxByID[c.ID]; exists {
			out[idx] = c
		} else {
			idxByID[c.ID] = len(out)
			out = append(out, c)
		}
	}
	return out
}

// LoadAll returns the best available catalog (cached remote if newer/present, else embedded) merged with custom profiles.
func LoadAll(customPath string) ([]DeviceProfile, string, error) {
	base, err := LoadEmbedded()
	if err != nil {
		return nil, "", err
	}
	source := "embedded"
	cachePath := filepath.Join(DataDir(), "remote-devices.json")
	if raw, rerr := os.ReadFile(cachePath); rerr == nil {
		var remote Catalog
		if json.Unmarshal(raw, &remote) == nil && remote.SchemaVersion == 1 && len(remote.Devices) > 0 {
			base = &remote
			source = "cached-remote"
		}
	}
	custom, err := LoadCustomDevices(customPath)
	if err != nil {
		return MergeCatalogs(base, nil), source, err
	}
	return MergeCatalogs(base, custom), source, nil
}

// FindByID retrieves a single device profile by ID.
func FindByID(devs []DeviceProfile, id string) (*DeviceProfile, bool) {
	for i := range devs {
		if strings.EqualFold(devs[i].ID, id) {
			return &devs[i], true
		}
	}
	return nil, false
}

// MatchesHardware checks device/model/bootloader against profile matchers & exclude_matchers.
func (p DeviceProfile) MatchesHardware(device, model, bootloader string) bool {
	combo := strings.ToLower(strings.TrimSpace(device + " " + model + " " + bootloader))
	if combo == "" {
		return false
	}
	for _, ex := range p.ExcludeMatchers {
		ex = strings.ToLower(strings.TrimSpace(ex))
		if ex != "" && strings.Contains(combo, ex) {
			return false
		}
	}
	if len(p.Matchers) == 0 {
		return true
	}
	for _, m := range p.Matchers {
		m = strings.ToLower(strings.TrimSpace(m))
		if m != "" && strings.Contains(combo, m) {
			return true
		}
	}
	return false
}

func writeFileAtomic(dest string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(dest), ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, dest); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}
