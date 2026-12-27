package androidlab

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

// Telemetry represents live Android device health & keep-alive state.
type Telemetry struct {
	Source                     string  `json:"source"` // "companion-apk", "termux-api", "fallback"
	Model                      string  `json:"model"`
	Manufacturer               string  `json:"manufacturer"`
	AndroidVersion             string  `json:"android_version"`
	OSLabel                    string  `json:"os_label"`
	Hardware                   string  `json:"hardware"`
	CPUSummary                 string  `json:"cpu_summary"`
	CPUCurPct                  float64 `json:"cpu_cur_pct"`
	RxBytes                    uint64  `json:"rx_bytes"`
	TxBytes                    uint64  `json:"tx_bytes"`
	SDKInt                     int     `json:"sdk_int"`
	BatteryLevel               int     `json:"battery_level"`
	Charging                   bool    `json:"charging"`
	PluggedType                string  `json:"plugged_type"`
	BatteryTempC               float64 `json:"battery_temp_c"`
	BatteryHealth              string  `json:"battery_health"`
	ThermalWarning             bool    `json:"thermal_warning"`
	ThermalCritical            bool    `json:"thermal_critical"`
	WifiIP                     string  `json:"wifi_ip"`
	IgnoringBatteryOpts        bool    `json:"ignoring_battery_optimizations"`
	NotificationsEnabled       bool    `json:"notifications_enabled"`
	WakeLockHeld               bool    `json:"wake_lock_held"`
	WifiLockHeld               bool    `json:"wifi_lock_held"`
	ForegroundServiceActive    bool    `json:"foreground_service_active"`
	TotalRAMBytes              uint64  `json:"total_ram_bytes"`
	AvailRAMBytes              uint64  `json:"avail_ram_bytes"`
	TotalStorageBytes          uint64  `json:"total_storage_bytes"`
	AvailStorageBytes          uint64  `json:"avail_storage_bytes"`
	UptimeSec                  uint64  `json:"uptime_sec"`
	Arch                       string  `json:"arch"`
	KeepAliveRecommendations   []string `json:"keep_alive_recommendations"`
	Timestamp                  time.Time `json:"timestamp"`
}

// GetTelemetry queries the local Kotlin companion APK bridge first, then falls back cleanly.
func GetTelemetry() (*Telemetry, error) {
	if bridgeURL := strings.TrimSpace(os.Getenv("PORTIX_TELEMETRY_URL")); bridgeURL != "" {
		if t, err := fetchFromBridge(bridgeURL, os.Getenv("PORTIX_TELEMETRY_TOKEN")); err == nil {
			t.Arch = runtime.GOARCH
			enrichWarnings(t)
			return t, nil
		}
	}

	if t, err := fetchFromTermuxAPI(); err == nil {
		t.Arch = runtime.GOARCH
		enrichWarnings(t)
		return t, nil
	}

	t := &Telemetry{
		Source:    "fallback",
		Arch:      runtime.GOARCH,
		Timestamp: time.Now(),
	}
	if out, err := exec.Command("getprop", "ro.product.model").Output(); err == nil {
		t.Model = strings.TrimSpace(string(out))
	}
	if out, err := exec.Command("getprop", "ro.product.manufacturer").Output(); err == nil {
		t.Manufacturer = strings.TrimSpace(string(out))
	}
	if out, err := exec.Command("getprop", "ro.build.version.release").Output(); err == nil {
		t.AndroidVersion = strings.TrimSpace(string(out))
	}
	enrichWarnings(t)
	return t, nil
}

func fetchFromBridge(url, token string) (*Telemetry, error) {
	req, err := http.NewRequest("GET", strings.TrimRight(url, "/")+"/telemetry", nil)
	if err != nil {
		return nil, err
	}
	if token != "" {
		req.Header.Set("X-Portix-Token", token)
	}
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("bridge status %d", resp.StatusCode)
	}
	var t Telemetry
	if err := json.NewDecoder(resp.Body).Decode(&t); err != nil {
		return nil, err
	}
	t.Source = "companion-apk"
	t.Timestamp = time.Now()
	return &t, nil
}

func fetchFromTermuxAPI() (*Telemetry, error) {
	out, err := exec.Command("termux-battery-status").Output()
	if err != nil {
		return nil, err
	}
	var raw struct {
		Percentage  int     `json:"percentage"`
		Status      string  `json:"status"`
		Plugged     string  `json:"plugged"`
		Temperature float64 `json:"temperature"`
		Health      string  `json:"health"`
	}
	if err := json.Unmarshal(out, &raw); err != nil {
		return nil, err
	}
	return &Telemetry{
		Source:        "termux-api",
		BatteryLevel:  raw.Percentage,
		Charging:      raw.Status == "CHARGING" || raw.Status == "FULL",
		PluggedType:   raw.Plugged,
		BatteryTempC:  raw.Temperature,
		BatteryHealth: raw.Health,
		Timestamp:     time.Now(),
	}, nil
}

func enrichWarnings(t *Telemetry) {
	t.ThermalWarning = t.BatteryTempC >= 42.0
	t.ThermalCritical = t.BatteryTempC >= 46.0

	var recs []string
	if t.Source == "companion-apk" {
		if !t.IgnoringBatteryOpts {
			recs = append(recs, "Disable battery optimization (Unrestricted) so Android does not stop Portix.")
		}
		if !t.NotificationsEnabled {
			recs = append(recs, "Enable notifications to keep the 24/7 foreground service visible and alive.")
		}
		if !t.WakeLockHeld {
			recs = append(recs, "WakeLock is inactive — restart the Portix service from the Android app.")
		}
	}
	if t.ThermalWarning {
		recs = append(recs, fmt.Sprintf("Battery temperature is elevated (%.1f°C). Improve airflow or pause charging.", t.BatteryTempC))
	}
	if strings.Contains(strings.ToUpper(t.Manufacturer), "HUAWEI") || strings.Contains(strings.ToUpper(t.Manufacturer), "HONOR") {
		recs = append(recs, "On HarmonyOS/EMUI: set Settings -> Battery -> App launch -> Portix -> Manage manually (Auto-launch, Secondary launch, Run in background).")
	}
	t.KeepAliveRecommendations = recs
}
