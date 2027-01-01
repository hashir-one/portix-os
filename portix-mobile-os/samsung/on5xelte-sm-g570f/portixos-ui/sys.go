package main

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const passChangedFile = "/etc/portix/.pass-changed"
const uiPrefsFile = "/etc/portix/.ui-prefs"

type UIPrefs struct {
	AutoSleepSec int `json:"auto_sleep_sec"`
	Brightness   int `json:"brightness"`
}

const batteryCareConfFile = "/etc/portix/battery-care.conf"

type BatteryCareConf struct {
	Mode      string // auto | server | pocket
	PlugHours int
	FullMin   int
	UnplugMin int
	CapMin    int
	CapMax    int
}

func LoadBatteryCareConf() BatteryCareConf {
	cfg := BatteryCareConf{
		Mode:      "auto",
		PlugHours: 4,
		FullMin:   60,
		UnplugMin: 60,
		CapMin:    50,
		CapMax:    65,
	}
	b, err := os.ReadFile(batteryCareConfFile)
	if err != nil {
		return cfg
	}
	for _, raw := range strings.Split(string(b), "\n") {
		kv := strings.SplitN(strings.TrimSpace(raw), "=", 2)
		if len(kv) != 2 {
			continue
		}
		k, v := strings.TrimSpace(kv[0]), strings.TrimSpace(kv[1])
		switch k {
		case "MODE":
			if v == "auto" || v == "server" || v == "pocket" {
				cfg.Mode = v
			}
		case "PLUG_HOURS":
			if n, err := strconv.Atoi(v); err == nil && n >= 1 && n <= 48 {
				cfg.PlugHours = n
			}
		case "FULL_MIN":
			if n, err := strconv.Atoi(v); err == nil && n >= 5 && n <= 720 {
				cfg.FullMin = n
			}
		case "UNPLUG_MIN":
			if n, err := strconv.Atoi(v); err == nil && n >= 5 && n <= 720 {
				cfg.UnplugMin = n
			}
		case "CAP_MIN":
			if n, err := strconv.Atoi(v); err == nil && n >= 30 && n <= 80 {
				cfg.CapMin = n
			}
		case "CAP_MAX":
			if n, err := strconv.Atoi(v); err == nil && n >= 45 && n <= 95 {
				cfg.CapMax = n
			}
		}
	}
	if cfg.CapMax < cfg.CapMin+5 {
		cfg.CapMax = cfg.CapMin + 5
	}
	return cfg
}

func SaveBatteryCareConf(cfg BatteryCareConf) error {
	if cfg.Mode != "auto" && cfg.Mode != "server" && cfg.Mode != "pocket" {
		cfg.Mode = "auto"
	}
	if cfg.CapMax < cfg.CapMin+5 {
		cfg.CapMax = cfg.CapMin + 5
	}
	_ = os.MkdirAll("/etc/portix", 0755)
	body := fmt.Sprintf("MODE=%s\nPLUG_HOURS=%d\nFULL_MIN=%d\nUNPLUG_MIN=%d\nCAP_MIN=%d\nCAP_MAX=%d\n",
		cfg.Mode, cfg.PlugHours, cfg.FullMin, cfg.UnplugMin, cfg.CapMin, cfg.CapMax)
	tmp := batteryCareConfFile + ".tmp"
	if err := os.WriteFile(tmp, []byte(body), 0644); err != nil {
		return err
	}
	if err := os.Rename(tmp, batteryCareConfFile); err != nil {
		return err
	}
	// Wake portixos-powerd immediately via SIGHUP using its PID file (zero fork!)
	if b, err := os.ReadFile("/run/portixos-powerd.pid"); err == nil {
		if pid, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil && pid > 1 {
			_ = syscall.Kill(pid, syscall.SIGHUP)
		}
	}
	return nil
}

func LoadUIPrefs() UIPrefs {
	p := UIPrefs{AutoSleepSec: 45, Brightness: defaultBright}
	if b, err := os.ReadFile(uiPrefsFile); err == nil {
		_ = json.Unmarshal(b, &p)
	}
	if p.Brightness < 18 || p.Brightness > 255 {
		p.Brightness = defaultBright
	}
	return p
}

func SaveUIPrefs(p UIPrefs) {
	_ = os.MkdirAll("/etc/portix", 0755)
	if b, err := json.Marshal(p); err == nil {
		_ = os.WriteFile(uiPrefsFile, b, 0644)
	}
}

type WifiNetwork struct {
	SSID   string
	Signal int
	Secure bool
}

type DiagRow struct {
	Label  string
	Status string
	OK     bool
}

type SysInfo struct {
	Hostname        string
	Kernel          string
	OSVersion       string
	OSCodename      string
	OSPrettyName    string
	OTAAvailable    bool
	OTALatest       string
	OTALatestCode   string
	PHPUnit         string
	PHPLabel        string
	Uptime          string
	LoadAvg         string
	CPUPct          float64
	WifiSSID         string
	WifiSignal       int
	WifiIP           string
	SavedWifiCount   int
	USBIP            string
	IPv6Global       string
	DirectIPv6Active bool
	InternetOK       bool
	NetChecked       bool
	SwapAlgo         string
	SwapHasFile      bool
	PanelDomain      string
	SSHDomain       string
	PanelConfigured bool
	PassChanged     bool
	MemUsedMB       int
	MemTotalMB      int
	SwapUsedMB      int
	SwapTotMB       int
	DiskUsedGB      float64
	DiskTotGB       float64
	SDEnabled       bool
	SDPresent       bool
	SDMounted       bool
	SDDegraded      bool
	SDRawAvail      bool
	SDState         string
	SDLabel         string
	SDFSType        string
	SDUsedGB        float64
	SDTotGB         float64
	SDRawGB         float64
	SDActiveTargets int
	BatPct          int
	BatStatus       string
	BatVoltV        float64
	Plugged         bool
	TempC           float64
	SoCTempC        float64
	PowerMode       string
	PowerFreqMHz    int
	PowerMifMHz     int
	BCMode          string
	BCEff           string
	BCSlate         bool
	BCPlugSecs      int
	BCFullSecs      int
	BCUnplugSecs    int
	SitesCount      int
	ContainersCount int
	SvcPortix       bool
	SvcPanelTunnel  bool
	SvcAppsTunnel   bool
	SvcDocker       bool
	SvcSSHD         bool
	SvcNginx        bool
	SvcPHP          bool
	SvcMariaDB      bool
	SvcFail2ban     bool
	F2BBanned       int
	HasPMA          bool
	ActiveCount     int
	TotalSvcs       int
}

var (
	cpuMu         sync.Mutex
	prevCPUIdle   uint64
	prevCPUTot    uint64
	teeCacheMu    sync.Mutex
	teeCachedCnt  int
	teeCachedTime time.Time
)

// countTEEBlockedThreads counts permanent Samsung Exynos TEE D-state kernel threads
// (secure-logger, tee_irq_bh, tee_scheduler) that inflate /proc/loadavg by +3.00 while idle.
func countTEEBlockedThreads() int {
	teeCacheMu.Lock()
	if !teeCachedTime.IsZero() && time.Since(teeCachedTime) < 15*time.Second {
		cnt := teeCachedCnt
		teeCacheMu.Unlock()
		return cnt
	}
	teeCacheMu.Unlock()

	cnt := 0
	if entries, err := os.ReadDir("/proc"); err == nil {
		for _, e := range entries {
			name := e.Name()
			if len(name) == 0 || name[0] < '0' || name[0] > '9' {
				continue
			}
			commB, err := os.ReadFile("/proc/" + name + "/comm")
			if err != nil {
				continue
			}
			comm := strings.TrimSpace(string(commB))
			if comm != "secure-logger" && comm != "tee_irq_bh" && comm != "tee_scheduler" {
				continue
			}
			statB, err := os.ReadFile("/proc/" + name + "/stat")
			if err != nil {
				continue
			}
			statStr := string(statB)
			if rp := strings.LastIndexByte(statStr, ')'); rp > 0 && rp+2 < len(statStr) && statStr[rp+2] == 'D' {
				cnt++
			}
		}
	}

	teeCacheMu.Lock()
	teeCachedCnt = cnt
	teeCachedTime = time.Now()
	teeCacheMu.Unlock()
	return cnt
}

func adjustLoadAvgForTEE(rawLoad string, teeBlocked int) string {
	f := strings.Fields(rawLoad)
	if len(f) < 3 {
		return rawLoad
	}
	if teeBlocked <= 0 {
		return f[0] + " " + f[1] + " " + f[2]
	}
	out := make([]string, 3)
	for i := 0; i < 3; i++ {
		v, err := strconv.ParseFloat(f[i], 64)
		if err != nil {
			out[i] = f[i]
			continue
		}
		v -= float64(teeBlocked)
		if v < 0 {
			v = 0
		}
		out[i] = fmt.Sprintf("%.2f", v)
	}
	return out[0] + " " + out[1] + " " + out[2]
}

func sampleCPUPct() float64 {
	b, err := os.ReadFile("/proc/stat")
	if err != nil {
		return 0
	}
	first := strings.SplitN(string(b), "\n", 2)[0]
	f := strings.Fields(first)
	if len(f) < 5 || f[0] != "cpu" {
		return 0
	}
	var total, idle uint64
	for i := 1; i < len(f); i++ {
		v, _ := strconv.ParseUint(f[i], 10, 64)
		total += v
		if i == 4 || i == 5 { // idle + iowait
			idle += v
		}
	}
	cpuMu.Lock()
	defer cpuMu.Unlock()
	if prevCPUTot == 0 || total <= prevCPUTot {
		prevCPUTot = total
		prevCPUIdle = idle
		return 0
	}
	dt := float64(total - prevCPUTot)
	di := float64(idle - prevCPUIdle)
	prevCPUTot = total
	prevCPUIdle = idle
	pct := (1.0 - di/dt) * 100.0
	if pct < 0 {
		return 0
	}
	if pct > 100 {
		return 100
	}
	return pct
}

func parseTunnelHosts(path string) []string {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	hosts := []string{}
	for _, ln := range strings.Split(string(b), "\n") {
		t := strings.TrimSpace(ln)
		if strings.HasPrefix(t, "- hostname:") {
			h := strings.TrimSpace(strings.TrimPrefix(t, "- hostname:"))
			if h != "" {
				hosts = append(hosts, h)
			}
		} else if strings.HasPrefix(t, "hostname:") {
			h := strings.TrimSpace(strings.TrimPrefix(t, "hostname:"))
			if h != "" {
				hosts = append(hosts, h)
			}
		}
	}
	return hosts
}

// ReadFastSysInfo reads pure /proc, /sys, and config files with zero subprocess forks.
func ReadFastSysInfo(prev SysInfo) SysInfo {
	si := prev
	si.Hostname = "portixos"
	if b, err := os.ReadFile("/etc/hostname"); err == nil {
		if h := strings.TrimSpace(string(b)); h != "" {
			si.Hostname = h
		}
	}
	if b, err := os.ReadFile("/proc/sys/kernel/osrelease"); err == nil {
		si.Kernel = strings.TrimSpace(string(b))
	}
	si.OSVersion, si.OSCodename, si.OSPrettyName, si.OTAAvailable, si.OTALatest, si.OTALatestCode = ReadFastOTAInfo()
	si.PHPUnit, si.PHPLabel = detectInstalledPHP()
	if b, err := os.ReadFile("/proc/uptime"); err == nil {
		fields := strings.Fields(string(b))
		if len(fields) > 0 {
			sec, _ := strconv.ParseFloat(fields[0], 64)
			d := time.Duration(sec) * time.Second
			h := int(d.Hours())
			m := int(d.Minutes()) % 60
			if h >= 24 {
				si.Uptime = fmt.Sprintf("%dd %dh %dm", h/24, h%24, m)
			} else {
				si.Uptime = fmt.Sprintf("%dh %dm", h, m)
			}
		}
	}
	if b, err := os.ReadFile("/proc/loadavg"); err == nil {
		f := strings.Fields(string(b))
		if len(f) >= 3 {
			si.LoadAvg = adjustLoadAvgForTEE(f[0]+" "+f[1]+" "+f[2], countTEEBlockedThreads())
		}
	}
	si.CPUPct = sampleCPUPct()
	if b, err := os.ReadFile("/proc/meminfo"); err == nil {
		var tot, avail, swapTot, swapFree int64
		for _, line := range strings.Split(string(b), "\n") {
			f := strings.Fields(line)
			if len(f) < 2 {
				continue
			}
			v, _ := strconv.ParseInt(f[1], 10, 64)
			switch f[0] {
			case "MemTotal:":
				tot = v
			case "MemAvailable:":
				avail = v
			case "SwapTotal:":
				swapTot = v
			case "SwapFree:":
				swapFree = v
			}
		}
		si.MemTotalMB = int(tot / 1024)
		si.MemUsedMB = int((tot - avail) / 1024)
		si.SwapTotMB = int(swapTot / 1024)
		si.SwapUsedMB = int((swapTot - swapFree) / 1024)
	}
	var st syscall.Statfs_t
	if err := syscall.Statfs("/", &st); err == nil && st.Blocks > 0 {
		total := float64(st.Blocks) * float64(st.Bsize)
		free := float64(st.Bavail) * float64(st.Bsize)
		si.DiskTotGB = total / (1 << 30)
		si.DiskUsedGB = (total - free) / (1 << 30)
	}
	fst := ReadFastStorageTelemetry()
	si.SDEnabled = fst.Enabled
	si.SDPresent = fst.Present
	si.SDMounted = fst.Mounted
	si.SDDegraded = fst.Degraded
	si.SDRawAvail = fst.RawAvail
	si.SDState = fst.State
	si.SDLabel = fst.Label
	si.SDFSType = fst.FSType
	si.SDUsedGB = fst.UsedGB
	si.SDTotGB = fst.TotGB
	si.SDRawGB = fst.RawGB
	si.SDActiveTargets = fst.ActiveTargets
	if b, err := os.ReadFile("/sys/class/power_supply/battery/capacity"); err == nil {
		si.BatPct, _ = strconv.Atoi(strings.TrimSpace(string(b)))
	}
	if b, err := os.ReadFile("/sys/class/power_supply/battery/status"); err == nil {
		si.BatStatus = strings.TrimSpace(string(b))
	} else if si.BatStatus == "" {
		si.BatStatus = "Unknown"
	}
	if b, err := os.ReadFile("/sys/class/power_supply/battery/temp"); err == nil {
		t, _ := strconv.Atoi(strings.TrimSpace(string(b)))
		si.TempC = float64(t) / 10.0
	}
	if b, err := os.ReadFile("/sys/class/power_supply/battery/voltage_now"); err == nil {
		v, _ := strconv.Atoi(strings.TrimSpace(string(b)))
		si.BatVoltV = float64(v) / 1000000.0
	}
	if b, err := os.ReadFile("/sys/class/thermal/thermal_zone0/temp"); err == nil {
		t, _ := strconv.Atoi(strings.TrimSpace(string(b)))
		si.SoCTempC = float64(t) / 1000.0
	}
	if b, err := os.ReadFile("/run/portixos-power-state"); err == nil {
		line := strings.TrimSpace(string(b))
		parts := strings.Split(line, "|")
		if len(parts) > 0 && parts[0] != "" {
			si.PowerMode = parts[0]
		}
		for _, kv := range parts[1:] {
			switch {
			case strings.HasPrefix(kv, "plugged="):
				si.Plugged = strings.TrimPrefix(kv, "plugged=") == "1"
			case strings.HasPrefix(kv, "freq="):
				si.PowerFreqMHz, _ = strconv.Atoi(strings.TrimPrefix(kv, "freq="))
			case strings.HasPrefix(kv, "mif="):
				si.PowerMifMHz, _ = strconv.Atoi(strings.TrimPrefix(kv, "mif="))
			case strings.HasPrefix(kv, "bc_mode="):
				si.BCMode = strings.TrimPrefix(kv, "bc_mode=")
			case strings.HasPrefix(kv, "bc_eff="):
				si.BCEff = strings.TrimPrefix(kv, "bc_eff=")
			case strings.HasPrefix(kv, "slate="):
				si.BCSlate = strings.TrimPrefix(kv, "slate=") == "1"
			case strings.HasPrefix(kv, "ps="):
				si.BCPlugSecs, _ = strconv.Atoi(strings.TrimPrefix(kv, "ps="))
			case strings.HasPrefix(kv, "fs="):
				si.BCFullSecs, _ = strconv.Atoi(strings.TrimPrefix(kv, "fs="))
			case strings.HasPrefix(kv, "us="):
				si.BCUnplugSecs, _ = strconv.Atoi(strings.TrimPrefix(kv, "us="))
			}
		}
	}
	// Always read live CPU & LPDDR3 MIF bus clocks directly (2s fresh, zero forks)
	if b, err := os.ReadFile("/sys/devices/system/cpu/cpu0/cpufreq/scaling_cur_freq"); err == nil {
		if khz, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil && khz > 0 {
			si.PowerFreqMHz = khz / 1000
		}
	}
	if b, err := os.ReadFile("/sys/class/devfreq/17000010.devfreq_mif/cur_freq"); err == nil {
		if khz, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil && khz > 0 {
			si.PowerMifMHz = khz / 1000
		}
	}
	si.WifiIP = ifaceIPv4("wlan0")
	si.SavedWifiCount = CountSavedWifis()
	si.USBIP = ifaceIPv4("rndis0")
	if si.USBIP == "" {
		si.USBIP = ifaceIPv4("usb0")
	}
	si.IPv6Global = ifaceGlobalIPv6("wlan0")
	if _, err := os.Stat("/etc/portix/ipv6-direct.enabled"); err == nil {
		si.DirectIPv6Active = true
	} else {
		si.DirectIPv6Active = false
	}
	// If Wi-Fi drops, immediately mark offline without waiting for slow probe tick.
	if si.WifiIP == "" && si.IPv6Global == "" {
		si.InternetOK = false
		si.NetChecked = true
	}
	si.SwapAlgo = detectZramAlgo()
	si.SwapHasFile = hasSwapFile()

	// Read public domains directly from tunnel YAMLs (zero secrets).
	si.PanelDomain = ""
	if ph := parseTunnelHosts("/etc/portix/portix-panel.yml"); len(ph) > 0 {
		si.PanelDomain = ph[0]
	}
	si.SSHDomain = ""
	if ah := parseTunnelHosts("/etc/portix/portix-apps.yml"); len(ah) > 0 {
		for _, h := range ah {
			if strings.HasPrefix(strings.ToLower(h), "ssh.") {
				si.SSHDomain = h
				break
			}
		}
	}
	if b, err := os.ReadFile("/etc/portix/config.json"); err == nil {
		var m map[string]interface{}
		if json.Unmarshal(b, &m) == nil {
			if s, ok := m["jwt_secret"].(string); ok && s != "" {
				si.PanelConfigured = true
			}
			if si.PanelDomain == "" {
				if d, ok := m["panel_domain"].(string); ok && d != "" {
					si.PanelDomain = d
				}
			}
		}
	}
	if _, err := os.Stat(passChangedFile); err == nil {
		si.PassChanged = true
	}
	if st, err := os.Stat("/usr/share/phpmyadmin/index.php"); err == nil && !st.IsDir() {
		si.HasPMA = true
	} else {
		si.HasPMA = false
	}
	if matches, err := filepath.Glob("/etc/nginx/sites-enabled/*.conf"); err == nil {
		count := 0
		for _, p := range matches {
			base := strings.ToLower(filepath.Base(p))
			if strings.Contains(base, "phpmyadmin") {
				continue
			}
			count++
		}
		si.SitesCount = count
	}
	return si
}

// RefreshSlowSysInfo runs subprocess checks off the UI thread.
func RefreshSlowSysInfo(si SysInfo) SysInfo {
	si = ReadFastSysInfo(si)
	si.WifiSSID = ""
	si.WifiSignal = 0
	if out, err := exec.Command("iw", "dev", "wlan0", "link").Output(); err == nil {
		for _, line := range strings.Split(string(out), "\n") {
			line = strings.TrimSpace(line)
			if strings.HasPrefix(line, "SSID:") {
				si.WifiSSID = strings.TrimSpace(strings.TrimPrefix(line, "SSID:"))
			} else if strings.HasPrefix(line, "signal:") {
				f := strings.Fields(strings.TrimPrefix(line, "signal:"))
				if len(f) > 0 {
					si.WifiSignal, _ = strconv.Atoi(f[0])
				}
			}
		}
	}
	si.SvcPortix = isSvcActive("portix")
	si.SvcPanelTunnel = isSvcActive("portix-panel-tunnel")
	si.SvcAppsTunnel = isSvcActive("portix-apps-tunnel")
	si.SvcDocker = isSvcActive("docker")
	si.SvcSSHD = isSvcActive("sshd")
	si.SvcNginx = isSvcActive("nginx")
	si.PHPUnit, si.PHPLabel, si.SvcPHP = detectActivePHP()
	si.SvcMariaDB = isSvcActive("mariadb")
	si.SvcFail2ban = isSvcActive("fail2ban")
	if si.WifiIP != "" || si.IPv6Global != "" {
		si.InternetOK = checkInternetReachable()
		si.NetChecked = true
	} else {
		si.InternetOK = false
		si.NetChecked = true
	}

	si.F2BBanned = 0
	if si.SvcFail2ban {
		if out, err := exec.Command("fail2ban-client", "status", "sshd").Output(); err == nil {
			for _, ln := range strings.Split(string(out), "\n") {
				if idx := strings.Index(ln, "Currently banned:"); idx >= 0 {
					si.F2BBanned, _ = strconv.Atoi(strings.TrimSpace(ln[idx+len("Currently banned:"):]))
				}
			}
		}
	}
	si.ContainersCount = 0
	if si.SvcDocker {
		if out, err := exec.Command("docker", "ps", "-q").Output(); err == nil {
			trim := strings.TrimSpace(string(out))
			if trim != "" {
				si.ContainersCount = len(strings.Split(trim, "\n"))
			}
		}
	}

	checks := []bool{si.SvcPortix, si.SvcPanelTunnel, si.SvcAppsTunnel, si.SvcDocker, si.SvcNginx, si.SvcPHP, si.SvcMariaDB, si.SvcSSHD}
	si.TotalSvcs = len(checks)
	si.ActiveCount = 0
	for _, ok := range checks {
		if ok {
			si.ActiveCount++
		}
	}
	return si
}

func ReadSysInfo() SysInfo {
	return RefreshSlowSysInfo(SysInfo{Hostname: "portixos", BatStatus: "Unknown"})
}

func ControlService(svcName, action string) error {
	allowedSvc := map[string]bool{
		"portix": true, "portix-panel-tunnel": true, "portix-apps-tunnel": true,
		"docker": true, "nginx": true, "php-fpm83": true, "php-fpm84": true, "mariadb": true,
		"sshd": true, "fail2ban": true,
	}
	allowedAct := map[string]bool{"start": true, "stop": true, "restart": true}
	if !allowedSvc[svcName] || !allowedAct[action] {
		return fmt.Errorf("invalid service action")
	}
	out, err := exec.Command("rc-service", svcName, action).CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			msg = err.Error()
		}
		return fmt.Errorf("%s", msg)
	}
	return nil
}

func readTailBytes(path string, maxBytes int64) ([]byte, bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, false, err
	}
	truncated := false
	if st.Size() > maxBytes {
		if _, err := f.Seek(st.Size()-maxBytes, io.SeekStart); err == nil {
			truncated = true
		}
	}
	b, err := io.ReadAll(io.LimitReader(f, maxBytes))
	return b, truncated, err
}

func ReadLogTail(key string, maxLines int) []string {
	type logSrc struct {
		path   string
		filter string
	}
	var srcs []logSrc
	switch key {
	case "portix":
		srcs = []logSrc{{path: "/var/log/portix/portix.log"}, {path: "/var/log/portix.log"}}
	case "apps":
		srcs = []logSrc{{path: "/var/log/portix/portix-apps-tunnel.log"}}
	case "panel":
		srcs = []logSrc{{path: "/var/log/portix/portix-panel-tunnel.log"}}
	case "nginx":
		srcs = []logSrc{{path: "/var/log/nginx/error.log"}}
	case "ssh":
		srcs = []logSrc{{path: "/var/log/messages", filter: "sshd"}, {path: "/var/log/auth.log", filter: "sshd"}}
	case "thermal":
		// Do NOT filter /var/log/portix/thermal.log — powerd/BatteryCare/watchdog lines lack the word "thermal".
		srcs = []logSrc{{path: "/var/log/portix/thermal.log"}, {path: "/var/log/messages", filter: "thermal"}}
	case "ui":
		srcs = []logSrc{{path: "/var/log/portixos-ui.log"}}
	case "ota":
		srcs = []logSrc{{path: "/var/log/portixos-ota.log"}}
	default:
		return []string{"(unknown log source)"}
	}
	for _, src := range srcs {
		var tailLimit int64 = 32 * 1024
		if src.filter != "" {
			tailLimit = 128 * 1024
		}
		b, truncated, err := readTailBytes(src.path, tailLimit)
		if err != nil {
			continue
		}
		rawStr := strings.ReplaceAll(string(b), "\r\n", "\n")
		if truncated {
			if idx := strings.IndexByte(rawStr, '\n'); idx >= 0 {
				rawStr = rawStr[idx+1:]
			}
		}
		lines := strings.Split(rawStr, "\n")
		out := []string{}
		for i := len(lines) - 1; i >= 0 && len(out) < maxLines; i-- {
			ln := strings.TrimSpace(lines[i])
			if ln == "" {
				continue
			}
			if src.filter != "" && !strings.Contains(strings.ToLower(ln), src.filter) {
				continue
			}
			out = append(out, ln)
		}
		if len(out) == 0 && src.filter != "" {
			continue
		}
		for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
			out[i], out[j] = out[j], out[i]
		}
		if len(out) == 0 {
			return []string{"(log file is empty)"}
		}
		return out
	}
	return []string{"(no logs found yet)"}
}

func RunNetDiagnostics() []DiagRow {
	rows := []DiagRow{}
	wip := ifaceIPv4("wlan0")
	rows = append(rows, DiagRow{"Wi-Fi IPv4", firstNonEmpty(wip, "Disconnected"), wip != ""})

	uip := ifaceIPv4("rndis0")
	if uip == "" {
		uip = ifaceIPv4("usb0")
	}
	rows = append(rows, DiagRow{"USB RNDIS", firstNonEmpty(uip, "Unplugged"), uip != ""})

	// Internet ping (IPv4)
	if err := exec.Command("ping", "-c", "1", "-W", "2", "1.1.1.1").Run(); err == nil {
		rows = append(rows, DiagRow{"Internet (IPv4)", "Reachable", true})
	} else {
		rows = append(rows, DiagRow{"Internet (IPv4)", "Unreachable", false})
	}

	// Global IPv6 check
	v6 := ifaceGlobalIPv6("wlan0")
	if v6 != "" {
		if tcpProbeBool6("[2606:4700:4700::1111]:443") {
			rows = append(rows, DiagRow{"Internet (IPv6)", "Reachable", true})
		} else {
			rows = append(rows, DiagRow{"Internet (IPv6)", "Addr only (no egress)", false})
		}
	} else {
		rows = append(rows, DiagRow{"Internet (IPv6)", "No global prefix", false})
	}

	// DNS check
	if addrs, err := net.LookupHost("api.cloudflare.com"); err == nil && len(addrs) > 0 {
		rows = append(rows, DiagRow{"DNS Resolution", "OK (" + addrs[0] + ")", true})
	} else {
		rows = append(rows, DiagRow{"DNS Resolution", "Failed", false})
	}

	// Tunnel metrics ready probes
	rows = append(rows, DiagRow{"Panel Tunnel", tcpProbe("127.0.0.1:20241"), tcpProbeBool("127.0.0.1:20241")})
	rows = append(rows, DiagRow{"Apps Tunnel", tcpProbe("127.0.0.1:20242"), tcpProbeBool("127.0.0.1:20242")})
	return rows
}

func tcpProbeBool(addr string) bool {
	c, err := net.DialTimeout("tcp", addr, 800*time.Millisecond)
	if err != nil {
		return false
	}
	_ = c.Close()
	return true
}

func tcpProbeBool6(addr string) bool {
	c, err := net.DialTimeout("tcp6", addr, 1200*time.Millisecond)
	if err != nil {
		return false
	}
	_ = c.Close()
	return true
}

func checkInternetReachable() bool {
	for _, addr := range []string{"1.1.1.1:443", "8.8.8.8:53"} {
		c, err := net.DialTimeout("tcp4", addr, 1200*time.Millisecond)
		if err == nil {
			_ = c.Close()
			return true
		}
	}
	return tcpProbeBool6("[2606:4700:4700::1111]:443")
}

func ifaceGlobalIPv6(name string) string {
	ifc, err := net.InterfaceByName(name)
	if err != nil {
		return ""
	}
	addrs, err := ifc.Addrs()
	if err != nil {
		return ""
	}
	for _, a := range addrs {
		ipn, ok := a.(*net.IPNet)
		if !ok || ipn.IP.To4() != nil {
			continue
		}
		ip16 := ipn.IP.To16()
		if ip16 == nil || !ipn.IP.IsGlobalUnicast() {
			continue
		}
		if ip16[0]&0xfe == 0xfc || (ip16[0] == 0xfe && ip16[1]&0xc0 == 0x80) {
			continue
		}
		if ip16[0]&0xe0 == 0x20 {
			return ipn.IP.String()
		}
	}
	return ""
}

func detectZramAlgo() string {
	b, err := os.ReadFile("/sys/block/zram0/comp_algorithm")
	if err != nil {
		return "zram"
	}
	for _, tok := range strings.Fields(string(b)) {
		if strings.HasPrefix(tok, "[") && strings.HasSuffix(tok, "]") {
			return strings.ToUpper(strings.Trim(tok, "[]"))
		}
	}
	return "zram"
}

func hasSwapFile() bool {
	b, err := os.ReadFile("/proc/swaps")
	if err != nil {
		return false
	}
	for _, ln := range strings.Split(string(b), "\n")[1:] {
		f := strings.Fields(ln)
		if len(f) >= 2 && f[1] == "file" {
			return true
		}
	}
	return false
}

func tcpProbe(addr string) string {
	if tcpProbeBool(addr) {
		return "Listening"
	}
	return "Offline"
}

func QuickCleanSafe() (int64, string) {
	var freed int64
	removed := 0
	// Clean /var/cache/apk/*
	_ = filepath.Walk("/var/cache/apk", func(p string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() || strings.EqualFold(info.Name(), "lock") {
			return nil
		}
		if info.Mode().IsRegular() {
			sz := info.Size()
			if os.Remove(p) == nil {
				freed += sz
				removed++
			}
		}
		return nil
	})
	// Clean stale /tmp regular files >24h (never sockets/PIDs/SSH)
	cutoff := time.Now().Add(-24 * time.Hour)
	if entries, err := os.ReadDir("/tmp"); err == nil {
		for _, e := range entries {
			low := strings.ToLower(e.Name())
			if e.IsDir() || strings.HasSuffix(low, ".pid") || strings.HasSuffix(low, ".sock") || strings.HasPrefix(low, "ssh-") {
				continue
			}
			full := filepath.Join("/tmp", e.Name())
			if info, err := os.Lstat(full); err == nil && info.Mode().IsRegular() && info.ModTime().Before(cutoff) {
				sz := info.Size()
				if os.Remove(full) == nil {
					freed += sz
					removed++
				}
			}
		}
	}
	return freed, fmt.Sprintf("Cleared %d file(s) (%.1f MB)", removed, float64(freed)/(1024*1024))
}

func RunStackAction(action string) error {
	out, err := exec.Command("/usr/local/bin/portixos-stack", action).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s", strings.TrimSpace(string(out)))
	}
	return nil
}

func ifaceIPv4(name string) string {
	ifc, err := net.InterfaceByName(name)
	if err != nil {
		return ""
	}
	addrs, err := ifc.Addrs()
	if err != nil {
		return ""
	}
	for _, a := range addrs {
		if ipn, ok := a.(*net.IPNet); ok && ipn.IP.To4() != nil {
			return ipn.IP.String()
		}
	}
	return ""
}

func detectInstalledPHP() (unit, label string) {
	// Prefer PHP 8.4 when present; fall back cleanly to PHP 8.3.
	if _, err := os.Stat("/etc/init.d/php-fpm84"); err == nil {
		return "php-fpm84", "PHP 8.4 FPM"
	}
	return "php-fpm83", "PHP 8.3 FPM"
}

func detectActivePHP() (unit, label string, active bool) {
	if _, err := os.Stat("/etc/init.d/php-fpm84"); err == nil && isSvcActive("php-fpm84") {
		return "php-fpm84", "PHP 8.4 FPM", true
	}
	if _, err := os.Stat("/etc/init.d/php-fpm83"); err == nil && isSvcActive("php-fpm83") {
		return "php-fpm83", "PHP 8.3 FPM", true
	}
	u, l := detectInstalledPHP()
	return u, l, false
}

func isSvcActive(name string) bool {
	return exec.Command("rc-service", name, "status").Run() == nil
}

func ScanWifi() ([]WifiNetwork, error) {
	_ = exec.Command("ip", "link", "set", "wlan0", "up").Run()
	out, err := exec.Command("iw", "dev", "wlan0", "scan").CombinedOutput()
	if err != nil && len(out) == 0 {
		return nil, err
	}
	best := make(map[string]WifiNetwork)
	var cur WifiNetwork
	commit := func() {
		if cur.SSID == "" {
			return
		}
		if prev, ok := best[cur.SSID]; !ok || cur.Signal > prev.Signal {
			best[cur.SSID] = cur
		}
	}
	for _, raw := range strings.Split(string(out), "\n") {
		line := strings.TrimSpace(raw)
		if strings.HasPrefix(line, "BSS ") {
			commit()
			cur = WifiNetwork{Signal: -99}
		} else if strings.HasPrefix(line, "signal:") {
			f := strings.Fields(strings.TrimPrefix(line, "signal:"))
			if len(f) > 0 {
				v, _ := strconv.ParseFloat(f[0], 64)
				cur.Signal = int(v)
			}
		} else if strings.HasPrefix(line, "SSID:") {
			cur.SSID = strings.TrimSpace(strings.TrimPrefix(line, "SSID:"))
		} else if strings.Contains(line, "RSN:") || strings.Contains(line, "WPA:") || strings.Contains(line, "Privacy") {
			cur.Secure = true
		}
	}
	commit()
	list := make([]WifiNetwork, 0, len(best))
	for _, n := range best {
		list = append(list, n)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Signal > list[j].Signal })
	return list, nil
}

func SetRootPassword(pass string) error {
	cmd := exec.Command("chpasswd")
	cmd.Stdin = strings.NewReader("root:" + pass + "\n")
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%s", strings.TrimSpace(string(out)))
	}
	_ = os.MkdirAll("/etc/portix", 0755)
	_ = os.WriteFile(passChangedFile, []byte(time.Now().Format(time.RFC3339)+"\n"), 0600)
	return nil
}

func GenerateStrongPassword(length int) string {
	const chars = "ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnpqrstuvwxyz23456789"
	out := make([]byte, length)
	for i := range out {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(chars))))
		if err != nil {
			out[i] = chars[i%len(chars)]
		} else {
			out[i] = chars[n.Int64()]
		}
	}
	return string(out)
}
