package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

const wpaConfPath = "/etc/portix/wpa_supplicant.conf"

// SavedWifi represents one saved network block in /etc/portix/wpa_supplicant.conf.
type SavedWifi struct {
	SSID      string
	PSK       string // Quoted passphrase or raw 64-hex PSK
	PSKRaw    bool   // True when PSK was stored unquoted (64 hex chars)
	KeyMgmt   string // "NONE" for open networks, empty for default WPA-PSK
	Priority  int
	ScanSSID  bool
	RawExtras []string
}

func unquoteWPAVal(v string) (string, bool) {
	v = strings.TrimSpace(v)
	if len(v) >= 2 && v[0] == '"' && v[len(v)-1] == '"' {
		if u, err := strconv.Unquote(v); err == nil {
			return u, false
		}
		return v[1 : len(v)-1], false
	}
	return v, true
}

// ParseWPAConf parses every network={...} block from a wpa_supplicant.conf file.
func ParseWPAConf(raw string) []SavedWifi {
	var list []SavedWifi
	inNet := false
	var cur SavedWifi
	for _, rawLine := range strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if !inNet {
			if strings.HasPrefix(line, "network=") && strings.Contains(line, "{") {
				inNet = true
				cur = SavedWifi{}
			}
			continue
		}
		if line == "}" {
			if cur.SSID != "" {
				list = append(list, cur)
			}
			inNet = false
			continue
		}
		eq := strings.IndexByte(line, '=')
		if eq <= 0 {
			continue
		}
		k := strings.TrimSpace(line[:eq])
		val := strings.TrimSpace(line[eq+1:])
		switch k {
		case "ssid":
			s, _ := unquoteWPAVal(val)
			cur.SSID = s
		case "psk":
			s, isRaw := unquoteWPAVal(val)
			cur.PSK = s
			cur.PSKRaw = isRaw
		case "key_mgmt":
			cur.KeyMgmt = val
		case "priority":
			cur.Priority, _ = strconv.Atoi(val)
		case "scan_ssid":
			cur.ScanSSID = val == "1"
		default:
			cur.RawExtras = append(cur.RawExtras, k+"="+val)
		}
	}
	sort.SliceStable(list, func(i, j int) bool {
		return list[i].Priority > list[j].Priority
	})
	return list
}

// FormatWPAConf renders a multi-network wpa_supplicant.conf preserving ctrl_interface and priorities.
// First item receives the highest priority so wpa_supplicant prefers it first and auto-roams down the list.
func FormatWPAConf(list []SavedWifi) string {
	var b strings.Builder
	b.WriteString("ctrl_interface=/run/wpa_supplicant\nupdate_config=1\n")
	n := len(list)
	for i, w := range list {
		if w.SSID == "" {
			continue
		}
		prio := (n - i) * 10
		b.WriteString("\nnetwork={\n")
		fmt.Fprintf(&b, "\tssid=%q\n", w.SSID)
		if w.ScanSSID {
			b.WriteString("\tscan_ssid=1\n")
		}
		if w.PSK != "" {
			if w.PSKRaw {
				fmt.Fprintf(&b, "\tpsk=%s\n", w.PSK)
			} else {
				fmt.Fprintf(&b, "\tpsk=%q\n", w.PSK)
			}
		} else {
			km := w.KeyMgmt
			if km == "" {
				km = "NONE"
			}
			fmt.Fprintf(&b, "\tkey_mgmt=%s\n", km)
		}
		for _, ex := range w.RawExtras {
			fmt.Fprintf(&b, "\t%s\n", ex)
		}
		fmt.Fprintf(&b, "\tpriority=%d\n", prio)
		b.WriteString("}\n")
	}
	return b.String()
}

func writeWPAConfAtomic(path string, list []SavedWifi) error {
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(FormatWPAConf(list)), 0600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func LoadSavedWifis(path string) []SavedWifi {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	return ParseWPAConf(string(b))
}

func CountSavedWifis() int {
	return len(LoadSavedWifis(wpaConfPath))
}

func IsSavedWifi(list []SavedWifi, ssid string) bool {
	for _, w := range list {
		if w.SSID == ssid {
			return true
		}
	}
	return false
}

// UpsertSavedWifi adds or updates an AP profile without removing other saved APs.
func UpsertSavedWifi(path, ssid, password string, moveToTop, hidden bool) error {
	ssid = strings.TrimSpace(ssid)
	if ssid == "" {
		return fmt.Errorf("SSID cannot be empty")
	}
	list := LoadSavedWifis(path)
	entry := SavedWifi{SSID: ssid, ScanSSID: hidden}
	if password == "" {
		entry.KeyMgmt = "NONE"
	} else {
		entry.PSK = password
	}
	foundIdx := -1
	for i, w := range list {
		if w.SSID == ssid {
			foundIdx = i
			if len(w.RawExtras) > 0 {
				entry.RawExtras = w.RawExtras
			}
			if !hidden && w.ScanSSID {
				entry.ScanSSID = true
			}
			break
		}
	}
	if foundIdx >= 0 {
		if moveToTop {
			list = append([]SavedWifi{entry}, append(list[:foundIdx], list[foundIdx+1:]...)...)
		} else {
			list[foundIdx] = entry
		}
	} else {
		if moveToTop {
			list = append([]SavedWifi{entry}, list...)
		} else {
			list = append(list, entry)
		}
	}
	return writeWPAConfAtomic(path, list)
}

// PromoteSavedWifi moves an existing saved AP to priority #1 (primary).
func PromoteSavedWifi(path, ssid string) error {
	list := LoadSavedWifis(path)
	idx := -1
	for i, w := range list {
		if w.SSID == ssid {
			idx = i
			break
		}
	}
	if idx < 0 {
		return fmt.Errorf("network not found in saved profiles")
	}
	if idx == 0 {
		return nil
	}
	chosen := list[idx]
	next := append([]SavedWifi{chosen}, append(list[:idx], list[idx+1:]...)...)
	return writeWPAConfAtomic(path, next)
}

// RemoveSavedWifi removes only the specified SSID, preserving every backup AP.
func RemoveSavedWifi(path, ssid string) ([]SavedWifi, error) {
	list := LoadSavedWifis(path)
	var next []SavedWifi
	for _, w := range list {
		if w.SSID != ssid {
			next = append(next, w)
		}
	}
	if len(next) == 0 {
		_ = os.Remove(path)
		return nil, nil
	}
	if err := writeWPAConfAtomic(path, next); err != nil {
		return list, err
	}
	return next, nil
}

func wpaNetworkIDForSSID(ssid string) (string, bool) {
	out, err := exec.Command("wpa_cli", "-i", "wlan0", "list_networks").Output()
	if err != nil {
		return "", false
	}
	for _, ln := range strings.Split(string(out), "\n")[1:] {
		cols := strings.Split(ln, "\t")
		if len(cols) >= 2 && cols[1] == ssid {
			return strings.TrimSpace(cols[0]), true
		}
	}
	return "", false
}

// ensureWifiRoamDaemons keeps background udhcpc and wpa_cli -a running so automatic failover
// to a backup saved AP immediately gets a fresh DHCP lease and DNS config on disconnect.
func ensureWifiRoamDaemons() {
	if exec.Command("pgrep", "-f", "udhcpc.*wlan0").Run() != nil {
		_ = exec.Command("udhcpc", "-b", "-i", "wlan0", "-p", "/run/udhcpc.wlan0.pid").Start()
	}
	if _, err := os.Stat("/etc/wpa_supplicant/wpa_cli.sh"); err == nil {
		if exec.Command("pgrep", "-f", "wpa_cli.*wlan0").Run() != nil {
			_ = exec.Command("wpa_cli", "-B", "-i", "wlan0", "-a", "/etc/wpa_supplicant/wpa_cli.sh").Run()
		}
	}
}

func applyWPAConfAndConnect(targetSSID string) (string, error) {
	_ = exec.Command("ip", "link", "set", "wlan0", "up").Run()
	reconfigured := false
	if exec.Command("pgrep", "-x", "wpa_supplicant").Run() == nil {
		if exec.Command("wpa_cli", "-i", "wlan0", "reconfigure").Run() == nil {
			reconfigured = true
			if id, ok := wpaNetworkIDForSSID(targetSSID); ok {
				_ = exec.Command("wpa_cli", "-i", "wlan0", "select_network", id).Run()
				// Re-enable all saved networks so automatic failover stays armed after selection!
				_ = exec.Command("wpa_cli", "-i", "wlan0", "enable_network", "all").Run()
			}
		}
	}
	if !reconfigured {
		_ = exec.Command("pkill", "-x", "wpa_supplicant").Run()
		time.Sleep(300 * time.Millisecond)
		if out, err := exec.Command("wpa_supplicant", "-B", "-i", "wlan0", "-c", wpaConfPath).CombinedOutput(); err != nil {
			return "", fmt.Errorf("wpa_supplicant: %s", strings.TrimSpace(string(out)))
		}
	}
	_ = exec.Command("iw", "dev", "wlan0", "set", "power_save", "off").Run()
	time.Sleep(1500 * time.Millisecond)
	// Grab an immediate lease, then leave background udhcpc + wpa_cli running for seamless failover.
	_ = exec.Command("pkill", "-f", "udhcpc.*wlan0").Run()
	_ = exec.Command("udhcpc", "-q", "-n", "-t", "6", "-i", "wlan0", "-p", "/run/udhcpc.wlan0.pid").Run()
	ensureWifiRoamDaemons()
	for i := 0; i < 12; i++ {
		if ip := ifaceIPv4("wlan0"); ip != "" {
			go func() {
				_ = exec.Command("ntpd", "-n", "-q", "-p", "pool.ntp.org").Run()
			}()
			return ip, nil
		}
		time.Sleep(500 * time.Millisecond)
	}
	return "", fmt.Errorf("connected to AP but no IPv4 lease yet")
}

// ConnectWifi upserts an AP as top priority (keeping all backup APs!) and connects to it.
func ConnectWifi(ssid, password string) (string, error) {
	if err := UpsertSavedWifi(wpaConfPath, ssid, password, true, false); err != nil {
		return "", err
	}
	return applyWPAConfAndConnect(ssid)
}

// SaveWifiOnly saves an AP (including offline/hidden backup routers) without disconnecting the current AP.
func SaveWifiOnly(ssid, password string, hidden bool) error {
	if err := UpsertSavedWifi(wpaConfPath, ssid, password, false, hidden); err != nil {
		return err
	}
	if exec.Command("pgrep", "-x", "wpa_supplicant").Run() == nil {
		_ = exec.Command("wpa_cli", "-i", "wlan0", "reconfigure").Run()
		ensureWifiRoamDaemons()
	}
	return nil
}

// ConnectSavedWifi promotes and connects to an already-saved AP without re-entering its password.
func ConnectSavedWifi(ssid string) (string, error) {
	if err := PromoteSavedWifi(wpaConfPath, ssid); err != nil {
		return "", err
	}
	return applyWPAConfAndConnect(ssid)
}

// PromoteWifi raises a saved AP to priority #1 and reloads wpa_supplicant without dropping link.
func PromoteWifi(ssid string) error {
	if err := PromoteSavedWifi(wpaConfPath, ssid); err != nil {
		return err
	}
	if exec.Command("pgrep", "-x", "wpa_supplicant").Run() == nil {
		_ = exec.Command("wpa_cli", "-i", "wlan0", "reconfigure").Run()
		ensureWifiRoamDaemons()
	}
	return nil
}

// ForgetWifi removes a single saved AP (or all if ssid == ""), keeping backup APs alive.
func ForgetWifi(ssid string) error {
	if ssid == "" {
		_ = exec.Command("pkill", "-x", "wpa_supplicant").Run()
		_ = exec.Command("pkill", "-f", "udhcpc.*wlan0").Run()
		_ = os.Remove(wpaConfPath)
		_ = exec.Command("ip", "addr", "flush", "dev", "wlan0").Run()
		return nil
	}
	remaining, err := RemoveSavedWifi(wpaConfPath, ssid)
	if err != nil {
		return err
	}
	if len(remaining) == 0 {
		_ = exec.Command("pkill", "-x", "wpa_supplicant").Run()
		_ = exec.Command("pkill", "-f", "udhcpc.*wlan0").Run()
		_ = exec.Command("ip", "addr", "flush", "dev", "wlan0").Run()
		return nil
	}
	if exec.Command("pgrep", "-x", "wpa_supplicant").Run() == nil {
		_ = exec.Command("wpa_cli", "-i", "wlan0", "reconfigure").Run()
		_ = exec.Command("wpa_cli", "-i", "wlan0", "reconnect").Run()
		ensureWifiRoamDaemons()
	}
	return nil
}
