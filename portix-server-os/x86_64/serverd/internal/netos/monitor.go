package netos

import (
	"context"
	"encoding/json"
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
	Role    string `json:"role"` // WAN | LAN | WAN+LAN | WIFI | BRIDGE | SHAPING | VLAN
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

// SeriesPoint holds one telemetry sample for charts.
type SeriesPoint struct {
	TS       int64   `json:"ts"`
	DownMbps float64 `json:"down_mbps"`
	UpMbps   float64 `json:"up_mbps"`
	LatMs    float64 `json:"lat_ms"`
}

// HostMetrics captures live server hardware metrics (CPU, Clock, Temp, RAM, ZRAM, Disk, Battery, Lid).
type HostMetrics struct {
	Hostname         string  `json:"hostname"`
	BaseOS           string  `json:"base_os"`
	Kernel           string  `json:"kernel"`
	Version          string  `json:"version"`
	Uptime           string  `json:"uptime"`
	CPUModel         string  `json:"cpu_model"`
	CPUCores         int     `json:"cpu_cores"`
	CPUPct           float64 `json:"cpu_pct"`
	CPUMHz           int     `json:"cpu_mhz"`
	TempC            int     `json:"temp_c"`
	MemTotalMB       uint64  `json:"mem_total_mb"`
	MemUsedMB        uint64  `json:"mem_used_mb"`
	ZramMB           uint64  `json:"zram_mb"`
	SwapTotalMB      uint64  `json:"swap_total_mb"`
	DiskTotalGB      float64 `json:"disk_total_gb"`
	DiskUsedGB       float64 `json:"disk_used_gb"`
	ACOnline         bool    `json:"ac_online"`
	BatteryPct       int     `json:"battery_pct"`
	BatteryHealth    int     `json:"battery_health"`
	LidPolicy        string  `json:"lid_policy"`
	PowerMode        string  `json:"power_mode"`
	ScreenBrightness int     `json:"screen_brightness"`
	PrimaryIP        string  `json:"primary_ip"`
	PrimaryIFace     string  `json:"primary_iface"`
	DownMbps         float64 `json:"down_mbps"`
	UpMbps           float64 `json:"up_mbps"`
	LatencyMs        float64 `json:"latency_ms"`
	FirewallDrops    int64   `json:"firewall_drops"`
	DailyTotalGB     float64 `json:"daily_total_gb"`
}

// Monitor samples host & network metrics cleanly with jiffy-safe caching and steady series cadence.
type Monitor struct {
	mu           sync.Mutex
	demo         bool
	version      string
	lastIdle     uint64
	lastTot      uint64
	lastCPUPct   float64
	lastCPUAt    time.Time
	lastIFace    string
	lastRx       uint64
	lastTx       uint64
	lastDown     float64
	lastUp       float64
	lastAt       time.Time
	lastSeriesAt time.Time
	lastLatMs    float64
	lastDrops    int64
	lastDropsAt  time.Time
	series       []SeriesPoint
}

func (m *Monitor) SetLatency(ms float64) {
	m.mu.Lock()
	m.lastLatMs = ms
	m.mu.Unlock()
}

func NewMonitor(demo bool, version string) *Monitor {
	m := &Monitor{demo: demo, version: version}
	now := time.Now().Unix()
	if demo {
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
		BaseOS:           "Debian 12 (bookworm)",
		Version:          m.version,
		LidPolicy:        readTrimFile("/etc/portix/lid-policy", "server"),
		PowerMode:        readTrimFile("/etc/portix/power-mode", "balanced"),
		ScreenBrightness: 75,
		BatteryPct:       -1,
	}
	if bl, err := strconv.Atoi(readTrimFile("/etc/portix/screen-brightness", "75")); err == nil && bl >= 10 && bl <= 100 {
		hm.ScreenBrightness = bl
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
	hm.MemTotalMB, hm.MemUsedMB, hm.ZramMB, hm.SwapTotalMB = readMemStats()
	hm.DiskTotalGB, hm.DiskUsedGB = readRootDiskGB()
	hm.PrimaryIFace, hm.PrimaryIP = readPrimaryIP()
	hm.ACOnline, hm.BatteryPct, hm.BatteryHealth = readBatteryStats()
	rateIF := wanIFace
	if rateIF == "" || rateIF == "—" {
		rateIF = hm.PrimaryIFace
	}
	hm.DownMbps, hm.UpMbps = m.readIFaceRate(rateIF)
	hm.FirewallDrops = m.readFirewallDrops()

	now := time.Now()
	m.mu.Lock()
	hm.LatencyMs = m.lastLatMs
	if m.lastSeriesAt.IsZero() || now.Sub(m.lastSeriesAt) >= 2*time.Second {
		m.lastSeriesAt = now
		m.series = append(m.series, SeriesPoint{
			TS:       now.Unix(),
			DownMbps: hm.DownMbps,
			UpMbps:   hm.UpMbps,
			LatMs:    hm.LatencyMs,
		})
		if len(m.series) > 360 {
			m.series = m.series[len(m.series)-360:]
		}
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
		return []IFaceStat{}
	}
	out := make([]IFaceStat, 0, len(ifaces))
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
		case inf.Name == wanIF && inf.Name == lanIF:
			st.Role = "WAN+LAN"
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
		case isVirtualNIC(inf.Name):
			st.Role = "VIRTUAL"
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
		// Skip ethtool on virtual interfaces (saves dozens of subprocesses per poll)
		if !isVirtualNIC(inf.Name) && IsSafeIFace(inf.Name) {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			et, err := exec.CommandContext(ctx, "ethtool", "--", inf.Name).Output()
			cancel()
			if err == nil {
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
		}
		out = append(out, st)
	}
	return out
}

func (m *Monitor) readCPUPct() float64 {
	m.mu.Lock()
	if !m.lastCPUAt.IsZero() && time.Since(m.lastCPUAt) < 500*time.Millisecond {
		v := m.lastCPUPct
		m.mu.Unlock()
		return v
	}
	m.mu.Unlock()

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
		for i := 1; i < len(f) && i <= 8; i++ {
			v, _ := strconv.ParseUint(f[i], 10, 64)
			tot += v
			if i == 4 || i == 5 {
				idle += v
			}
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		prevTot, prevIdle := m.lastTot, m.lastIdle
		m.lastTot, m.lastIdle = tot, idle
		m.lastCPUAt = time.Now()
		if prevTot == 0 || tot <= prevTot || idle < prevIdle {
			return m.lastCPUPct
		}
		dt, di := tot-prevTot, idle-prevIdle
		if di > dt {
			return m.lastCPUPct
		}
		m.lastCPUPct = float64(dt-di) * 100.0 / float64(dt)
		return m.lastCPUPct
	}
	return 0
}

func (m *Monitor) readFirewallDrops() int64 {
	m.mu.Lock()
	if !m.lastDropsAt.IsZero() && time.Since(m.lastDropsAt) < 10*time.Second {
		v := m.lastDrops
		m.mu.Unlock()
		return v
	}
	prevDrops := m.lastDrops
	m.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	out, err := exec.CommandContext(ctx, "nft", "-j", "list", "chain", "inet", "portix_netos", "input").Output()
	cancel()
	if err != nil {
		m.mu.Lock()
		m.lastDropsAt = time.Now()
		m.mu.Unlock()
		return prevDrops
	}
	var doc struct {
		NFTables []struct {
			Rule *struct {
				Comment string `json:"comment"`
				Expr    []struct {
					Counter *struct {
						Packets int64 `json:"packets"`
					} `json:"counter"`
				} `json:"expr"`
			} `json:"rule"`
		} `json:"nftables"`
	}
	if json.Unmarshal(out, &doc) != nil {
		return prevDrops
	}
	var drops int64
	for _, entry := range doc.NFTables {
		if entry.Rule == nil || entry.Rule.Comment != "default_drop_input" {
			continue
		}
		for _, ex := range entry.Rule.Expr {
			if ex.Counter != nil {
				drops += ex.Counter.Packets
			}
		}
	}
	m.mu.Lock()
	m.lastDrops = drops
	m.lastDropsAt = time.Now()
	m.mu.Unlock()
	return drops
}

func (m *Monitor) readIFaceRate(iface string) (downMbps, upMbps float64) {
	if !IsSafeIFace(iface) {
		return 0, 0
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	rx := readUintFile("/sys/class/net/" + iface + "/statistics/rx_bytes")
	tx := readUintFile("/sys/class/net/" + iface + "/statistics/tx_bytes")
	now := time.Now()
	if m.lastAt.IsZero() || m.lastIFace != iface {
		m.lastIFace = iface
		m.lastRx, m.lastTx, m.lastAt = rx, tx, now
		m.lastDown, m.lastUp = 0, 0
		return 0, 0
	}
	dt := now.Sub(m.lastAt).Seconds()
	if dt <= 0.25 {
		return m.lastDown, m.lastUp
	}
	if rx >= m.lastRx {
		downMbps = float64(rx-m.lastRx) * 8 / 1e6 / dt
	}
	if tx >= m.lastTx {
		upMbps = float64(tx-m.lastTx) * 8 / 1e6 / dt
	}
	m.lastRx, m.lastTx, m.lastAt = rx, tx, now
	m.lastDown, m.lastUp = downMbps, upMbps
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
			if c > maxT && c < 105 {
				maxT = c
			}
		}
	}
	return maxT
}

func readMemStats() (tot, used, zram, swapTot uint64) {
	b, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0, 0, 0, 0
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
			swapTot = kb / 1024
		}
	}
	// Sum active zram swap devices separately from plain disk swap partitions!
	if sw, err := os.ReadFile("/proc/swaps"); err == nil {
		for _, ln := range strings.Split(string(sw), "\n")[1:] {
			f := strings.Fields(ln)
			if len(f) >= 3 && strings.Contains(f[0], "/zram") {
				kb, _ := strconv.ParseUint(f[2], 10, 64)
				zram += kb / 1024
			}
		}
	}
	if zram == 0 {
		if zb := readUintFile("/sys/block/zram0/disksize"); zb > 0 {
			zram = zb / (1024 * 1024)
		}
	}
	if tot >= avail {
		used = tot - avail
	}
	return tot, used, zram, swapTot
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
	if defIF, _ := defaultRouteInfo(); defIF != "" && !isVirtualNIC(defIF) {
		if ifc, err := net.InterfaceByName(defIF); err == nil {
			if addrs, aerr := ifc.Addrs(); aerr == nil {
				for _, a := range addrs {
					if ipn, ok := a.(*net.IPNet); ok && ipn.IP.To4() != nil && !ipn.IP.IsLinkLocalUnicast() {
						return defIF, ipn.IP.String()
					}
				}
			}
		}
	}
	ifs, err := net.Interfaces()
	if err != nil {
		return "—", "Offline"
	}
	for _, i := range ifs {
		if i.Flags&net.FlagUp == 0 || i.Flags&net.FlagRunning == 0 || i.Flags&net.FlagLoopback != 0 {
			continue
		}
		if isVirtualNIC(i.Name) || strings.Contains(i.Name, ".") {
			continue
		}
		addrs, _ := i.Addrs()
		for _, a := range addrs {
			if ipn, ok := a.(*net.IPNet); ok && ipn.IP.To4() != nil && !ipn.IP.IsLinkLocalUnicast() {
				return i.Name, ipn.IP.String()
			}
		}
	}
	return "—", "Offline"
}

func readBatteryStats() (ac bool, pct int, health int) {
	pct, health = -1, -1
	hasMains := false
	var sumCap, batCount int64
	var sumFull, sumDesign int64
	dirs, _ := filepath.Glob("/sys/class/power_supply/*")
	for _, d := range dirs {
		typ := strings.ToLower(readTrimFile(filepath.Join(d, "type"), ""))
		n := filepath.Base(d)
		if typ == "mains" || strings.HasPrefix(n, "AC") || strings.HasPrefix(n, "ADP") {
			hasMains = true
			if readTrimFile(filepath.Join(d, "online"), "0") == "1" {
				ac = true
			}
		} else if typ == "battery" || strings.HasPrefix(n, "BAT") {
			if v, err := strconv.Atoi(readTrimFile(filepath.Join(d, "capacity"), "-1")); err == nil && v >= 0 {
				sumCap += int64(v)
				batCount++
			}
			ef, _ := strconv.ParseInt(readTrimFile(filepath.Join(d, "energy_full"), "0"), 10, 64)
			ed, _ := strconv.ParseInt(readTrimFile(filepath.Join(d, "energy_full_design"), "0"), 10, 64)
			if ef == 0 || ed == 0 {
				ef, _ = strconv.ParseInt(readTrimFile(filepath.Join(d, "charge_full"), "0"), 10, 64)
				ed, _ = strconv.ParseInt(readTrimFile(filepath.Join(d, "charge_full_design"), "0"), 10, 64)
			}
			if ef > 0 && ed > 0 {
				sumFull += ef
				sumDesign += ed
			}
		}
	}
	if !hasMains && batCount == 0 {
		ac = true // desktops/VMs with no power_supply entries are mains-powered
	}
	if batCount > 0 {
		pct = int(sumCap / batCount)
	}
	if sumDesign > 0 && sumFull > 0 {
		health = int(sumFull * 100 / sumDesign)
		if health > 100 {
			health = 100
		}
	}
	return ac, pct, health
}
