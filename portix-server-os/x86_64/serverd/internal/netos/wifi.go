package netos

import (
	"crypto/rand"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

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
		if prev, ok := best[ssid]; !ok || item.SignalPct > prev.SignalPct || item.InUse {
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
	if out, err := exec.Command("rfkill", "list", "wifi").Output(); err == nil {
		s := string(out)
		ov.SoftBlocked = strings.Contains(s, "Soft blocked: yes")
		ov.HardBlocked = strings.Contains(s, "Hard blocked: yes")
	}
	if out, err := exec.Command("nmcli", "-t", "-f", "DEVICE,TYPE,STATE,CONNECTION", "device", "status").Output(); err == nil {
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
	if out, err := exec.Command("nmcli", "-t", "-f", "NAME,TYPE,AUTOCONNECT,AUTOCONNECT-PRIORITY,ACTIVE", "connection", "show").Output(); err == nil {
		ov.Saved = ParseNMCliSaved(string(out))
		if ov.Saved == nil {
			ov.Saved = []WifiProfile{}
		}
	}
	savedMap := map[string]bool{}
	for _, s := range ov.Saved {
		savedMap[s.SSID] = true
	}
	rescanMode := "no"
	if rescan {
		rescanMode = "yes"
	}
	if out, err := exec.Command("nmcli", "-t", "-f", "IN-USE,SSID,SIGNAL,SECURITY", "device", "wifi", "list", "--rescan", rescanMode).Output(); err == nil {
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

func isWifiProfile(name string) bool {
	out, err := exec.Command("nmcli", "-t", "-f", "NAME,TYPE", "connection", "show").Output()
	if err != nil {
		return false
	}
	for _, ln := range strings.Split(string(out), "\n") {
		p := splitEscapedColon(strings.TrimSpace(ln))
		if len(p) >= 2 && p[0] == name && p[1] == "802-11-wireless" {
			return true
		}
	}
	return false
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
	out, err := exec.Command("nmcli", "-t", "-f", "UUID,NAME,TYPE", "connection", "show").Output()
	if err != nil {
		return "", ""
	}
	for _, ln := range strings.Split(string(out), "\n") {
		p := splitEscapedColon(strings.TrimSpace(ln))
		if len(p) < 3 || p[2] != "802-11-wireless" {
			continue
		}
		if p[1] == ssid {
			return p[0], p[1]
		}
		if sOut, sErr := exec.Command("nmcli", "-g", "802-11-wireless.ssid", "connection", "show", "uuid", p[0]).Output(); sErr == nil {
			if strings.TrimSpace(string(sOut)) == ssid {
				return p[0], p[1]
			}
		}
	}
	return "", ""
}

func renderNMKeyfile(id, uuid, ssid, psk string, priority int, hidden, autoConnect bool) string {
	ac := "true"
	if !autoConnect {
		ac = "false"
	}
	hid := "false"
	if hidden {
		hid = "true"
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "[connection]\nid=%s\nuuid=%s\ntype=wifi\nautoconnect=%s\nautoconnect-priority=%d\n\n", id, uuid, ac, priority)
	fmt.Fprintf(&sb, "[wifi]\nmode=infrastructure\nssid=%s\nhidden=%s\n\n", ssid, hid)
	if psk != "" {
		fmt.Fprintf(&sb, "[wifi-security]\nkey-mgmt=wpa-psk\npsk=%s\n\n", psk)
	}
	sb.WriteString("[ipv4]\nmethod=auto\n\n[ipv6]\naddr-gen-mode=default\nmethod=auto\n")
	return sb.String()
}

// WifiSaveAndConnect persists a NetworkManager 0600 keyfile (zero PSK in argv / /proc/*/cmdline!)
// matching existing profiles by SSID, then reloads NM and activates the connection.
func WifiSaveAndConnect(ssid, psk string, priority int, hidden, autoConnect bool, demo bool) error {
	ssid = SanitizeSSID(ssid)
	if ssid == "" {
		return fmt.Errorf("empty or invalid SSID")
	}
	if strings.ContainsAny(psk, "\r\n") {
		return fmt.Errorf("invalid Wi-Fi password")
	}
	if demo {
		return nil
	}
	_ = exec.Command("rfkill", "unblock", "wifi").Run()
	_ = exec.Command("nmcli", "radio", "wifi", "on").Run()

	uuid, profName := findWifiProfileBySSID(ssid)
	isNew := uuid == ""
	if isNew {
		uuid = randomUUIDv4()
		profName = ssid
	}

	// Preserve existing keyfile filename if updating an existing profile so NM never creates duplicates.
	const nmDir = "/etc/NetworkManager/system-connections"
	_ = os.MkdirAll(nmDir, 0755)
	if !isNew && psk == "" {
		// Updating priority/hidden/autoconnect without re-entering PSK: use nmcli modify (zero secret in argv!).
		ac := "yes"
		if !autoConnect {
			ac = "no"
		}
		hid := "no"
		if hidden {
			hid = "yes"
		}
		if out, err := exec.Command("nmcli", "connection", "modify", "uuid", uuid,
			"connection.autoconnect", ac,
			"connection.autoconnect-priority", strconv.Itoa(priority),
			"802-11-wireless.hidden", hid).CombinedOutput(); err != nil {
			return fmt.Errorf("%s", strings.TrimSpace(string(out)))
		}
		if out, err := exec.Command("nmcli", "connection", "up", "uuid", uuid).CombinedOutput(); err != nil {
			return fmt.Errorf("%s", strings.TrimSpace(string(out)))
		}
		return nil
	}

	slug := strings.Trim(nonSlugRe.ReplaceAllString(profName, "-"), "-.")
	if slug == "" {
		slug = "portix-wifi"
	}
	kfPath := filepath.Join(nmDir, fmt.Sprintf("portix-%s-%s.nmconnection", slug, uuid[:8]))
	if !isNew {
		// Remove any prior matching file created by NM so uuid stays unique.
		if fOut, fErr := exec.Command("nmcli", "-g", "connection.filename", "connection", "show", "uuid", uuid).Output(); fErr == nil {
			if existing := strings.TrimSpace(string(fOut)); existing != "" && strings.HasPrefix(existing, nmDir) {
				kfPath = existing
			}
		}
	}
	tmpPath := kfPath + ".tmp"
	if err := os.WriteFile(tmpPath, []byte(renderNMKeyfile(profName, uuid, ssid, psk, priority, hidden, autoConnect)), 0600); err != nil {
		return fmt.Errorf("write wifi keyfile: %w", err)
	}
	if err := os.Rename(tmpPath, kfPath); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("install wifi keyfile: %w", err)
	}
	if out, err := exec.Command("nmcli", "connection", "reload").CombinedOutput(); err != nil {
		return fmt.Errorf("nmcli reload: %s", strings.TrimSpace(string(out)))
	}
	if out, err := exec.Command("nmcli", "connection", "up", "uuid", uuid).CombinedOutput(); err != nil {
		return fmt.Errorf("%s", strings.TrimSpace(string(out)))
	}
	return nil
}

func WifiSetPriority(name string, prio int, autoConnect bool, demo bool) error {
	name = strings.TrimSpace(name)
	if name == "" || strings.HasPrefix(name, "-") {
		return fmt.Errorf("invalid profile name")
	}
	if demo {
		return nil
	}
	if !isWifiProfile(name) {
		return fmt.Errorf("profile %q is not a Wi-Fi connection", name)
	}
	ac := "yes"
	if !autoConnect {
		ac = "no"
	}
	out, err := exec.Command("nmcli", "connection", "modify", "--", name, "connection.autoconnect-priority", strconv.Itoa(prio), "connection.autoconnect", ac).CombinedOutput()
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
	if !isWifiProfile(name) {
		return fmt.Errorf("refusing to delete non-Wi-Fi profile %q", name)
	}
	out, err := exec.Command("nmcli", "connection", "delete", "--", name).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s", strings.TrimSpace(string(out)))
	}
	return nil
}
