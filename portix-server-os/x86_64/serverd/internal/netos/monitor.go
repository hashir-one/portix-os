package netos

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// IFaceStat describes physical/virtual interface link status, duplex, errors & drops.
type IFaceStat struct {
	Name    string `json:"name"`
	Role    string `json:"role"` // WAN | LAN | WIFI | BRIDGE | SHAPING | VLAN
	Up      bool   `json:"up"`
	IP      string `json:"ip"`
	MAC     string `json:"mac"`
	Speed   string `json:"speed"`
	Duplex  string `json:"duplex"`
	RxBytes uint64 `json:"rx_bytes"`
	TxBytes uint64 `json:"tx_bytes"`
	RxErr   uint64 `json:"rx_err"`
	TxErr   uint64 `json:"tx_err"`
	Drops   uint64 `json:"drops"`
	Driver  string `json:"driver"`
	WoL     bool   `json:"wol"`
}

// SeriesPoint holds one 1 Hz telemetry sample for uPlot time-series charts.
type SeriesPoint struct {
	TS       int64   `json:"ts"`
	DownMbps float64 `json:"down_mbps"`
	UpMbps   float64 `json:"up_mbps"`
	LatMs    float64 `json:"lat_ms"`
}

// HostMetrics captures live server hardware metrics (CPU, Clock, Temp, RAM, ZRAM, Disk, Battery, Lid).
type HostMetrics struct {
	Hostname      string  `json:"hostname"`
	BaseOS        string  `json:"base_os"`
	Kernel        string  `json:"kernel"`
	Version       string  `json:"version"`
	Uptime        string  `json:"uptime"`
	CPUModel      string  `json:"cpu_model"`
	CPUCores      int     `json:"cpu_cores"`
	CPUPct        float64 `json:"cpu_pct"`
	CPUMHz        int     `json:"cpu_mhz"`
	TempC         int     `json:"temp_c"`
	MemTotalMB    uint64  `json:"mem_total_mb"`
	MemUsedMB     uint64  `json:"mem_used_mb"`
	ZramMB        uint64  `json:"zram_mb"`
	DiskTotalGB   float64 `json:"disk_total_gb"`
	DiskUsedGB    float64 `json:"disk_used_gb"`
	ACOnline      bool    `json:"ac_online"`
	BatteryPct    int     `json:"battery_pct"`
	BatteryHealth int     `json:"battery_health"`
	LidPolicy     string  `json:"lid_policy"`
	PowerMode     string  `json:"power_mode"`
	PrimaryIP     string  `json:"primary_ip"`
	PrimaryIFace  string  `json:"primary_iface"`
	DownMbps      float64 `json:"down_mbps"`
	UpMbps        float64 `json:"up_mbps"`
	LatencyMs     float64 `json:"latency_ms"`
	FirewallDrops int64   `json:"firewall_drops"`
	DailyTotalGB  float64 `json:"daily_total_gb"`
}

// Monitor samples host & network metrics cleanly with zero stutter.
type Monitor struct {
	mu       sync.Mutex
	demo     bool
	version  string
	lastIdle uint64
	lastTot  uint64
	lastRx   uint64
	lastTx   uint64
	lastAt   time.Time
	series   []SeriesPoint
}

func NewMonitor(demo bool, version string) *Monitor {
	m := &Monitor{demo: demo, version: version}
	now := time.Now().Unix()
	if demo {
		// Seed 60 smooth realistic points for immediate chart rendering
		for i := 59; i >= 0; i-- {
			wave := float64((i*7)%13) * 1.4
			m.series = append(m.series, SeriesPoint{
				TS:       now - int64(i*60),
				DownMbps: 34.0 + wave + float64((60-i)%5)*1.2,
				UpMbps:   9.0 + wave*0.32,
				LatMs:    12.5 + float64(i%4)*0.8,
			})
		}
	}
	return m
}

func (m *Monitor) Series(limit int) []SeriesPoint {
	m.mu.Lock()
	defer m.mu.Unlock()
	if limit <= 0 || limit >= len(m.series) {
		out := make([]SeriesPoint, len(m.series))
		copy(out, m.series)
		return out
	}
	out := make([]SeriesPoint, limit)
	copy(out, m.series[len(m.series)-limit:])
	return out
}

func (m *Monitor) SampleHost(wanIFace string) HostMetrics {
	if m.demo {
		return DemoHostMetrics(m.version)
	}
	hm := HostMetrics{
		BaseOS:     "Debian 12 (bookworm)",
		Version:    m.version,
		LidPolicy:  readTrimFile("/etc/portix/lid-policy", "server"),
		PowerMode:  readTrimFile("/etc/portix/power-mode", "balanced"),
		BatteryPct: -1,
	}
	hm.Hostname, _ = os.Hostname()
	hm.Kernel = readTrimFile("/proc/sys/kernel/osrelease", "")
	hm.Uptime = readUptimeStr()
	hm.CPUModel, hm.CPUCores = readCPUModel()
	hm.CPUPct = m.readCPUPct()
	if khz, err := strconv.Atoi(readTrimFile("/sys/devices/system/cpu/cpu0/cpufreq/scaling_cur_freq", "0")); err == nil && khz > 0 {
		hm.CPUMHz = khz / 1000
	} else {
		hm.CPUMHz = readCPUMHzFallback()
	}
	hm.TempC = readMaxTempC()
	hm.MemTotalMB, hm.MemUsedMB, hm.ZramMB = readMemStats()
	hm.DiskTotalGB, hm.DiskUsedGB = readRootDiskGB()
	hm.PrimaryIFace, hm.PrimaryIP = readPrimaryIP()
	hm.ACOnline, hm.BatteryPct, hm.BatteryHealth = readBatteryStats()
	hm.DownMbps, hm.UpMbps = m.readIFaceRate(wanIFace)

	m.mu.Lock()
	m.series = append(m.series, SeriesPoint{
		TS:       time.Now().Unix(),
		DownMbps: hm.DownMbps,
		UpMbps:   hm.UpMbps,
		LatMs:    hm.LatencyMs,
	})
	if len(m.series) > 360 {
		m.series = m.series[len(m.series)-360:]
	}
	m.mu.Unlock()
	return hm
}

func (m *Monitor) ListInterfaces(wanIF, lanIF string) []IFaceStat {
	if m.demo {
		return DemoInterfaces()
	}
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var out []IFaceStat
	for _, inf := range ifaces {
		if inf.Flags&net.FlagLoopback != 0 {
			continue
		}
		st := IFaceStat{
			Name: inf.Name,
			Up:   inf.Flags&net.FlagUp != 0,
			MAC:  strings.ToUpper(inf.HardwareAddr.String()),
		}
		switch {
		case inf.Name == wanIF:
			st.Role = "WAN"
		case inf.Name == lanIF:
			st.Role = "LAN"
		case strings.HasPrefix(inf.Name, "wl"):
			st.Role = "WIFI"
		case strings.HasPrefix(inf.Name, "docker") || strings.HasPrefix(inf.Name, "br-"):
			st.Role = "BRIDGE"
		case strings.HasPrefix(inf.Name, "ifb"):
			st.Role = "SHAPING"
		case strings.Contains(inf.Name, "."):
			st.Role = "VLAN"
		default:
			st.Role = "LAN"
		}
		addrs, _ := inf.Addrs()
		for _, a := range addrs {
			if ipn, ok := a.(*net.IPNet); ok && ipn.IP.To4() != nil {
				st.IP = ipn.IP.String()
				break
			}
		}
		base := "/sys/class/net/" + inf.Name
		if drv, err := os.Readlink(base + "/device/driver"); err == nil {
			st.Driver = filepath.Base(drv)
		}
		st.RxBytes = readUintFile(base + "/statistics/rx_bytes")
		st.TxBytes = readUintFile(base + "/statistics/tx_bytes")
		st.RxErr = readUintFile(base + "/statistics/rx_errors")
		st.TxErr = readUintFile(base + "/statistics/tx_errors")
		st.Drops = readUintFile(base + "/statistics/rx_dropped") + readUintFile(base+"/statistics/tx_dropped")
		if et, err := exec.Command("ethtool", inf.Name).Output(); err == nil {
			for _, ln := range strings.Split(string(et), "\n") {
				ln = strings.TrimSpace(ln)
				if strings.HasPrefix(ln, "Speed:") {
					st.Speed = strings.TrimSpace(strings.TrimPrefix(ln, "Speed:"))
				} else if strings.HasPrefix(ln, "Duplex:") {
					st.Duplex = strings.TrimSpace(strings.TrimPrefix(ln, "Duplex:"))
				} else if strings.HasPrefix(ln, "Wake-on:") {
					st.WoL = strings.Contains(ln, "g")
				}
			}
		}
		out = append(out, st)
	}
	return out
}

func (m *Monitor) readCPUPct() float64 {
	b, err := os.ReadFile("/proc/stat")
	if err != nil {
		return 0
	}
	for _, ln := range strings.Split(string(b), "\n") {
		if !strings.HasPrefix(ln, "cpu ") {
			continue
		}
		f := strings.Fields(ln)
		var tot, idle uint64
		for i := 1; i < len(f); i++ {
			v, _ := strconv.ParseUint(f[i], 10, 64)
			tot += v
			if i == 4 || i == 5 {
				idle += v
			}
		}
		m.mu.Lock()
		dt, di := tot-m.lastTot, idle-m.lastIdle
		m.lastTot, m.lastIdle = tot, idle
		m.mu.Unlock()
		if dt == 0 {
			return 0
		}
		return float64(dt-di) * 100.0 / float64(dt)
	}
	return 0
}

func (m *Monitor) readIFaceRate(iface string) (downMbps, upMbps float64) {
	if iface == "" {
		iface, _ = readPrimaryIP()
	}
	if iface == "" {
		return 0, 0
	}
	rx := readUintFile("/sys/class/net/" + iface + "/statistics/rx_bytes")
	tx := readUintFile("/sys/class/net/" + iface + "/statistics/tx_bytes")
	now := time.Now()
	m.mu.Lock()
	dt := now.Sub(m.lastAt).Seconds()
	if !m.lastAt.IsZero() && dt > 0.2 {
		if rx >= m.lastRx {
			downMbps = float64(rx-m.lastRx) * 8 / 1e6 / dt
		}
		if tx >= m.lastTx {
			upMbps = float64(tx-m.lastTx) * 8 / 1e6 / dt
		}
	}
	m.lastRx, m.lastTx, m.lastAt = rx, tx, now
	m.mu.Unlock()
	return downMbps, upMbps
}

func readTrimFile(path, fb string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return fb
	}
	s := strings.TrimSpace(string(b))
	if s == "" {
		return fb
	}
	return s
}

func readUintFile(path string) uint64 {
	v, _ := strconv.ParseUint(readTrimFile(path, "0"), 10, 64)
	return v
}

func readCPUModel() (string, int) {
	b, err := os.ReadFile("/proc/cpuinfo")
	if err != nil {
		return "x86_64 CPU", 1
	}
	model := "x86_64 CPU"
	cores := 0
	for _, ln := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(ln, "model name") && model == "x86_64 CPU" {
			if p := strings.SplitN(ln, ":", 2); len(p) == 2 {
				model = strings.TrimSpace(p[1])
			}
		} else if strings.HasPrefix(ln, "processor") {
			cores++
		}
	}
	if cores == 0 {
		cores = 1
	}
	return model, cores
}

func readCPUMHzFallback() int {
	b, err := os.ReadFile("/proc/cpuinfo")
	if err != nil {
		return 0
	}
	for _, ln := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(ln, "cpu MHz") {
			if p := strings.SplitN(ln, ":", 2); len(p) == 2 {
				if v, err := strconv.ParseFloat(strings.TrimSpace(p[1]), 64); err == nil && v > 0 {
					return int(v)
				}
			}
		}
	}
	return 0
}

func readMaxTempC() int {
	maxT := 0
	for _, g := range []string{"/sys/class/thermal/thermal_zone*/temp", "/sys/class/hwmon/hwmon*/temp*_input"} {
		paths, _ := filepath.Glob(g)
		for _, p := range paths {
			v, err := strconv.Atoi(readTrimFile(p, "0"))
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

func readMemStats() (tot, used, zram uint64) {
	b, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0, 0, 0
	}
	var avail uint64
	for _, ln := range strings.Split(string(b), "\n") {
		f := strings.Fields(ln)
		if len(f) < 2 {
			continue
		}
		kb, _ := strconv.ParseUint(f[1], 10, 64)
		switch f[0] {
		case "MemTotal:":
			tot = kb / 1024
		case "MemAvailable:":
			avail = kb / 1024
		case "SwapTotal:":
			zram = kb / 1024
		}
	}
	if tot >= avail {
		used = tot - avail
	}
	return tot, used, zram
}

func readUptimeStr() string {
	f := strings.Fields(readTrimFile("/proc/uptime", "0"))
	if len(f) == 0 {
		return "—"
	}
	sec, _ := strconv.ParseFloat(f[0], 64)
	d := time.Duration(sec) * time.Second
	h := int(d.Hours())
	min := int(d.Minutes()) % 60
	if h >= 24 {
		return strconv.Itoa(h/24) + "d " + strconv.Itoa(h%24) + "h"
	}
	return strconv.Itoa(h) + "h " + strconv.Itoa(min) + "m"
}

func readPrimaryIP() (string, string) {
	ifs, err := net.Interfaces()
	if err != nil {
		return "—", "Offline"
	}
	for _, i := range ifs {
		if i.Flags&net.FlagUp == 0 || i.Flags&net.FlagLoopback != 0 {
			continue
		}
		if strings.HasPrefix(i.Name, "docker") || strings.HasPrefix(i.Name, "br-") || strings.HasPrefix(i.Name, "veth") {
			continue
		}
		addrs, _ := i.Addrs()
		for _, a := range addrs {
			if ipn, ok := a.(*net.IPNet); ok && ipn.IP.To4() != nil {
				return i.Name, ipn.IP.String()
			}
		}
	}
	return "—", "Offline"
}

func readBatteryStats() (ac bool, pct int, health int) {
	pct, health = -1, -1
	dirs, _ := filepath.Glob("/sys/class/power_supply/*")
	for _, d := range dirs {
		n := filepath.Base(d)
		if strings.HasPrefix(n, "AC") || strings.HasPrefix(n, "ADP") {
			if readTrimFile(filepath.Join(d, "online"), "0") == "1" {
				ac = true
			}
		} else if strings.HasPrefix(n, "BAT") {
			if v, err := strconv.Atoi(readTrimFile(filepath.Join(d, "capacity"), "-1")); err == nil {
				pct = v
			}
			ef, _ := strconv.ParseInt(readTrimFile(filepath.Join(d, "energy_full"), "0"), 10, 64)
			ed, _ := strconv.ParseInt(readTrimFile(filepath.Join(d, "energy_full_design"), "0"), 10, 64)
			if ed > 0 && ef > 0 {
				health = int(ef * 100 / ed)
				if health > 100 {
					health = 100
				}
			}
		}
	}
	return ac, pct, health
}
