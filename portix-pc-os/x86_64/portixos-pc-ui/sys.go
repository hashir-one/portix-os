package main

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	setupDoneFile = "/etc/portix/.setup-done"
	lidPolicyFile = "/etc/portix/lid-policy"
	powerModeFile = "/etc/portix/power-mode"
)

// SysSnapshot captures live PC/laptop metrics for the Server HUD.
type SysSnapshot struct {
	Hostname   string
	CPUModel   string
	CPUCores   int
	CPUPct     float64
	TempC      int
	MemTotalMB uint64
	MemUsedMB  uint64
	ZramMB     uint64
	DiskTotalG float64
	DiskUsedG  float64
	PrimaryIP  string
	PrimaryNIC string
	Uptime     string
	ACOnline   bool
	BatteryPct int
	LidPolicy  string // server | ignore | suspend
	PowerMode  string // eco | balanced | turbo | auto
	Services   []ServiceState
	Disks      []DiskItem
	Logs       []string
}

type ServiceState struct {
	Name   string
	Active bool
}

type DiskItem struct {
	Path      string `json:"path"`
	Name      string `json:"name"`
	Model     string `json:"model"`
	SizeBytes int64  `json:"size_bytes"`
	Tran      string `json:"tran"`
	Mount     string `json:"mount"`
	Smart     string `json:"smart"`
	TempC     int    `json:"temp_c"`
	IsBoot    bool   `json:"is_boot"`
}

var coreServices = []string{
	"portix", "portix-panel-tunnel", "portix-apps-tunnel",
	"nginx", "php-fpm83", "mariadb", "docker", "sshd", "fail2ban", "portixos-powerd",
}

// DemoSnapshot powers headless PNG preview tests on Windows/WSL.
func DemoSnapshot() SysSnapshot {
	return SysSnapshot{
		Hostname:   "toshiba-a505",
		CPUModel:   "Intel Core 2 Duo T6600",
		CPUCores:   2,
		CPUPct:     14.2,
		TempC:      46,
		MemTotalMB: 3960,
		MemUsedMB:  684,
		ZramMB:     1980,
		DiskTotalG: 29.3,
		DiskUsedG:  2.1,
		PrimaryIP:  "192.168.1.48",
		PrimaryNIC: "eth0",
		Uptime:     "2h 14m",
		ACOnline:   true,
		BatteryPct: 98,
		LidPolicy:  "server",
		PowerMode:  "balanced",
		Services: []ServiceState{
			{"portix", true}, {"portix-panel-tunnel", true}, {"portix-apps-tunnel", true},
			{"nginx", true}, {"php-fpm83", true}, {"mariadb", true},
			{"docker", true}, {"sshd", true}, {"fail2ban", true}, {"portixos-powerd", true},
		},
		Disks: []DiskItem{
			{Path: "/dev/sdb", Model: "SanDisk Ultra USB 3.0", SizeBytes: 32 << 30, Tran: "usb", Mount: "/", Smart: "ACTIVE", TempC: 34, IsBoot: true},
			{Path: "/dev/sda", Model: "Toshiba MK5055GSX", SizeBytes: 500 << 30, Tran: "sata", Mount: "", Smart: "PASSED", TempC: 37, IsBoot: false},
		},
		Logs: []string{
			"[INF] portixos-pc-early: applied portix-seed.env (hostname=toshiba-a505)",
			"[INF] portixos-pc-early: expanded /dev/sdb2 ext4 -> 29.3 GB OK",
			"[INF] acpid: lid-close protection active (policy=server, backlight=0%)",
			"[INF] cloudflared: tunnel panel registered 4/4 connections (protocol=quic)",
			"[INF] portixos-firewall-pc: multi-NIC PORTIX_INPUT active on eth0, wlan0",
		},
	}
}

var lastCPUIdle, lastCPUTot uint64

// CollectSnapshot reads real Linux /proc, /sys, OpenRC, and smartctl stats.
func CollectSnapshot() SysSnapshot {
	s := SysSnapshot{
		LidPolicy: readTrim(lidPolicyFile, "server"),
		PowerMode: readTrim(powerModeFile, "balanced"),
		Uptime:    readUptime(),
	}
	s.Hostname, _ = os.Hostname()
	if s.Hostname == "" {
		s.Hostname = "portix-pc"
	}
	s.CPUModel, s.CPUCores = readCPUInfo()
	s.CPUPct = readCPUPct()
	s.TempC = readMaxTemp()
	s.MemTotalMB, s.MemUsedMB, s.ZramMB = readMemMB()
	s.DiskTotalG, s.DiskUsedG = readRootDiskGB()
	s.PrimaryNIC, s.PrimaryIP = readPrimaryIP()
	s.ACOnline, s.BatteryPct = readPowerSupply()
	for _, svc := range coreServices {
		_, err := exec.Command("rc-service", svc, "status").CombinedOutput()
		s.Services = append(s.Services, ServiceState{Name: svc, Active: err == nil})
	}
	s.Disks = ListBlockDisks()
	s.Logs = ReadLogTail(12)
	return s
}

func readTrim(path, fallback string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return fallback
	}
	v := strings.TrimSpace(string(b))
	if v == "" {
		return fallback
	}
	return v
}

func readCPUInfo() (string, int) {
	b, err := os.ReadFile("/proc/cpuinfo")
	if err != nil {
		return "x86_64 CPU", 1
	}
	model := "x86_64 CPU"
	cores := 0
	for _, line := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(line, "model name") && model == "x86_64 CPU" {
			parts := strings.SplitN(line, ":", 2)
			if len(parts) == 2 {
				model = strings.TrimSpace(parts[1])
			}
		} else if strings.HasPrefix(line, "processor") {
			cores++
		}
	}
	if cores == 0 {
		cores = 1
	}
	return model, cores
}

func readCPUPct() float64 {
	b, err := os.ReadFile("/proc/stat")
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(b), "\n") {
		if !strings.HasPrefix(line, "cpu ") {
			continue
		}
		f := strings.Fields(line)
		var tot, idle uint64
		for i := 1; i < len(f); i++ {
			v, _ := strconv.ParseUint(f[i], 10, 64)
			tot += v
			if i == 4 || i == 5 {
				idle += v
			}
		}
		dt := tot - lastCPUTot
		di := idle - lastCPUIdle
		lastCPUTot, lastCPUIdle = tot, idle
		if dt == 0 {
			return 0
		}
		return float64(dt-di) * 100.0 / float64(dt)
	}
	return 0
}

func readMaxTemp() int {
	maxT := 0
	globs := []string{"/sys/class/thermal/thermal_zone*/temp", "/sys/class/hwmon/hwmon*/temp*_input"}
	for _, g := range globs {
		paths, _ := filepath.Glob(g)
		for _, p := range paths {
			v, err := strconv.Atoi(readTrim(p, "0"))
			if err != nil {
				continue
			}
			c := v / 1000
			if c > maxT && c < 130 {
				maxT = c
			}
		}
	}
	return maxT
}

func readMemMB() (total, used, zram uint64) {
	b, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0, 0, 0
	}
	var avail uint64
	for _, line := range strings.Split(string(b), "\n") {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		kb, _ := strconv.ParseUint(f[1], 10, 64)
		switch f[0] {
		case "MemTotal:":
			total = kb / 1024
		case "MemAvailable:":
			avail = kb / 1024
		case "SwapTotal:":
			zram = kb / 1024
		}
	}
	if total >= avail {
		used = total - avail
	}
	return total, used, zram
}

// readRootDiskGB is implemented per OS in sys_statfs_*.go

func readPrimaryIP() (string, string) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return "—", "Offline"
	}
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		if strings.HasPrefix(iface.Name, "docker") || strings.HasPrefix(iface.Name, "br-") || strings.HasPrefix(iface.Name, "veth") {
			continue
		}
		addrs, _ := iface.Addrs()
		for _, a := range addrs {
			if ipnet, ok := a.(*net.IPNet); ok && ipnet.IP.To4() != nil {
				return iface.Name, ipnet.IP.String()
			}
		}
	}
	return "—", "Offline"
}

func readUptime() string {
	b, err := os.ReadFile("/proc/uptime")
	if err != nil {
		return "—"
	}
	f := strings.Fields(string(b))
	if len(f) == 0 {
		return "—"
	}
	secF, _ := strconv.ParseFloat(f[0], 64)
	d := time.Duration(secF) * time.Second
	h := int(d.Hours())
	m := int(d.Minutes()) % 60
	if h >= 24 {
		return fmt.Sprintf("%dd %dh", h/24, h%24)
	}
	return fmt.Sprintf("%dh %02dm", h, m)
}

func readPowerSupply() (ac bool, battPct int) {
	battPct = -1
	dirs, _ := filepath.Glob("/sys/class/power_supply/*")
	for _, d := range dirs {
		name := filepath.Base(d)
		if strings.HasPrefix(name, "AC") || strings.HasPrefix(name, "ADP") {
			if readTrim(filepath.Join(d, "online"), "0") == "1" {
				ac = true
			}
		} else if strings.HasPrefix(name, "BAT") {
			if v, err := strconv.Atoi(readTrim(filepath.Join(d, "capacity"), "-1")); err == nil {
				battPct = v
			}
		}
	}
	return ac, battPct
}

// ParseLsblkJSON parses `lsblk -J -b -d -o NAME,PATH,MODEL,SIZE,TRAN` output safely.
func ParseLsblkJSON(raw []byte, bootSource string) []DiskItem {
	var parsed struct {
		BlockDevices []struct {
			Name  string `json:"name"`
			Path  string `json:"path"`
			Model string `json:"model"`
			Size  int64  `json:"size"`
			Tran  string `json:"tran"`
		} `json:"blockdevices"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil
	}
	var out []DiskItem
	for _, d := range parsed.BlockDevices {
		if strings.HasPrefix(d.Name, "loop") || strings.HasPrefix(d.Name, "zram") || strings.HasPrefix(d.Name, "sr") {
			continue
		}
		p := d.Path
		if p == "" {
			p = "/dev/" + d.Name
		}
		isBoot := bootSource != "" && strings.HasPrefix(bootSource, p)
		out = append(out, DiskItem{
			Path:      p,
			Name:      d.Name,
			Model:     strings.TrimSpace(d.Model),
			SizeBytes: d.Size,
			Tran:      d.Tran,
			Smart:     "N/A",
			IsBoot:    isBoot,
		})
	}
	return out
}

// ListBlockDisks enumerates physical drives and marks active boot media as locked.
func ListBlockDisks() []DiskItem {
	out, err := exec.Command("lsblk", "-J", "-b", "-d", "-o", "NAME,PATH,MODEL,SIZE,TRAN").Output()
	if err != nil {
		return nil
	}
	bootSrc, _ := exec.Command("findmnt", "-n", "-o", "SOURCE", "/media/live").Output()
	if len(strings.TrimSpace(string(bootSrc))) == 0 {
		bootSrc, _ = exec.Command("findmnt", "-n", "-o", "SOURCE", "/run/live").Output()
	}
	if len(strings.TrimSpace(string(bootSrc))) == 0 {
		bootSrc, _ = exec.Command("findmnt", "-n", "-o", "SOURCE", "/").Output()
	}
	disks := ParseLsblkJSON(out, strings.TrimSpace(string(bootSrc)))
	for i := range disks {
		if disks[i].IsBoot {
			disks[i].Smart = "BOOT"
		}
		if sm, serr := exec.Command("smartctl", "-H", "-j", disks[i].Path).Output(); serr == nil {
			var j struct {
				SmartStatus struct {
					Passed bool `json:"passed"`
				} `json:"smart_status"`
				Temperature struct {
					Current int `json:"current"`
				} `json:"temperature"`
			}
			if json.Unmarshal(sm, &j) == nil {
				if j.SmartStatus.Passed {
					disks[i].Smart = "PASSED"
				} else {
					disks[i].Smart = "FAIL"
				}
				disks[i].TempC = j.Temperature.Current
			}
		}
	}
	return disks
}

// ReadLogTail reads recent lines from PortixOS logs.
func ReadLogTail(maxLines int) []string {
	candidates := []string{"/var/log/portix/portix.log", "/var/log/messages", "/var/log/portix/ui.log"}
	var lines []string
	for _, p := range candidates {
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		for _, ln := range strings.Split(strings.TrimSpace(string(b)), "\n") {
			if strings.TrimSpace(ln) != "" {
				lines = append(lines, ln)
			}
		}
		if len(lines) > 0 {
			break
		}
	}
	if len(lines) > maxLines {
		lines = lines[len(lines)-maxLines:]
	}
	if len(lines) == 0 {
		return []string{"[INF] Waiting for service logs..."}
	}
	return lines
}

// SetLidPolicy writes /etc/portix/lid-policy ("server" | "ignore" | "suspend").
func SetLidPolicy(policy string) {
	_ = os.MkdirAll("/etc/portix", 0755)
	_ = os.WriteFile(lidPolicyFile, []byte(policy+"\n"), 0644)
}

// FirmwareMode reports whether this PC booted via UEFI or Legacy BIOS.
func FirmwareMode() string {
	if _, err := os.Stat("/sys/firmware/efi"); err == nil {
		return "UEFI"
	}
	return "Legacy BIOS"
}

// NICInfo describes a physical/virtual network adapter for the installer wizard.
type NICInfo struct {
	Name string
	IP   string
	Up   bool
}

// ListNICs enumerates real non-loopback, non-container network adapters.
func ListNICs() []NICInfo {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var out []NICInfo
	for _, iface := range ifaces {
		if iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		if strings.HasPrefix(iface.Name, "docker") || strings.HasPrefix(iface.Name, "br-") || strings.HasPrefix(iface.Name, "veth") {
			continue
		}
		info := NICInfo{Name: iface.Name, Up: iface.Flags&net.FlagUp != 0}
		addrs, _ := iface.Addrs()
		for _, a := range addrs {
			if ipnet, ok := a.(*net.IPNet); ok && ipnet.IP.To4() != nil {
				info.IP = ipnet.IP.String()
				break
			}
		}
		out = append(out, info)
	}
	return out
}

// WifiNet describes a discovered Wi-Fi access point for the Network step.
type WifiNet struct {
	SSID      string
	SignalDBm int
	Secured   bool
}

// FindWifiIface detects the first wireless interface (wlan*, wlp*).
func FindWifiIface() string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return ""
	}
	for _, i := range ifaces {
		if strings.HasPrefix(i.Name, "wl") {
			return i.Name
		}
	}
	return ""
}

// ScanWifiNetworks scans nearby SSIDs via `iw dev <iface> scan` (non-fatal if no Wi-Fi card).
func ScanWifiNetworks() []WifiNet {
	iface := FindWifiIface()
	if iface == "" {
		return nil
	}
	out, err := exec.Command("iw", "dev", iface, "scan").Output()
	if err != nil {
		return nil
	}
	seen := map[string]WifiNet{}
	var cur WifiNet
	flush := func() {
		if cur.SSID == "" {
			return
		}
		if prev, ok := seen[cur.SSID]; !ok || cur.SignalDBm > prev.SignalDBm {
			seen[cur.SSID] = cur
		}
		cur = WifiNet{}
	}
	for _, raw := range strings.Split(string(out), "\n") {
		ln := strings.TrimSpace(raw)
		if strings.HasPrefix(ln, "BSS ") {
			flush()
		} else if strings.HasPrefix(ln, "SSID: ") {
			cur.SSID = strings.TrimSpace(strings.TrimPrefix(ln, "SSID: "))
		} else if strings.HasPrefix(ln, "signal: ") {
			f := strings.Fields(strings.TrimPrefix(ln, "signal: "))
			if len(f) > 0 {
				if v, err := strconv.ParseFloat(f[0], 64); err == nil {
					cur.SignalDBm = int(v)
				}
			}
		} else if strings.Contains(ln, "RSN:") || strings.Contains(ln, "WPA:") {
			cur.Secured = true
		}
	}
	flush()
	var list []WifiNet
	for _, v := range seen {
		list = append(list, v)
	}
	return list
}

// ConnectWifi writes wpa_supplicant.conf safely via wpa_passphrase and triggers dhcpcd.
func ConnectWifi(ssid, psk string) error {
	iface := FindWifiIface()
	if iface == "" {
		return fmt.Errorf("no wireless adapter found")
	}
	_ = os.MkdirAll("/etc/wpa_supplicant", 0700)
	var conf []byte
	if psk == "" {
		conf = []byte(fmt.Sprintf("network={\n  ssid=%q\n  key_mgmt=NONE\n}\n", ssid))
	} else {
		out, err := exec.Command("wpa_passphrase", ssid, psk).Output()
		if err != nil {
			return fmt.Errorf("wpa_passphrase failed: %w", err)
		}
		conf = out
	}
	if err := os.WriteFile("/etc/wpa_supplicant/wpa_supplicant.conf", conf, 0600); err != nil {
		return err
	}
	_ = exec.Command("killall", "wpa_supplicant").Run()
	_ = exec.Command("wpa_supplicant", "-B", "-i", iface, "-c", "/etc/wpa_supplicant/wpa_supplicant.conf").Run()
	_ = exec.Command("dhcpcd", "-n", iface).Run()
	return nil
}

// PasswordStrength scores a password from 0..4 ("Empty" | "Weak" | "Fair" | "Good" | "Strong").
func PasswordStrength(pw string) (score int, label string) {
	if pw == "" {
		return 0, "Default ('portixos')"
	}
	if len(pw) >= 6 {
		score++
	}
	if len(pw) >= 10 {
		score++
	}
	hasUp, hasNum, hasSym := false, false, false
	for _, r := range pw {
		switch {
		case r >= 'A' && r <= 'Z':
			hasUp = true
		case r >= '0' && r <= '9':
			hasNum = true
		case r < 'a' || r > 'z':
			hasSym = true
		}
	}
	if hasUp && hasNum {
		score++
	}
	if hasSym && len(pw) >= 8 {
		score++
	}
	switch score {
	case 0, 1:
		return 1, "Weak"
	case 2:
		return 2, "Fair"
	case 3:
		return 3, "Good"
	default:
		return 4, "Strong"
	}
}

// ReadLogTailSource returns the tail of a specific PortixOS log source.
func ReadLogTailSource(source string, maxLines int) []string {
	var path string
	switch source {
	case "nginx":
		path = "/var/log/nginx/error.log"
	case "panel-tunnel":
		path = "/var/log/portix/tunnel-panel.log"
	case "apps-tunnel":
		path = "/var/log/portix/tunnel-apps.log"
	case "system":
		path = "/var/log/messages"
	default:
		path = "/var/log/portix/portix.log"
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return []string{"[INF] Waiting for " + source + " logs..."}
	}
	var lines []string
	for _, ln := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if t := strings.TrimSpace(ln); t != "" {
			lines = append(lines, t)
		}
	}
	if len(lines) > maxLines {
		lines = lines[len(lines)-maxLines:]
	}
	if len(lines) == 0 {
		return []string{"[INF] " + source + " log is empty."}
	}
	return lines
}

// ServiceAction runs start/stop/restart on an allowlisted OpenRC service.
func ServiceAction(name, action string) error {
	allowed := false
	for _, s := range coreServices {
		if s == name {
			allowed = true
			break
		}
	}
	if !allowed {
		return fmt.Errorf("disallowed service: %s", name)
	}
	switch action {
	case "start", "stop", "restart":
		return exec.Command("rc-service", name, action).Run()
	default:
		return fmt.Errorf("disallowed action: %s", action)
	}
}

// SetPowerMode writes /etc/portix/power-mode ("eco" | "balanced" | "turbo" | "auto").
func SetPowerMode(mode string) {
	_ = os.MkdirAll("/etc/portix", 0755)
	_ = os.WriteFile(powerModeFile, []byte(mode+"\n"), 0644)
}
