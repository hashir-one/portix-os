package netos

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

var wifiSaveMu sync.Mutex

// WifiProfile describes a saved NetworkManager Wi-Fi connection with priority failover.
type WifiProfile struct {
	Name        string `json:"name"`
	SSID        string `json:"ssid"`
	Priority    int    `json:"priority"`
	AutoConnect bool   `json:"auto_connect"`
	Hidden      bool   `json:"hidden"`
	Active      bool   `json:"active"`
	SignalPct   int    `json:"signal_pct"`
	InRange     bool   `json:"in_range"`
}

// WifiScanNet describes a nearby Wi-Fi network discovered via nmcli.
type WifiScanNet struct {
	SSID      string `json:"ssid"`
	SignalPct int    `json:"signal_pct"`
	Security  string `json:"security"`
	InUse     bool   `json:"in_use"`
	Saved     bool   `json:"saved"`
}

// WifiOverview bundles adapter diagnostics, saved profiles & live scan.
type WifiOverview struct {
	Iface        string        `json:"iface"`
	Driver       string        `json:"driver"`
	Connected    string        `json:"connected"`
	SignalPct    int           `json:"signal_pct"`
	SoftBlocked  bool          `json:"soft_blocked"`
	HardBlocked  bool          `json:"hard_blocked"`
	InetFailover bool          `json:"inet_failover"`
	Saved        []WifiProfile `json:"saved"`
	Nearby       []WifiScanNet `json:"nearby"`
}

func runCmdTimeout(timeout time.Duration, name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return exec.CommandContext(ctx, name, args...).Output()
}

func runCmdCombinedTimeout(timeout time.Duration, name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return exec.CommandContext(ctx, name, args...).CombinedOutput()
}

func unescapeNMValue(s string) string {
	var b strings.Builder
	esc := false
	for _, r := range s {
		if esc {
			b.WriteRune(r)
			esc = false
			continue
		}
		if r == '\\' {
			esc = true
			continue
		}
		b.WriteRune(r)
	}
	if esc {
		b.WriteRune('\\')
	}
	return b.String()
}

// escapeGKeyFile escapes GLib GKeyFile string values (backslashes, leading/trailing spaces, control chars).
func escapeGKeyFile(s string) string {
	s = strings.ReplaceAll(s, "\\", "\\\\")
	s = strings.ReplaceAll(s, "\t", "\\t")
	s = strings.ReplaceAll(s, ";", "\\;")
	if strings.HasPrefix(s, " ") {
		s = "\\s" + s[1:]
	}
	if strings.HasPrefix(s, "#") {
		s = "\\#" + s[1:]
	}
	return s
}

func isValidWPAPSK(psk string) bool {
	if len(psk) == 64 {
		if _, err := hex.DecodeString(psk); err == nil {
			return true
		}
	}
	if len(psk) < 8 || len(psk) > 63 {
		return false
	}
	for i := 0; i < len(psk); i++ {
		if psk[i] < 0x20 || psk[i] > 0x7e {
			return false
		}
	}
	return true
}

// ParseNMCliSaved parses `nmcli -t -f NAME,TYPE,AUTOCONNECT,AUTOCONNECT-PRIORITY,ACTIVE connection show`.
func ParseNMCliSaved(raw string) []WifiProfile {
	var out []WifiProfile
	for _, ln := range strings.Split(raw, "\n") {
		ln = strings.TrimSpace(ln)
		if ln == "" {
			continue
		}
		parts := splitEscapedColon(ln)
		if len(parts) < 5 || parts[1] != "802-11-wireless" {
			continue
		}
		prio, _ := strconv.Atoi(parts[3])
		out = append(out, WifiProfile{
			Name:        parts[0],
			SSID:        parts[0],
			Priority:    prio,
			AutoConnect: parts[2] == "yes",
			Active:      parts[4] == "yes",
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Priority != out[j].Priority {
			return out[i].Priority > out[j].Priority
		}
		return out[i].SSID < out[j].SSID
	})
	return out
}

// ParseNMCliScan parses `nmcli -t -f IN-USE,SSID,SIGNAL,SECURITY device wifi list`.
func ParseNMCliScan(raw string, saved map[string]bool) []WifiScanNet {
	best := map[string]WifiScanNet{}
	for _, ln := range strings.Split(raw, "\n") {
		parts := splitEscapedColon(strings.TrimSpace(ln))
		if len(parts) < 4 || strings.TrimSpace(parts[1]) == "" {
			continue
		}
		sig, _ := strconv.Atoi(parts[2])
		ssid := parts[1]
		item := WifiScanNet{
			SSID:      ssid,
			SignalPct: sig,
			Security:  parts[3],
			InUse:     parts[0] == "*",
			Saved:     saved[ssid],
		}
		// Never overwrite an active (InUse) BSSID with a stronger inactive BSSID of the same SSID!
		if prev, ok := best[ssid]; !ok || item.InUse || (!prev.InUse && item.SignalPct > prev.SignalPct) {
			best[ssid] = item
		}
	}
	out := make([]WifiScanNet, 0, len(best))
	for _, v := range best {
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].InUse != out[j].InUse {
			return out[i].InUse
		}
		return out[i].SignalPct > out[j].SignalPct
	})
	return out
}

func splitEscapedColon(s string) []string {
	var out []string
	var cur strings.Builder
	esc := false
	for _, r := range s {
		if esc {
			cur.WriteRune(r)
			esc = false
			continue
		}
		if r == '\\' {
			esc = true
			continue
		}
		if r == ':' {
			out = append(out, cur.String())
			cur.Reset()
			continue
		}
		cur.WriteRune(r)
	}
	if esc {
		cur.WriteRune('\\')
	}
	out = append(out, cur.String())
	return out
}

// WifiStatus collects live NetworkManager + rfkill state (cached scan).
func WifiStatus(failoverOn bool, demo bool) WifiOverview {
	return WifiStatusWithRescan(failoverOn, false, demo)
}

// WifiStatusWithRescan collects live NetworkManager + rfkill state, optionally forcing a fresh Wi-Fi scan.
func WifiStatusWithRescan(failoverOn, rescan bool, demo bool) WifiOverview {
	if demo {
		return DemoWifiOverview(failoverOn)
	}
	ov := WifiOverview{InetFailover: failoverOn, Saved: []WifiProfile{}, Nearby: []WifiScanNet{}}
	if out, err := runCmdTimeout(3*time.Second, "rfkill", "list", "wifi"); err == nil {
		s := string(out)
		ov.SoftBlocked = strings.Contains(s, "Soft blocked: yes")
		ov.HardBlocked = strings.Contains(s, "Hard blocked: yes")
	}
	if out, err := runCmdTimeout(4*time.Second, "nmcli", "-t", "-f", "DEVICE,TYPE,STATE,CONNECTION", "device", "status"); err == nil {
		for _, ln := range strings.Split(string(out), "\n") {
			p := splitEscapedColon(strings.TrimSpace(ln))
			if len(p) >= 4 && p[1] == "wifi" {
				ov.Iface = p[0]
				if p[2] == "connected" {
					ov.Connected = p[3]
				}
				break
			}
		}
	}
	if ov.Iface != "" && IsSafeIFace(ov.Iface) {
		if drv, err := os.Readlink(filepath.Join("/sys/class/net", ov.Iface, "device/driver")); err == nil {
			ov.Driver = filepath.Base(drv)
		}
	}
	if out, err := runCmdTimeout(5*time.Second, "nmcli", "-t", "-f", "UUID,NAME,TYPE,AUTOCONNECT,AUTOCONNECT-PRIORITY,ACTIVE", "connection", "show"); err == nil {
		for _, ln := range strings.Split(string(out), "\n") {
			p := splitEscapedColon(strings.TrimSpace(ln))
			if len(p) < 6 || p[2] != "802-11-wireless" {
				continue
			}
			prio, _ := strconv.Atoi(p[4])
			ssid := p[1]
			hidden := false
			if sOut, sErr := runCmdTimeout(3*time.Second, "nmcli", "-g", "802-11-wireless.ssid,802-11-wireless.hidden", "connection", "show", "uuid", p[0]); sErr == nil {
				lines := strings.Split(strings.TrimRight(string(sOut), "\n"), "\n")
				if len(lines) >= 1 && strings.TrimSpace(lines[0]) != "" {
					ssid = unescapeNMValue(strings.TrimSpace(lines[0]))
				}
				if len(lines) >= 2 && strings.TrimSpace(lines[1]) == "yes" {
					hidden = true
				}
			}
			ov.Saved = append(ov.Saved, WifiProfile{
				Name:        p[1],
				SSID:        ssid,
				Priority:    prio,
				AutoConnect: p[3] == "yes",
				Hidden:      hidden,
				Active:      p[5] == "yes",
			})
		}
		sort.Slice(ov.Saved, func(i, j int) bool {
			if ov.Saved[i].Priority != ov.Saved[j].Priority {
				return ov.Saved[i].Priority > ov.Saved[j].Priority
			}
			return ov.Saved[i].SSID < ov.Saved[j].SSID
		})
	}
	savedMap := map[string]bool{}
	for _, s := range ov.Saved {
		savedMap[s.SSID] = true
	}
	rescanMode := "no"
	scanTimeout := 8 * time.Second
	if rescan {
		rescanMode = "yes"
		scanTimeout = 20 * time.Second
	}
	if out, err := runCmdTimeout(scanTimeout, "nmcli", "-t", "-f", "IN-USE,SSID,SIGNAL,SECURITY", "device", "wifi", "list", "--rescan", rescanMode); err == nil {
		ov.Nearby = ParseNMCliScan(string(out), savedMap)
		if ov.Nearby == nil {
			ov.Nearby = []WifiScanNet{}
		}
	}
	sigMap := map[string]int{}
	for _, n := range ov.Nearby {
		sigMap[n.SSID] = n.SignalPct
		if n.InUse {
			ov.SignalPct = n.SignalPct
		}
	}
	for i := range ov.Saved {
		if sig, ok := sigMap[ov.Saved[i].SSID]; ok {
			ov.Saved[i].InRange = true
			ov.Saved[i].SignalPct = sig
		}
	}
	return ov
}

func findWifiUUIDByName(name string) string {
	out, err := runCmdTimeout(4*time.Second, "nmcli", "-t", "-f", "UUID,NAME,TYPE", "connection", "show")
	if err != nil {
		return ""
	}
	for _, ln := range strings.Split(string(out), "\n") {
		p := splitEscapedColon(strings.TrimSpace(ln))
		if len(p) >= 3 && p[1] == name && p[2] == "802-11-wireless" {
			return p[0]
		}
	}
	return ""
}

var nonSlugRe = regexp.MustCompile(`[^a-zA-Z0-9._-]+`)

func randomUUIDv4() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

func findWifiProfileBySSID(ssid string) (uuid, name string) {
	out, err := runCmdTimeout(4*time.Second, "nmcli", "-t", "-f", "UUID,NAME,TYPE", "connection", "show")
	if err != nil {
		return "", ""
	}
	for _, ln := range strings.Split(string(out), "\n") {
		p := splitEscapedColon(strings.TrimSpace(ln))
		if len(p) < 3 || p[2] != "802-11-wireless" {
			continue
		}
		if sOut, sErr := runCmdTimeout(3*time.Second, "nmcli", "-g", "802-11-wireless.ssid", "connection", "show", "uuid", p[0]); sErr == nil {
			if unescapeNMValue(strings.TrimSpace(string(sOut))) == ssid {
				return p[0], p[1]
			}
		}
		if p[1] == ssid {
			return p[0], p[1]
		}
	}
	return "", ""
}

func renderNMKeyfile(id, uuid, ssid, psk, keyMgmt string, priority int, hidden, autoConnect bool) string {
	ac := "true"
	if !autoConnect {
		ac = "false"
	}
	hid := "false"
	if hidden {
		hid = "true"
	}
	if keyMgmt == "" {
		keyMgmt = "wpa-psk"
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "[connection]\nid=%s\nuuid=%s\ntype=wifi\nautoconnect=%s\nautoconnect-priority=%d\n\n",
		escapeGKeyFile(id), uuid, ac, priority)
	fmt.Fprintf(&sb, "[wifi]\nmode=infrastructure\nssid=%s\nhidden=%s\n\n", escapeGKeyFile(ssid), hid)
	if psk != "" {
		fmt.Fprintf(&sb, "[wifi-security]\nkey-mgmt=%s\npsk=%s\n\n", keyMgmt, escapeGKeyFile(psk))
	}
	sb.WriteString("[ipv4]\nmethod=auto\n\n[ipv6]\naddr-gen-mode=default\nmethod=auto\n")
	return sb.String()
}

func detectAPKeyMgmt(ssid string) string {
	out, err := runCmdTimeout(6*time.Second, "nmcli", "-t", "-f", "SSID,SECURITY", "device", "wifi", "list", "--rescan", "no")
	if err != nil {
		return "wpa-psk"
	}
	for _, ln := range strings.Split(string(out), "\n") {
		p := splitEscapedColon(strings.TrimSpace(ln))
		if len(p) >= 2 && p[0] == ssid {
			sec := strings.ToUpper(p[1])
			if strings.Contains(sec, "SAE") && !strings.Contains(sec, "WPA2") {
				return "sae"
			}
			return "wpa-psk"
		}
	}
	return "wpa-psk"
}

// WifiSaveAndConnect persists a NetworkManager 0600 keyfile (zero PSK in argv), validates PSK,
// backs up existing keyfile and restores it if `connection up` fails so headless servers aren't locked out!
func WifiSaveAndConnect(ssid, psk string, priority int, hidden, autoConnect bool, demo bool) error {
	ssid = SanitizeSSID(ssid)
	if ssid == "" {
		return fmt.Errorf("empty or invalid SSID")
	}
	if strings.ContainsAny(psk, "\r\n\x00") {
		return fmt.Errorf("invalid Wi-Fi password")
	}
	if psk != "" && !isValidWPAPSK(psk) {
		return fmt.Errorf("Wi-Fi password must be 8-63 printable ASCII characters (or 64 hex)")
	}
	if demo {
		return nil
	}
	wifiSaveMu.Lock()
	defer wifiSaveMu.Unlock()

	if rfOut, rErr := runCmdTimeout(3*time.Second, "rfkill", "list", "wifi"); rErr == nil && strings.Contains(string(rfOut), "Hard blocked: yes") {
		return fmt.Errorf("Wi-Fi radio is hardware-blocked by physical switch")
	}
	_, _ = runCmdTimeout(3*time.Second, "rfkill", "unblock", "wifi")
	_, _ = runCmdTimeout(4*time.Second, "nmcli", "radio", "wifi", "on")

	uuid, profName := findWifiProfileBySSID(ssid)
	isNew := uuid == ""
	if isNew {
		uuid = randomUUIDv4()
		profName = ssid
	}
	profName = strings.ReplaceAll(strings.ReplaceAll(profName, "\r", ""), "\n", "")

	const nmDir = "/etc/NetworkManager/system-connections"
	_ = os.MkdirAll(nmDir, 0755)
	if !isNew && psk == "" {
		ac := "yes"
		if !autoConnect {
			ac = "no"
		}
		hid := "no"
		if hidden {
			hid = "yes"
		}
		if out, err := runCmdCombinedTimeout(8*time.Second, "nmcli", "connection", "modify", "uuid", uuid,
			"connection.autoconnect", ac,
			"connection.autoconnect-priority", strconv.Itoa(priority),
			"802-11-wireless.hidden", hid); err != nil {
			return fmt.Errorf("%s", strings.TrimSpace(string(out)))
		}
		if out, err := runCmdCombinedTimeout(25*time.Second, "nmcli", "connection", "up", "uuid", uuid); err != nil {
			return fmt.Errorf("%s", strings.TrimSpace(string(out)))
		}
		return nil
	}

	slug := strings.Trim(nonSlugRe.ReplaceAllString(profName, "-"), "-.")
	if slug == "" {
		slug = "portix-wifi"
	}
	if len(slug) > 40 {
		slug = slug[:40]
	}
	kfPath := filepath.Join(nmDir, fmt.Sprintf("portix-%s-%s.nmconnection", slug, uuid[:8]))
	if !isNew {
		if fOut, fErr := runCmdTimeout(3*time.Second, "nmcli", "-g", "connection.filename", "connection", "show", "uuid", uuid); fErr == nil {
			if existing := filepath.Clean(strings.TrimSpace(string(fOut))); existing != "" && strings.HasPrefix(existing, nmDir+"/") {
				kfPath = existing
			}
		}
	}
	var prevBytes []byte
	hadPrev := false
	if b, rerr := os.ReadFile(kfPath); rerr == nil {
		prevBytes = b
		hadPrev = true
	}
	keyMgmt := detectAPKeyMgmt(ssid)
	tmpPath := kfPath + ".tmp"
	if err := os.WriteFile(tmpPath, []byte(renderNMKeyfile(profName, uuid, ssid, psk, keyMgmt, priority, hidden, autoConnect)), 0600); err != nil {
		return fmt.Errorf("write wifi keyfile: %w", err)
	}
	if err := os.Rename(tmpPath, kfPath); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("install wifi keyfile: %w", err)
	}
	if out, err := runCmdCombinedTimeout(10*time.Second, "nmcli", "connection", "reload"); err != nil {
		if hadPrev {
			_ = os.WriteFile(kfPath, prevBytes, 0600)
			_, _ = runCmdTimeout(8*time.Second, "nmcli", "connection", "reload")
		} else {
			_ = os.Remove(kfPath)
		}
		return fmt.Errorf("nmcli reload: %s", strings.TrimSpace(string(out)))
	}
	if out, err := runCmdCombinedTimeout(25*time.Second, "nmcli", "connection", "up", "uuid", uuid); err != nil {
		if hadPrev {
			_ = os.WriteFile(kfPath, prevBytes, 0600)
			_, _ = runCmdTimeout(8*time.Second, "nmcli", "connection", "reload")
		} else {
			_ = os.Remove(kfPath)
			_, _ = runCmdTimeout(8*time.Second, "nmcli", "connection", "reload")
		}
		return fmt.Errorf("%s", strings.TrimSpace(string(out)))
	}
	return nil
}

func WifiSetPriority(name string, prio int, autoConnect bool, demo bool) error {
	name = strings.TrimSpace(name)
	if name == "" || strings.HasPrefix(name, "-") {
		return fmt.Errorf("invalid profile name")
	}
	if prio < -999 || prio > 999 {
		return fmt.Errorf("priority must be between -999 and 999")
	}
	if demo {
		return nil
	}
	uuid := findWifiUUIDByName(name)
	if uuid == "" {
		return fmt.Errorf("profile %q is not a Wi-Fi connection", name)
	}
	ac := "yes"
	if !autoConnect {
		ac = "no"
	}
	out, err := runCmdCombinedTimeout(8*time.Second, "nmcli", "connection", "modify", "uuid", uuid, "connection.autoconnect-priority", strconv.Itoa(prio), "connection.autoconnect", ac)
	if err != nil {
		return fmt.Errorf("%s", strings.TrimSpace(string(out)))
	}
	return nil
}

func WifiForget(name string, demo bool) error {
	name = strings.TrimSpace(name)
	if name == "" || strings.HasPrefix(name, "-") {
		return fmt.Errorf("invalid profile name")
	}
	if demo {
		return nil
	}
	uuid := findWifiUUIDByName(name)
	if uuid == "" {
		return fmt.Errorf("refusing to delete non-Wi-Fi profile %q", name)
	}
	out, err := runCmdCombinedTimeout(8*time.Second, "nmcli", "connection", "delete", "uuid", uuid)
	if err != nil {
		return fmt.Errorf("%s", strings.TrimSpace(string(out)))
	}
	return nil
}
