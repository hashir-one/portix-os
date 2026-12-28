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

// WifiStatus describes live wireless adapter, rfkill & diagnostic state.
type WifiStatus struct {
	Iface         string   `json:"iface"`
	Chip          string   `json:"chip"`
	Driver        string   `json:"driver"`
	SoftBlocked   bool     `json:"soft_blocked"`
	HardBlocked   bool     `json:"hard_blocked"`
	ConnectedSSID string   `json:"connected_ssid"`
	SignalDBm     int      `json:"signal_dbm"`
	IP            string   `json:"ip"`
	PowerSave     string   `json:"power_save"`
	Diag          string   `json:"diag"`
	SavedSSIDs    []string `json:"saved_ssids"`
}

// NetStatus describes live routing, DNS, mDNS, and NIC link info.
type NetStatus struct {
	Gateway string       `json:"gateway"`
	DNS     string       `json:"dns"`
	MDNS    bool         `json:"mdns"`
	NICs    []NICDetail  `json:"nics"`
}

type NICDetail struct {
	Name  string `json:"name"`
	Up    bool   `json:"up"`
	Wifi  bool   `json:"wifi"`
	IP    string `json:"ip"`
	CIDR  string `json:"cidr"`
	Speed string `json:"speed"`
	WoL   string `json:"wol"`
	Mode  string `json:"mode"`
}

type NetTestResult struct {
	Gateway bool `json:"gateway"`
	DNS     bool `json:"dns"`
	HTTPS   bool `json:"https"`
}

// HostSettings stores editable post-setup OS settings.
type HostSettings struct {
	Hostname     string `json:"hostname"`
	Timezone     string `json:"timezone"`
	Keymap       string `json:"keymap"`
	ClockFmt     string `json:"clock_fmt"`
	LidPolicy    string `json:"lid_policy"`
	PowerMode    string `json:"power_mode"`
	Brightness   int    `json:"brightness"`
	IdleBlankSec int    `json:"idle_blank_sec"`
	BatteryCap   int    `json:"battery_cap"`
	Profile      string `json:"profile"`
	Firewall     bool   `json:"firewall"`
	SSHPwAuth    bool   `json:"ssh_pw_auth"`
	SSHEnabled   bool   `json:"ssh_enabled"`
	MDNS         bool   `json:"mdns"`
	NTPSynced    bool   `json:"ntp_synced"`
}

// ExtPart describes an attachable/removable USB storage partition.
type ExtPart struct {
	Path   string
	Label  string
	FSType string
	SizeG  float64
	Mount  string
}

// SysSnapshot captures live PC/laptop metrics for the Server HUD.
type SysSnapshot struct {
	Hostname      string
	CPUModel      string
	CPUCores      int
	CPUPct        float64
	CPUMHz        int
	TempC         int
	MemTotalMB    uint64
	MemUsedMB     uint64
	ZramMB        uint64
	DiskTotalG    float64
	DiskUsedG     float64
	DiskReadMBs   float64
	DiskWriteMBs  float64
	NetRxKBs      float64
	NetTxKBs      float64
	PrimaryIP     string
	PrimaryNIC    string
	Uptime        string
	ACOnline      bool
	BatteryPct    int
	BatteryHealth int
	BatteryMV     int
	BatteryStatus string
	LidPolicy     string // server | ignore | suspend
	PowerMode     string // eco | balanced | turbo | auto
	Wifi          WifiStatus
	Net           NetStatus
	Settings      HostSettings
	ExtParts      []ExtPart
	Services      []ServiceState
	Disks         []DiskItem
	Logs          []string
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
	"nginx", "php-fpm83", "mariadb", "docker", "sshd", "fail2ban", "portixos-powerd", "portixos-wifi", "avahi-daemon",
}

// DemoSnapshot powers headless PNG preview tests on Windows/WSL.
func DemoSnapshot() SysSnapshot {
	return SysSnapshot{
		Hostname:      "toshiba-a505",
		CPUModel:      "Intel Core 2 Duo T6600",
		CPUCores:      2,
		CPUPct:        18.4,
		CPUMHz:        1830,
		TempC:         46,
		MemTotalMB:    3960,
		MemUsedMB:     712,
		ZramMB:        1980,
		DiskTotalG:    57.3,
		DiskUsedG:     2.4,
		DiskReadMBs:   12.6,
		DiskWriteMBs:  3.2,
		NetRxKBs:      148.5,
		NetTxKBs:      64.2,
		PrimaryIP:     "192.168.1.48",
		PrimaryNIC:    "wlan0",
		Uptime:        "2h 14m",
		ACOnline:      true,
		BatteryPct:    98,
		BatteryHealth: 86,
		BatteryMV:     12380,
		BatteryStatus: "Charging",
		LidPolicy:     "server",
		PowerMode:     "balanced",
		Wifi: WifiStatus{
			Iface:         "wlan0",
			Chip:          "Realtek RTL8191SEvB Wireless LAN",
			Driver:        "rtl8192se",
			ConnectedSSID: "HomeFiber-2.4G",
			SignalDBm:     -54,
			IP:            "192.168.1.48",
			PowerSave:     "off",
			SavedSSIDs:    []string{"HomeFiber-2.4G"},
		},
		Net: NetStatus{
			Gateway: "192.168.1.1",
			DNS:     "1.1.1.1, 8.8.8.8",
			MDNS:    true,
			NICs: []NICDetail{
				{Name: "eth0", Up: false, Wifi: false, Speed: "100Mb/s", WoL: "off", Mode: "dhcp"},
				{Name: "wlan0", Up: true, Wifi: true, IP: "192.168.1.48", CIDR: "192.168.1.48/24", Mode: "dhcp"},
			},
		},
		Settings: HostSettings{
			Hostname:     "toshiba-a505",
			Timezone:     "Asia/Kolkata",
			Keymap:       "us",
			ClockFmt:     "24h",
			LidPolicy:    "server",
			PowerMode:    "balanced",
			Brightness:   75,
			IdleBlankSec: 300,
			BatteryCap:   80,
			Profile:      "full",
			Firewall:     true,
			SSHPwAuth:    true,
			SSHEnabled:   true,
			MDNS:         true,
			NTPSynced:    true,
		},
		ExtParts: []ExtPart{
			{Path: "/dev/sdc1", Label: "BACKUP_NTFS", FSType: "ntfs", SizeG: 128.0, Mount: "/mnt/usb/sdc1"},
		},
		Services: []ServiceState{
			{"portix", true}, {"portix-panel-tunnel", true}, {"portix-apps-tunnel", true},
			{"nginx", true}, {"php-fpm83", true}, {"mariadb", true},
			{"docker", true}, {"sshd", true}, {"fail2ban", true}, {"portixos-powerd", true},
			{"portixos-wifi", true}, {"avahi-daemon", true},
		},
		Disks: []DiskItem{
			{Path: "/dev/sdb", Model: "SanDisk Ultra USB 3.0", SizeBytes: 60 << 30, Tran: "usb", Mount: "/", Smart: "ACTIVE", TempC: 34, IsBoot: true},
			{Path: "/dev/sda", Model: "Toshiba MK5055GSX", SizeBytes: 500 << 30, Tran: "sata", Mount: "", Smart: "PASSED", TempC: 37, IsBoot: false},
		},
		Logs: []string{
			"[INF] portixos-wifi: wlan0 up (rtl8192se, fw=rtl8192sefw.bin.zst, power_save=off)",
			"[INF] portixos-pc-early: applied portix-seed.env (hostname=toshiba-a505)",
			"[INF] portixos-pc-early: expanded /dev/sdb2 ext4 -> 57.3 GB OK",
			"[INF] acpid: lid-close protection active (policy=server, backlight=0%)",
			"[INF] cloudflared: tunnel panel registered 4/4 connections (protocol=quic)",
			"[INF] portixos-firewall-pc: multi-NIC PORTIX_INPUT active on eth0, wlan0",
		},
	}
}

var (
	lastCPUIdle, lastCPUTot  uint64
	lastDiskReadS, lastDiskWriteS uint64
	lastDiskSampleAt         time.Time
	lastNetRxB, lastNetTxB   uint64
	lastNetSampleAt          time.Time
)

// CollectFastMetrics reads pure /proc + /sys telemetry with ZERO subprocess forks (<0.5ms!).
func CollectFastMetrics(prev SysSnapshot) SysSnapshot {
	s := prev
	s.LidPolicy = readTrim(lidPolicyFile, "server")
	s.PowerMode = readTrim(powerModeFile, "balanced")
	s.Uptime = readUptime()
	if hn, err := os.Hostname(); err == nil && hn != "" {
		s.Hostname = hn
	}
	if s.CPUModel == "" {
		s.CPUModel, s.CPUCores = readCPUInfo()
	}
	s.CPUPct = readCPUPct()
	s.CPUMHz = readCPUFreqMHz()
	s.TempC = readMaxTemp()
	s.MemTotalMB, s.MemUsedMB, s.ZramMB = readMemMB()
	s.DiskTotalG, s.DiskUsedG = readRootDiskGB()
	s.DiskReadMBs, s.DiskWriteMBs = readDiskIO()
	s.NetRxKBs, s.NetTxKBs = readNetThroughput()
	s.PrimaryNIC, s.PrimaryIP = readPrimaryIP()
	s.ACOnline, s.BatteryPct = readPowerSupply()
	s.BatteryHealth, s.BatteryMV, s.BatteryStatus = readBatteryHealth()
	return s
}

func readCPUFreqMHz() int {
	b, err := os.ReadFile("/sys/devices/system/cpu/cpu0/cpufreq/scaling_cur_freq")
	if err != nil {
		return 0
	}
	khz, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || khz <= 0 {
		return 0
	}
	return khz / 1000
}

func readDiskIO() (readMBs, writeMBs float64) {
	b, err := os.ReadFile("/proc/diskstats")
	if err != nil {
		return 0, 0
	}
	var rs, ws uint64
	for _, ln := range strings.Split(string(b), "\n") {
		f := strings.Fields(ln)
		if len(f) < 10 {
			continue
		}
		name := f[2]
		if strings.HasPrefix(name, "loop") || strings.HasPrefix(name, "zram") || strings.HasPrefix(name, "sr") {
			continue
		}
		// Count whole disks only (sda, sdb, nvme0n1) to avoid double counting partitions
		if len(name) == 3 && (strings.HasPrefix(name, "sd") || strings.HasPrefix(name, "vd")) ||
			(strings.HasPrefix(name, "nvme") && !strings.Contains(name, "p")) {
			r, _ := strconv.ParseUint(f[5], 10, 64)
			w, _ := strconv.ParseUint(f[9], 10, 64)
			rs += r
			ws += w
		}
	}
	now := time.Now()
	dt := now.Sub(lastDiskSampleAt).Seconds()
	if !lastDiskSampleAt.IsZero() && dt > 0.1 {
		if rs >= lastDiskReadS {
			readMBs = float64(rs-lastDiskReadS) * 512.0 / (1024 * 1024) / dt
		}
		if ws >= lastDiskWriteS {
			writeMBs = float64(ws-lastDiskWriteS) * 512.0 / (1024 * 1024) / dt
		}
	}
	lastDiskReadS, lastDiskWriteS, lastDiskSampleAt = rs, ws, now
	return readMBs, writeMBs
}

func readNetThroughput() (rxKBs, txKBs float64) {
	b, err := os.ReadFile("/proc/net/dev")
	if err != nil {
		return 0, 0
	}
	var rx, tx uint64
	for _, ln := range strings.Split(string(b), "\n") {
		if !strings.Contains(ln, ":") {
			continue
		}
		parts := strings.SplitN(ln, ":", 2)
		name := strings.TrimSpace(parts[0])
		if name == "lo" || strings.HasPrefix(name, "docker") || strings.HasPrefix(name, "br-") || strings.HasPrefix(name, "veth") {
			continue
		}
		f := strings.Fields(parts[1])
		if len(f) < 9 {
			continue
		}
		rb, _ := strconv.ParseUint(f[0], 10, 64)
		tb, _ := strconv.ParseUint(f[8], 10, 64)
		rx += rb
		tx += tb
	}
	now := time.Now()
	dt := now.Sub(lastNetSampleAt).Seconds()
	if !lastNetSampleAt.IsZero() && dt > 0.1 {
		if rx >= lastNetRxB {
			rxKBs = float64(rx-lastNetRxB) / 1024.0 / dt
		}
		if tx >= lastNetTxB {
			txKBs = float64(tx-lastNetTxB) / 1024.0 / dt
		}
	}
	lastNetRxB, lastNetTxB, lastNetSampleAt = rx, tx, now
	return rxKBs, txKBs
}

func readBatteryHealth() (healthPct int, mv int, status string) {
	healthPct = -1
	dirs, _ := filepath.Glob("/sys/class/power_supply/BAT*")
	if len(dirs) == 0 {
		return -1, 0, ""
	}
	d := dirs[0]
	status = readTrim(filepath.Join(d, "status"), "")
	if uv, err := strconv.Atoi(readTrim(filepath.Join(d, "voltage_now"), "0")); err == nil && uv > 0 {
		mv = uv / 1000
	}
	ef, _ := strconv.ParseInt(readTrim(filepath.Join(d, "energy_full"), "0"), 10, 64)
	ed, _ := strconv.ParseInt(readTrim(filepath.Join(d, "energy_full_design"), "0"), 10, 64)
	if ed <= 0 {
		ef, _ = strconv.ParseInt(readTrim(filepath.Join(d, "charge_full"), "0"), 10, 64)
		ed, _ = strconv.ParseInt(readTrim(filepath.Join(d, "charge_full_design"), "0"), 10, 64)
	}
	if ed > 0 && ef > 0 {
		healthPct = int(ef * 100 / ed)
		if healthPct > 100 {
			healthPct = 100
		}
	}
	return healthPct, mv, status
}

// CollectServiceStates gathers all OpenRC service states in a SINGLE fork (`rc-status --servicelist`).
func CollectServiceStates() []ServiceState {
	activeMap := map[string]bool{}
	out, err := exec.Command("rc-status", "--servicelist").Output()
	if err == nil {
		for _, ln := range strings.Split(string(out), "\n") {
			f := strings.Fields(ln)
			if len(f) >= 2 && strings.Contains(ln, "started") {
				activeMap[f[0]] = true
			}
		}
	} else {
		for _, svc := range coreServices {
			_, serr := exec.Command("rc-service", svc, "status").CombinedOutput()
			activeMap[svc] = serr == nil
		}
	}
	res := make([]ServiceState, 0, len(coreServices))
	for _, svc := range coreServices {
		res = append(res, ServiceState{Name: svc, Active: activeMap[svc]})
	}
	return res
}

// CollectSnapshot reads initial full telemetry (used once at startup / wizard / tests).
func CollectSnapshot() SysSnapshot {
	s := CollectFastMetrics(SysSnapshot{})
	s.Services = CollectServiceStates()
	s.Disks = ListBlockDisks()
	s.Wifi = CollectWifiStatus()
	s.Net = CollectNetStatus()
	s.Settings = CollectHostSettings()
	s.Logs = ReadLogTail(12)
	return s
}

func runCtl(args ...string) ([]byte, error) {
	return exec.Command("/usr/local/bin/portixos-ctl", args...).CombinedOutput()
}

// ParseWifiStatusJSON parses `portixos-ctl wifi status` output safely.
func ParseWifiStatusJSON(raw []byte) WifiStatus {
	var ws WifiStatus
	_ = json.Unmarshal(raw, &ws)
	return ws
}

// ParseIwScanJSON parses `portixos-ctl wifi scan` JSON output sorted strongest-first.
func ParseIwScanJSON(raw []byte) []WifiNet {
	var parsed []struct {
		SSID      string `json:"ssid"`
		SignalDBm int    `json:"signal_dbm"`
		Secured   bool   `json:"secured"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil
	}
	out := make([]WifiNet, 0, len(parsed))
	for _, p := range parsed {
		if strings.TrimSpace(p.SSID) == "" {
			continue
		}
		out = append(out, WifiNet{SSID: p.SSID, SignalDBm: p.SignalDBm, Secured: p.Secured})
	}
	// Sort strongest signal first
	for i := 0; i < len(out); i++ {
		for j := i + 1; j < len(out); j++ {
			if out[j].SignalDBm > out[i].SignalDBm {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return out
}

func CollectWifiStatus() WifiStatus {
	out, err := exec.Command("/usr/local/bin/portixos-ctl", "wifi", "status").Output()
	if err == nil && len(out) > 0 {
		return ParseWifiStatusJSON(out)
	}
	return WifiStatus{Iface: FindWifiIface()}
}

func CollectNetStatus() NetStatus {
	out, err := exec.Command("/usr/local/bin/portixos-ctl", "net", "status").Output()
	var ns NetStatus
	if err == nil && json.Unmarshal(out, &ns) == nil {
		return ns
	}
	for _, n := range ListNICs() {
		ns.NICs = append(ns.NICs, NICDetail{Name: n.Name, Up: n.Up, IP: n.IP, Wifi: strings.HasPrefix(n.Name, "wl")})
	}
	return ns
}

func CollectHostSettings() HostSettings {
	out, err := exec.Command("/usr/local/bin/portixos-ctl", "sys", "get").Output()
	var hs HostSettings
	if err == nil && json.Unmarshal(out, &hs) == nil {
		return hs
	}
	hn, _ := os.Hostname()
	return HostSettings{
		Hostname:     hn,
		Timezone:     readTrim("/etc/portix/timezone", "UTC"),
		Keymap:       readTrim("/etc/portix/keymap", "us"),
		ClockFmt:     readTrim("/etc/portix/clock-fmt", "24h"),
		LidPolicy:    readTrim(lidPolicyFile, "server"),
		PowerMode:    readTrim(powerModeFile, "balanced"),
		Brightness:   75,
		IdleBlankSec: 300,
		BatteryCap:   80,
		Profile:      readTrim("/etc/portix/profile", "full"),
		Firewall:     true,
		SSHPwAuth:    true,
		SSHEnabled:   true,
		MDNS:         true,
	}
}

func ListExtPartitions() []ExtPart {
	out, err := exec.Command("lsblk", "-J", "-b", "-o", "NAME,PATH,LABEL,FSTYPE,SIZE,MOUNTPOINT,TRAN").Output()
	if err != nil {
		return nil
	}
	var parsed struct {
		BlockDevices []struct {
			Name       string `json:"name"`
			Path       string `json:"path"`
			Label      string `json:"label"`
			FSType     string `json:"fstype"`
			Size       int64  `json:"size"`
			MountPoint string `json:"mountpoint"`
			Tran       string `json:"tran"`
			Children   []struct {
				Path       string `json:"path"`
				Label      string `json:"label"`
				FSType     string `json:"fstype"`
				Size       int64  `json:"size"`
				MountPoint string `json:"mountpoint"`
			} `json:"children"`
		} `json:"blockdevices"`
	}
	if json.Unmarshal(out, &parsed) != nil {
		return nil
	}
	var parts []ExtPart
	for _, d := range parsed.BlockDevices {
		if d.Tran != "usb" {
			continue
		}
		for _, ch := range d.Children {
			if ch.MountPoint == "/" || ch.MountPoint == "/boot" || ch.Label == "BOOT" || ch.Label == "PORTIX_DATA" {
				continue
			}
			if ch.FSType == "" {
				continue
			}
			parts = append(parts, ExtPart{
				Path:   ch.Path,
				Label:  ch.Label,
				FSType: ch.FSType,
				SizeG:  float64(ch.Size) / float64(1<<30),
				Mount:  ch.MountPoint,
			})
		}
	}
	return parts
}

func CtlWifiUnblock() error {
	_, err := runCtl("wifi", "unblock")
	return err
}

func CtlWifiDisconnect() error {
	_, err := runCtl("wifi", "disconnect")
	return err
}

func CtlWifiForget() error {
	_, err := runCtl("wifi", "forget")
	return err
}

func CtlWifiPowerSave(on bool) error {
	v := "off"
	if on {
		v = "on"
	}
	_, err := runCtl("wifi", "powersave", v)
	return err
}

func CtlNetTest() NetTestResult {
	out, err := exec.Command("/usr/local/bin/portixos-ctl", "net", "test").Output()
	var r NetTestResult
	if err == nil {
		_ = json.Unmarshal(out, &r)
	}
	return r
}

func CtlNetDHCP(iface string) error {
	_, err := runCtl("net", "dhcp", iface)
	return err
}

func CtlNetStatic(iface, cidr, gw, dns string) error {
	_, err := runCtl("net", "static", iface, cidr, gw, dns)
	return err
}

func CtlNetWoL(iface string, on bool) error {
	v := "off"
	if on {
		v = "on"
	}
	_, err := runCtl("net", "wol", iface, v)
	return err
}

func CtlSysSet(key, val string) error {
	out, err := runCtl("sys", "set", key, val)
	if err != nil {
		return fmt.Errorf("%s", strings.TrimSpace(string(out)))
	}
	return nil
}

func CtlPasswd(pw string) error {
	cmd := exec.Command("/usr/local/bin/portixos-ctl", "sys", "passwd")
	cmd.Stdin = strings.NewReader(pw + "\n")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s", strings.TrimSpace(string(out)))
	}
	return nil
}

func CtlStorageMount(dev string) (string, error) {
	out, err := runCtl("storage", "mount", dev)
	return strings.TrimSpace(string(out)), err
}

func CtlStorageUnmount(dev string) error {
	_, err := runCtl("storage", "unmount", dev)
	return err
}

func CtlStorageClean() error {
	_, err := runCtl("storage", "clean")
	return err
}

func CtlBackupCreate() (string, error) {
	out, err := runCtl("backup")
	return strings.TrimSpace(string(out)), err
}

func CtlUpdatesCheck() string {
	out, err := runCtl("updates", "check")
	if err != nil {
		return "?"
	}
	return strings.TrimSpace(string(out))
}

func CtlDiag() (string, error) {
	out, err := runCtl("diag")
	return strings.TrimSpace(string(out)), err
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

// ScanWifiNetworks unblocks rfkill, brings interface UP, and scans via portixos-ctl (non-fatal fallback to iw).
func ScanWifiNetworks() []WifiNet {
	if out, err := exec.Command("/usr/local/bin/portixos-ctl", "wifi", "scan").Output(); err == nil && len(out) > 0 {
		if list := ParseIwScanJSON(out); list != nil {
			return list
		}
	}
	iface := FindWifiIface()
	if iface == "" {
		return nil
	}
	_ = exec.Command("rfkill", "unblock", "wifi").Run()
	_ = exec.Command("ip", "link", "set", iface, "up").Run()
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
	for i := 0; i < len(list); i++ {
		for j := i + 1; j < len(list); j++ {
			if list[j].SignalDBm > list[i].SignalDBm {
				list[i], list[j] = list[j], list[i]
			}
		}
	}
	return list
}

// ConnectWifi delegates to portixos-ctl (persistent, strips #psk=, supports hidden SSID & dhcpcd/udhcpc).
func ConnectWifi(ssid, psk string) error {
	return ConnectWifiHidden(ssid, psk, false)
}

func ConnectWifiHidden(ssid, psk string, hidden bool) error {
	args := []string{"wifi", "connect", ssid, psk}
	if hidden {
		args = append(args, "--hidden")
	}
	if _, err := os.Stat("/usr/local/bin/portixos-ctl"); err == nil {
		out, cerr := runCtl(args...)
		if cerr != nil {
			return fmt.Errorf("%s", strings.TrimSpace(string(out)))
		}
		return nil
	}
	iface := FindWifiIface()
	if iface == "" {
		return fmt.Errorf("no wireless adapter found")
	}
	_ = exec.Command("rfkill", "unblock", "wifi").Run()
	_ = exec.Command("ip", "link", "set", iface, "up").Run()
	_ = os.MkdirAll("/etc/wpa_supplicant", 0700)
	var conf []byte
	if psk == "" {
		h := ""
		if hidden {
			h = "  scan_ssid=1\n"
		}
		conf = []byte(fmt.Sprintf("ctrl_interface=/run/wpa_supplicant\nupdate_config=1\n\nnetwork={\n  ssid=%q\n  key_mgmt=NONE\n%s}\n", ssid, h))
	} else {
		out, err := exec.Command("wpa_passphrase", ssid, psk).Output()
		if err != nil {
			return fmt.Errorf("wpa_passphrase failed: %w", err)
		}
		var sb strings.Builder
		sb.WriteString("ctrl_interface=/run/wpa_supplicant\nupdate_config=1\n\n")
		for _, ln := range strings.Split(string(out), "\n") {
			if strings.Contains(ln, "#psk=") {
				continue
			}
			sb.WriteString(ln + "\n")
			if hidden && strings.Contains(ln, "psk=") {
				sb.WriteString("    scan_ssid=1\n")
			}
		}
		conf = []byte(sb.String())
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
	if source == "dmesg" {
		out, err := exec.Command("dmesg").Output()
		if err != nil {
			return []string{"[INF] dmesg unavailable."}
		}
		var lines []string
		for _, ln := range strings.Split(strings.TrimSpace(string(out)), "\n") {
			if t := strings.TrimSpace(ln); t != "" {
				lines = append(lines, t)
			}
		}
		if len(lines) > maxLines {
			lines = lines[len(lines)-maxLines:]
		}
		return lines
	}
	var path string
	switch source {
	case "nginx":
		path = "/var/log/nginx/error.log"
	case "panel-tunnel":
		path = "/var/log/portix/tunnel-panel.log"
	case "apps-tunnel":
		path = "/var/log/portix/tunnel-apps.log"
	case "wifi":
		path = "/run/portixos-wifi-diag"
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
