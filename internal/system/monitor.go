package system

import (
	"fmt"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/Muhammedhashirm009/portix/internal/androidlab"
	"github.com/Muhammedhashirm009/portix/internal/config"
	"github.com/Muhammedhashirm009/portix/internal/svc"
	"github.com/shirou/gopsutil/v3/cpu"
	"github.com/shirou/gopsutil/v3/disk"
	"github.com/shirou/gopsutil/v3/host"
	"github.com/shirou/gopsutil/v3/load"
	"github.com/shirou/gopsutil/v3/mem"
	"github.com/shirou/gopsutil/v3/net"
)

var (
	cpuCacheMu    sync.Mutex
	cpuCachePer   []float64
	cpuCacheTotal float64
	cpuCacheAt    time.Time
)

func getCachedCPUPercent() ([]float64, float64) {
	cpuCacheMu.Lock()
	defer cpuCacheMu.Unlock()
	if time.Since(cpuCacheAt) < 2*time.Second && cpuCacheAt != (time.Time{}) {
		return cpuCachePer, cpuCacheTotal
	}
	// Non-blocking delta sample (interval=0) so dashboard stats stay sub-10ms.
	per, err := cpu.Percent(0, true)
	if err == nil && len(per) > 0 {
		total := 0.0
		for _, p := range per {
			total += p
		}
		cpuCachePer = per
		cpuCacheTotal = total / float64(len(per))
		cpuCacheAt = time.Now()
	}
	return cpuCachePer, cpuCacheTotal
}

// SystemStats holds complete system information
type SystemStats struct {
	Hostname     string       `json:"hostname"`
	OS           string       `json:"os"`
	OSPrettyName string       `json:"os_pretty_name,omitempty"`
	OSCodename   string       `json:"os_codename,omitempty"`
	OSVersion    string       `json:"os_version,omitempty"`
	OSVariant    string       `json:"os_variant,omitempty"`
	Platform     string       `json:"platform"`
	Kernel      string       `json:"kernel"`
	Uptime      string       `json:"uptime"`
	UptimeSec   uint64       `json:"uptime_sec"`
	CPU         CPUStats     `json:"cpu"`
	Memory      MemoryStats  `json:"memory"`
	Disk        []DiskStats  `json:"disk"`
	Network      NetworkStats `json:"network"`
	LoadAverage  LoadStats    `json:"load_average"`
	LoadNote     string       `json:"load_note,omitempty"`
	BatteryLevel int          `json:"battery_level,omitempty"`
	BatteryTempC float64      `json:"battery_temp_c,omitempty"`
	Charging     bool         `json:"charging,omitempty"`
	PluggedType  string       `json:"plugged_type,omitempty"`
	WifiIP       string       `json:"wifi_ip,omitempty"`
	IsAndroid    bool         `json:"is_android,omitempty"`
}

// CPUStats holds CPU information
type CPUStats struct {
	Model       string    `json:"model"`
	Cores       int       `json:"cores"`
	Threads     int       `json:"threads"`
	UsagePerCPU []float64 `json:"usage_per_cpu"`
	UsageTotal  float64   `json:"usage_total"`
	UsageSource string    `json:"usage_source,omitempty"` // "proc" | "cpufreq"
}

// MemoryStats holds RAM information
type MemoryStats struct {
	Total       uint64  `json:"total"`
	Used        uint64  `json:"used"`
	Free        uint64  `json:"free"`
	Cached      uint64  `json:"cached"`
	UsedPercent float64 `json:"used_percent"`
	SwapTotal   uint64  `json:"swap_total"`
	SwapUsed    uint64  `json:"swap_used"`
}

// DiskStats holds disk partition information
type DiskStats struct {
	Device      string  `json:"device"`
	Mountpoint  string  `json:"mountpoint"`
	Fstype      string  `json:"fstype"`
	Total       uint64  `json:"total"`
	Used        uint64  `json:"used"`
	Free        uint64  `json:"free"`
	UsedPercent float64 `json:"used_percent"`
}

// NetworkStats holds network I/O information
type NetworkStats struct {
	BytesSent   uint64 `json:"bytes_sent"`
	BytesRecv   uint64 `json:"bytes_recv"`
	PacketsSent uint64 `json:"packets_sent"`
	PacketsRecv uint64 `json:"packets_recv"`
}

// LoadStats holds system load averages
type LoadStats struct {
	Load1  float64 `json:"load1"`
	Load5  float64 `json:"load5"`
	Load15 float64 `json:"load15"`
}

// GetSystemStats collects all system statistics
func GetSystemStats() (*SystemStats, error) {
	stats := &SystemStats{}

	// Host info
	hostInfo, err := host.Info()
	if err == nil {
		stats.Hostname = hostInfo.Hostname
		stats.OS = hostInfo.OS
		stats.Platform = fmt.Sprintf("%s %s", hostInfo.Platform, hostInfo.PlatformVersion)
		stats.Kernel = hostInfo.KernelVersion
		stats.UptimeSec = hostInfo.Uptime
		stats.Uptime = formatUptime(hostInfo.Uptime)
	}
	if pretty, codename, ver, variant := readPortixOSRelease("/etc/portixos-release"); pretty != "" || ver != "" {
		stats.OSPrettyName = pretty
		stats.OSCodename = codename
		stats.OSVersion = ver
		stats.OSVariant = variant
		if pretty != "" {
			stats.Platform = pretty
		}
	}

	// CPU info
	cpuInfo, err := cpu.Info()
	if err == nil && len(cpuInfo) > 0 {
		stats.CPU.Model = cpuInfo[0].ModelName
		stats.CPU.Cores = int(cpuInfo[0].Cores)
	}
	stats.CPU.Threads = runtime.NumCPU()

	cpuPercent, cpuTotal := getCachedCPUPercent()
	stats.CPU.UsagePerCPU = cpuPercent
	stats.CPU.UsageTotal = cpuTotal

	// Memory info
	memInfo, err := mem.VirtualMemory()
	if err == nil {
		stats.Memory.Total = memInfo.Total
		stats.Memory.Used = memInfo.Used
		stats.Memory.Free = memInfo.Free
		stats.Memory.Cached = memInfo.Cached
		stats.Memory.UsedPercent = memInfo.UsedPercent
	}

	swapInfo, err := mem.SwapMemory()
	if err == nil {
		stats.Memory.SwapTotal = swapInfo.Total
		stats.Memory.SwapUsed = swapInfo.Used
	}

	// Disk info
	partitions, err := disk.Partitions(false)
	if err == nil {
		for _, p := range partitions {
			usage, err := disk.Usage(p.Mountpoint)
			if err != nil {
				continue
			}
			stats.Disk = append(stats.Disk, DiskStats{
				Device:      p.Device,
				Mountpoint:  p.Mountpoint,
				Fstype:      p.Fstype,
				Total:       usage.Total,
				Used:        usage.Used,
				Free:        usage.Free,
				UsedPercent: usage.UsedPercent,
			})
		}
	}

	// Network info
	netIO, err := net.IOCounters(false)
	if err == nil && len(netIO) > 0 {
		stats.Network.BytesSent = netIO[0].BytesSent
		stats.Network.BytesRecv = netIO[0].BytesRecv
		stats.Network.PacketsSent = netIO[0].PacketsSent
		stats.Network.PacketsRecv = netIO[0].PacketsRecv
	}

	// Load average
	loadAvg, err := load.Avg()
	if err == nil {
		stats.LoadAverage.Load1 = loadAvg.Load1
		stats.LoadAverage.Load5 = loadAvg.Load5
		stats.LoadAverage.Load15 = loadAvg.Load15
	}

	// Enrich Android hosts via native TelemetryBridge (SELinux blocks /proc/stat, /proc/net/dev, /etc/os-release, and / mount list)
	if config.Get().Mode == config.ModeAndroid {
		stats.IsAndroid = true
		if t, err := androidlab.GetTelemetry(); err == nil && t != nil {
			if t.Model != "" {
				stats.Hostname = t.Model
			}
			stats.OS = "android"
			if t.OSLabel != "" {
				stats.Platform = t.OSLabel
			} else if t.AndroidVersion != "" {
				stats.Platform = "Android " + t.AndroidVersion
			}
			if t.Hardware != "" && t.CPUSummary != "" {
				stats.CPU.Model = t.Hardware + " • " + t.CPUSummary
			} else if t.CPUSummary != "" {
				stats.CPU.Model = t.CPUSummary
			} else if t.Hardware != "" {
				stats.CPU.Model = t.Hardware
			}
			if stats.CPU.UsageTotal == 0 && t.CPUCurPct > 0 {
				stats.CPU.UsageTotal = t.CPUCurPct
				stats.CPU.UsageSource = "cpufreq"
			} else if stats.CPU.UsageTotal > 0 {
				stats.CPU.UsageSource = "proc"
			}
			if stats.Memory.Total == 0 && t.TotalRAMBytes > 0 {
				used := uint64(0)
				if t.TotalRAMBytes > t.AvailRAMBytes {
					used = t.TotalRAMBytes - t.AvailRAMBytes
				}
				stats.Memory.Total = t.TotalRAMBytes
				stats.Memory.Free = t.AvailRAMBytes
				stats.Memory.Used = used
				stats.Memory.UsedPercent = float64(used) / float64(t.TotalRAMBytes) * 100
			}
			if len(stats.Disk) == 0 && t.TotalStorageBytes > 0 {
				used := uint64(0)
				if t.TotalStorageBytes > t.AvailStorageBytes {
					used = t.TotalStorageBytes - t.AvailStorageBytes
				}
				stats.Disk = []DiskStats{{
					Device:      "/data",
					Mountpoint:  "/",
					Fstype:      "ext4/f2fs",
					Total:       t.TotalStorageBytes,
					Used:        used,
					Free:        t.AvailStorageBytes,
					UsedPercent: float64(used) / float64(t.TotalStorageBytes) * 100,
				}}
			}
			if stats.Network.BytesSent == 0 && stats.Network.BytesRecv == 0 && (t.TxBytes > 0 || t.RxBytes > 0) {
				stats.Network.BytesSent = t.TxBytes
				stats.Network.BytesRecv = t.RxBytes
			}
			stats.BatteryLevel = t.BatteryLevel
			stats.BatteryTempC = t.BatteryTempC
			stats.Charging = t.Charging
			stats.PluggedType = t.PluggedType
			stats.WifiIP = t.WifiIP
		}
		if stats.CPU.Threads > 0 && stats.LoadAverage.Load1 > float64(stats.CPU.Threads)*2 {
			stats.LoadNote = "incl. vendor D-state threads"
		}
	}

	return stats, nil
}

func readPortixOSRelease(path string) (prettyName, codename, version, variant string) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", "", "", ""
	}
	for _, raw := range strings.Split(strings.ReplaceAll(string(b), "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		kv := strings.SplitN(line, "=", 2)
		if len(kv) != 2 {
			continue
		}
		k := strings.TrimSpace(kv[0])
		v := strings.TrimSpace(kv[1])
		if len(v) >= 2 && ((v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'')) {
			v = v[1 : len(v)-1]
		}
		v = strings.ReplaceAll(v, `\"`, `"`)
		switch k {
		case "PRETTY_NAME":
			prettyName = v
		case "CODENAME":
			codename = v
		case "VERSION":
			version = v
		case "VARIANT":
			variant = v
		}
	}
	return prettyName, codename, version, variant
}

func formatUptime(sec uint64) string {
	days := sec / 86400
	hours := (sec % 86400) / 3600
	mins := (sec % 3600) / 60
	if days > 0 {
		return fmt.Sprintf("%dd %dh %dm", days, hours, mins)
	}
	return fmt.Sprintf("%dh %dm", hours, mins)
}

// ServiceInfo represents a system service
type ServiceInfo struct {
	Name    string `json:"name"`
	Status  string `json:"status"`
	Running bool   `json:"running"`
	Enabled bool   `json:"enabled"`
}

// GetServiceStatus checks the status of a managed service via the active ServiceManager.
func GetServiceStatus(name string) (*ServiceInfo, error) {
	mgr := svc.Default()
	running, status := mgr.IsActive(name)
	return &ServiceInfo{
		Name:    name,
		Status:  status,
		Running: running,
		Enabled: mgr.IsEnabled(name),
	}, nil
}

// allowedServices is the whitelist of services that can be controlled
var allowedServices = map[string]bool{
	"nginx": true, "mariadb": true, "mysql": true, "docker": true,
	"portix": true, "portix-panel-tunnel": true, "portix-apps-tunnel": true,
	"php-fpm83": true, "php-fpm84": true, "php8.3-fpm": true, "php8.4-fpm": true,
}

// allowedActions is the whitelist of service actions
var allowedActions = map[string]bool{
	"start": true, "stop": true, "restart": true, "reload": true,
}

// ControlService starts, stops, restarts, or reloads a managed service.
func ControlService(name, action string) error {
	if !allowedServices[name] {
		return fmt.Errorf("service %q is not allowed", name)
	}
	if !allowedActions[action] {
		return fmt.Errorf("action %q is not allowed", action)
	}

	mgr := svc.Default()
	switch action {
	case "start":
		return mgr.Start(name)
	case "stop":
		return mgr.Stop(name)
	case "restart":
		return mgr.Restart(name)
	case "reload":
		return mgr.Reload(name)
	default:
		return fmt.Errorf("action %q is not allowed", action)
	}
}

// GetAllServicesStatus gets status of all managed services
func GetAllServicesStatus() []ServiceInfo {
	var services []string
	if config.Get().Mode == config.ModeAndroid {
		services = []string{
			"portix-panel-tunnel",
			"portix-apps-tunnel",
		}
	} else if _, err := os.Stat("/sbin/openrc-run"); err == nil {
		// On Alpine/PortixOS OpenRC hosts, only probe init scripts that actually exist
		// so missing services (e.g. php7.4-fpm, redis-server) never spam /var/log/messages.
		candidates := []string{
			"nginx", "mariadb", "docker", "portix",
			"portix-panel-tunnel", "portix-apps-tunnel",
			"php-fpm83", "php-fpm84", "redis", "redis-server", "chronyd", "sshd", "fail2ban",
		}
		for _, c := range candidates {
			if _, serr := os.Stat("/etc/init.d/" + c); serr == nil {
				services = append(services, c)
			}
		}
	} else {
		services = []string{
			"nginx",
			"mysql", "mariadb",
			"docker",
			"portix",
			"portix-panel-tunnel",
			"portix-apps-tunnel",
			"php8.2-fpm", "php8.1-fpm", "php8.0-fpm", "php7.4-fpm",
			"redis-server",
		}
	}

	result := make([]ServiceInfo, 0, len(services))
	if config.Get().Mode == config.ModeAndroid {
		result = append(result, ServiceInfo{Name: "portix", Status: "active", Running: true, Enabled: true})
	}
	for _, s := range services {
		info, err := GetServiceStatus(s)
		if err == nil {
			result = append(result, *info)
		}
	}
	return result
}
