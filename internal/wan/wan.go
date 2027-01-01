package wan

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/Muhammedhashirm009/portix/internal/database"
)

// Config holds persisted WAN / future Cellular SIM preferences.
// Never store plaintext SIM PINs here.
type Config struct {
	Mode          string `json:"mode"` // wifi | usb_rndis | cellular
	APN           string `json:"apn"`
	AuthType      string `json:"auth_type"` // none | pap | chap
	Username      string `json:"username"`
	SIMSlot       int    `json:"sim_slot"`
	PreferIPv6    bool   `json:"prefer_ipv6"`
	MTU           int    `json:"mtu"`
	Roaming       bool   `json:"roaming"`
	AutoReconnect bool   `json:"auto_reconnect"`
}

// CellularStatus summarizes read-only cellular modem capability for the current device.
type CellularStatus struct {
	Supported   bool     `json:"supported"`
	Backend     string   `json:"backend"` // "none" | "modemmanager"
	DeviceNodes []string `json:"device_nodes"`
	Reason      string   `json:"reason"`
	Uplinks     []string `json:"uplinks"`
	Config      Config   `json:"config"`
}

// Hooks replaceable in unit tests.
var (
	lookPathFunc = exec.LookPath
	globFunc     = filepath.Glob
	readFileFunc = os.ReadFile
)

// ProbeCellular detects whether this host exposes usable cellular modem userspace.
func ProbeCellular() CellularStatus {
	st := CellularStatus{
		Supported:   false,
		Backend:     "none",
		DeviceNodes: []string{},
		Uplinks:     detectActiveUplinks(),
		Config:      LoadConfig(),
	}

	patterns := []string{"/dev/cdc-wdm*", "/dev/umts*", "/dev/ttyUSB*", "/dev/wwan*"}
	seen := map[string]bool{}
	for _, pat := range patterns {
		matches, _ := globFunc(pat)
		for _, m := range matches {
			if !seen[m] {
				seen[m] = true
				st.DeviceNodes = append(st.DeviceNodes, m)
			}
		}
	}
	sort.Strings(st.DeviceNodes)

	_, mmErr := lookPathFunc("mmcli")
	if mmErr == nil && len(st.DeviceNodes) > 0 {
		st.Supported = true
		st.Backend = "modemmanager"
		st.Reason = "ModemManager userspace detected — ready for cellular configuration."
		return st
	}
	if len(st.DeviceNodes) > 0 {
		st.Reason = "Modem kernel device nodes found, but ModemManager (mmcli) is not installed on this OS build."
		return st
	}
	st.Reason = "No cellular modem userspace on this device (Wi-Fi / USB RNDIS mode). Ready for future ModemManager-supported hardware."
	return st
}

func detectActiveUplinks() []string {
	var out []string
	for _, ifc := range []string{"wlan0", "eth0", "rndis0", "usb0"} {
		if b, err := readFileFunc("/sys/class/net/" + ifc + "/operstate"); err == nil {
			s := strings.TrimSpace(string(b))
			if s == "up" || s == "unknown" {
				out = append(out, ifc)
			}
		}
	}
	if out == nil {
		out = []string{}
	}
	return out
}

// LoadConfig reads persisted WAN/SIM preferences from SQLite.
func LoadConfig() Config {
	cfg := Config{
		Mode:          "wifi",
		AuthType:      "none",
		SIMSlot:       1,
		PreferIPv6:    true,
		AutoReconnect: true,
	}
	db := database.DB()
	if db == nil {
		return cfg
	}
	var prefV6, roam, autoRec int
	err := db.QueryRow(
		`SELECT COALESCE(mode,'wifi'), COALESCE(apn,''), COALESCE(auth_type,'none'),
		        COALESCE(username,''), COALESCE(sim_slot,1), COALESCE(prefer_ipv6,1),
		        COALESCE(mtu,0), COALESCE(roaming,0), COALESCE(auto_reconnect,1)
		 FROM wan_config WHERE id = 1`,
	).Scan(&cfg.Mode, &cfg.APN, &cfg.AuthType, &cfg.Username, &cfg.SIMSlot, &prefV6, &cfg.MTU, &roam, &autoRec)
	if err == nil {
		cfg.PreferIPv6 = prefV6 != 0
		cfg.Roaming = roam != 0
		cfg.AutoReconnect = autoRec != 0
	}
	return cfg
}

// ValidateConfig checks user-submitted WAN/SIM preferences.
func ValidateConfig(c *Config) error {
	c.Mode = strings.ToLower(strings.TrimSpace(c.Mode))
	switch c.Mode {
	case "", "wifi":
		c.Mode = "wifi"
	case "usb_rndis", "cellular":
	default:
		return fmt.Errorf("mode must be wifi, usb_rndis, or cellular")
	}
	c.APN = strings.TrimSpace(c.APN)
	if len(c.APN) > 64 || strings.ContainsAny(c.APN, " \t\r\n;") {
		return fmt.Errorf("invalid APN")
	}
	c.AuthType = strings.ToLower(strings.TrimSpace(c.AuthType))
	switch c.AuthType {
	case "", "none":
		c.AuthType = "none"
	case "pap", "chap":
	default:
		return fmt.Errorf("auth_type must be none, pap, or chap")
	}
	c.Username = strings.TrimSpace(c.Username)
	if len(c.Username) > 64 || strings.ContainsAny(c.Username, "\r\n") {
		return fmt.Errorf("invalid username")
	}
	if c.SIMSlot != 1 && c.SIMSlot != 2 {
		c.SIMSlot = 1
	}
	if c.MTU != 0 && (c.MTU < 1280 || c.MTU > 1500) {
		return fmt.Errorf("mtu must be 0 (auto) or between 1280 and 1500")
	}
	return nil
}

// SaveConfig validates and persists WAN/SIM preferences into SQLite.
func SaveConfig(c Config) error {
	if err := ValidateConfig(&c); err != nil {
		return err
	}
	db := database.DB()
	if db == nil {
		return fmt.Errorf("database not initialized")
	}
	prefV6, roam, autoRec := 0, 0, 0
	if c.PreferIPv6 {
		prefV6 = 1
	}
	if c.Roaming {
		roam = 1
	}
	if c.AutoReconnect {
		autoRec = 1
	}
	_, err := db.Exec(
		`INSERT INTO wan_config (id, mode, apn, auth_type, username, sim_slot, prefer_ipv6, mtu, roaming, auto_reconnect, updated_at)
		 VALUES (1, ?, ?, ?, ?, ?, ?, ?, ?, ?, CURRENT_TIMESTAMP)
		 ON CONFLICT(id) DO UPDATE SET
		   mode=excluded.mode, apn=excluded.apn, auth_type=excluded.auth_type,
		   username=excluded.username, sim_slot=excluded.sim_slot, prefer_ipv6=excluded.prefer_ipv6,
		   mtu=excluded.mtu, roaming=excluded.roaming, auto_reconnect=excluded.auto_reconnect,
		   updated_at=CURRENT_TIMESTAMP`,
		c.Mode, c.APN, c.AuthType, c.Username, c.SIMSlot, prefV6, c.MTU, roam, autoRec,
	)
	return err
}
