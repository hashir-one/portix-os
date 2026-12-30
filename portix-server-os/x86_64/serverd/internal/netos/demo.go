package netos

import (
	"time"

	"github.com/hashir-one/portix-os/portix-server-os/x86_64/serverd/internal/store"
)

func DemoHostMetrics(version string) HostMetrics {
	return HostMetrics{
		Hostname:      "toshiba-a505",
		BaseOS:        "Debian 12 (bookworm)",
		Kernel:        "6.1.0-28-amd64",
		Version:       version,
		Uptime:        "4d 11h",
		CPUModel:      "Intel Core 2 Duo T6600",
		CPUCores:      2,
		CPUPct:        16.4,
		CPUMHz:        2200,
		TempC:         47,
		MemTotalMB:    3960,
		MemUsedMB:     842,
		ZramMB:        1980,
		DiskTotalGB:   57.3,
		DiskUsedGB:    6.8,
		ACOnline:      true,
		BatteryPct:    96,
		BatteryHealth: 86,
		LidPolicy:     "server",
		PowerMode:        "balanced",
		ScreenBrightness: 75,
		PrimaryIP:        "192.168.1.2",
		PrimaryIFace:     "eth0",
		DownMbps:      42.8,
		UpMbps:        11.4,
		LatencyMs:     14.2,
		FirewallDrops: 1284,
		DailyTotalGB:  47.8,
	}
}

func DemoInterfaces() []IFaceStat {
	return []IFaceStat{
		{Name: "eth0", Role: "LAN", Up: true, IP: "192.168.1.2", MAC: "00:26:B6:44:1A:08", Speed: "100Mb/s", Duplex: "Full", Driver: "r8169", RxBytes: 18421004400, TxBytes: 6214002100},
		{Name: "eth1", Role: "WAN", Up: false, IP: "", MAC: "50:C7:BF:11:9A:02", Speed: "Not Connected", Duplex: "—", Driver: "r8152"},
		{Name: "wlan0", Role: "WIFI", Up: true, IP: "192.168.43.88", MAC: "70:1A:04:88:2B:11", Speed: "Standby Failover", Duplex: "Half", Driver: "rtl8192se"},
		{Name: "docker0", Role: "BRIDGE", Up: true, IP: "172.17.0.1", MAC: "02:42:AC:11:00:01", Speed: "10000Mb/s", Duplex: "Full", Driver: "bridge"},
		{Name: "ifb0", Role: "SHAPING", Up: true, IP: "", MAC: "", Speed: "FQ-CoDel Virtual", Duplex: "Full", Driver: "ifb"},
	}
}

func DemoWifiOverview(failoverOn bool) WifiOverview {
	return WifiOverview{
		Iface:        "wlan0",
		Driver:       "rtl8192se",
		Connected:    "HomeFiber-2.4G",
		SignalPct:    82,
		InetFailover: failoverOn,
		Saved: []WifiProfile{
			{Name: "HomeFiber-2.4G", SSID: "HomeFiber-2.4G", Priority: 100, AutoConnect: true, Active: true, InRange: true, SignalPct: 82},
			{Name: "PhoneHotspot", SSID: "PhoneHotspot", Priority: 50, AutoConnect: true, Active: false, InRange: true, SignalPct: 68},
			{Name: "OfficeBackup", SSID: "OfficeBackup", Priority: 20, AutoConnect: false, Active: false, InRange: false, SignalPct: 0},
		},
		Nearby: []WifiScanNet{
			{SSID: "HomeFiber-2.4G", SignalPct: 82, Security: "WPA2", InUse: true, Saved: true},
			{SSID: "PhoneHotspot", SignalPct: 68, Security: "WPA2/WPA3", Saved: true},
			{SSID: "Neighbor-Net", SignalPct: 44, Security: "WPA2"},
		},
	}
}

func DemoServices() []ServiceStatus {
	return []ServiceStatus{
		{Name: "portixosd", Active: true, Enabled: true, Description: "Unified Server, Firewall & NetOS Daemon"},
		{Name: "portix-panel-tunnel", Active: true, Enabled: true, Description: "Cloudflare Tunnel (Admin Console)"},
		{Name: "portix-apps-tunnel", Active: true, Enabled: true, Description: "Cloudflare Tunnel (Hosted Apps)"},
		{Name: "NetworkManager", Active: true, Enabled: true, Description: "Multi-Wi-Fi Failover & Link Manager"},
		{Name: "docker", Active: true, Enabled: true, Description: "overlay2 Container Runtime"},
		{Name: "nginx", Active: true, Enabled: true, Description: "HTTP/HTTPS Reverse Proxy & Sites"},
		{Name: "php8.2-fpm", Active: true, Enabled: true, Description: "PHP 8.2 FastCGI (Laravel Ready)"},
		{Name: "mariadb", Active: true, Enabled: true, Description: "Relational Database Engine"},
		{Name: "ssh", Active: true, Enabled: true, Description: "OpenSSH Remote Shell"},
		{Name: "fail2ban", Active: true, Enabled: true, Description: "SSH Intrusion Prevention"},
		{Name: "avahi-daemon", Active: true, Enabled: true, Description: "mDNS Discovery (portix.local)"},
		{Name: "chrony", Active: true, Enabled: true, Description: "NTP & RTC Clock Sync"},
		{Name: "acpid", Active: true, Enabled: true, Description: "Laptop Lid-Close Protection"},
	}
}

func DemoContainers() []ContainerItem {
	return []ContainerItem{
		{ID: "a1b2c3d4e5f6", Name: "uptime-kuma", Image: "louislam/uptime-kuma:1", Status: "Up 4 days", State: "running", Ports: "127.0.0.1:3001->3001/tcp"},
		{ID: "b2c3d4e5f6a1", Name: "redis-cache", Image: "redis:7-alpine", Status: "Up 4 days", State: "running", Ports: "127.0.0.1:6379->6379/tcp"},
		{ID: "c3d4e5f6a1b2", Name: "staging-api", Image: "portix/staging-api:latest", Status: "Exited (0) 2h ago", State: "exited", Ports: ""},
	}
}

func DemoDisks() []DiskInfo {
	return []DiskInfo{
		{Path: "/dev/sdb", Model: "SanDisk Ultra USB 3.0", SizeGB: 57.3, Transport: "USB", Smart: "BOOT", IsBoot: true},
		{Path: "/dev/sda", Model: "Toshiba MK5055GSX", SizeGB: 465.8, Transport: "SATA", Smart: "PASSED", IsBoot: false},
	}
}

// SeedDemoStore populates realistic clients & quotas when running with --demo.
func SeedDemoStore(st *store.Store) {
	if existing, _ := st.ListDevices(); len(existing) > 0 {
		return
	}
	now := time.Now()
	cfg, _ := st.GetConfig()
	cfg.Mode = "single-nic-gw"
	cfg.AdminMAC = "aa:bb:cc:12:34:56"
	_ = st.SaveConfig(cfg)

	devs := []struct {
		d  store.Device
		mb int64
	}{
		{store.Device{MAC: "aa:bb:cc:12:34:56", Name: "Hashir-MacBook", Vendor: "Apple", IP: "192.168.1.10", StaticIP: true, VLANID: 1, QoSTier: "high", DailyQuotaMB: 51200, MonthlyQuotaMB: 1024000, Trusted: true, IsAdmin: true, Online: true}, 6963},
		{store.Device{MAC: "44:12:99:ab:10:22", Name: "Living-Room-TV", Vendor: "Sony", IP: "192.168.1.105", StaticIP: true, VLANID: 20, DLMbps: 15, ULMbps: 5, BurstMbps: 20, QoSTier: "normal", DailyQuotaMB: 25600, MonthlyQuotaMB: 512000, QuotaAction: "throttle_1m", Schedule: "23:00-06:00", Trusted: true, Online: true}, 18636},
		{store.Device{MAC: "9c:2e:a1:77:01:44", Name: "Guest-Phone-02", Vendor: "Xiaomi", IP: "192.168.1.142", VLANID: 30, DLMbps: 5, ULMbps: 2, QoSTier: "low", DailyQuotaMB: 5120, MonthlyQuotaMB: 51200, QuotaAction: "throttle_1m", Trusted: true, Online: true}, 5120},
		{store.Device{MAC: "00:1b:44:11:3a:b7", Name: "Gaming-PC", Vendor: "Intel", IP: "192.168.1.22", StaticIP: true, VLANID: 1, DLMbps: 40, ULMbps: 20, QoSTier: "high", DailyQuotaMB: 102400, MonthlyQuotaMB: 2048000, Trusted: true, Online: true}, 12390},
		{store.Device{MAC: "24:6f:28:88:aa:10", Name: "Unknown-ESP32", Vendor: "Espressif", IP: "192.168.1.198", VLANID: 20, QoSTier: "low", DailyQuotaMB: 1024, Blocked: true, Trusted: false, Online: false}, 410},
		{store.Device{MAC: "f8:b1:56:44:21:90", Name: "Work-Laptop", Vendor: "Dell", IP: "192.168.1.35", StaticIP: true, VLANID: 1, DLMbps: 30, ULMbps: 15, QoSTier: "high", DailyQuotaMB: 40960, Trusted: true, Online: true}, 3276},
		{store.Device{MAC: "88:32:9b:61:c0:02", Name: "Kids-Tablet", Vendor: "Samsung", IP: "192.168.1.160", VLANID: 1, QoSTier: "normal", DailyQuotaMB: 3072, Schedule: "21:30-07:00", Trusted: true, Online: false}, 2150},
	}
	for _, item := range devs {
		_ = st.UpsertDevice(item.d)
		_ = st.AddQuotaBytes(item.d.MAC, item.mb*1024*1024*8/10, item.mb*1024*1024*2/10, now)
	}
	_ = st.SaveDNSRule(store.DNSRule{Domain: "doubleclick.net", Action: "block", Note: "Ad tracker", Enabled: true})
	_ = st.SaveDNSRule(store.DNSRule{Domain: "telemetry.smarttv.local", Action: "block", Note: "TV telemetry", Enabled: true})
	_ = st.SavePortForward(store.PortForward{Name: "WireGuard VPN", Proto: "udp", ExtPort: 51820, IntIP: "192.168.1.2", IntPort: 51820, Enabled: true})
	_ = st.AddAudit("DROP", "Rule #130 dropped Living-Room-TV (VLAN 20) -> 192.168.1.10:22")
	_ = st.AddAudit("LIMIT", "Daily quota 100% reached: Guest-Phone-02 — auto-throttled to 1 Mbps")
	_ = st.AddAudit("WIFI", "Multi-Wi-Fi standby armed: PhoneHotspot (priority 50)")
	_ = st.AddAudit("ALLOW", "Admin session authenticated from 192.168.1.10 (anti-lockout #100)")
	_, _ = st.SaveRevision("Single-NIC GW active (90/50 Mbps SQM)")
}
