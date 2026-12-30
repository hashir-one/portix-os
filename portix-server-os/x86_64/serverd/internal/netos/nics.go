package netos

import (
	"bufio"
	"bytes"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"

	"github.com/hashir-one/portix-os/portix-server-os/x86_64/serverd/internal/store"
)

// NICCandidate describes one real physical network interface suitable for WAN/LAN assignment.
type NICCandidate struct {
	Name       string `json:"name"`
	IP         string `json:"ip"`
	CIDR       string `json:"cidr"`
	Gateway    string `json:"gateway"`
	MAC        string `json:"mac"`
	Up         bool   `json:"up"`
	Wireless   bool   `json:"wireless"`
	Speed      string `json:"speed"`
	Driver     string `json:"driver"`
	IsDefault  bool   `json:"is_default"`
	Role       string `json:"role"`
	SuggestedL string `json:"suggested_lan_cidr"`
	DHCPStart  string `json:"dhcp_start"`
	DHCPEnd    string `json:"dhcp_end"`
}

func isVirtualNIC(name string) bool {
	if name == "" || name == "lo" {
		return true
	}
	for _, pfx := range []string{"docker", "br-", "veth", "ifb", "virbr", "tun", "tap", "wg", "tailscale", "cni", "flannel"} {
		if strings.HasPrefix(name, pfx) {
			return true
		}
	}
	return false
}

// defaultRouteInfo parses /proc/net/route on Linux picking the active (RTF_UP) lowest-metric default route.
func defaultRouteInfo() (string, string) {
	if runtime.GOOS != "linux" {
		return "", ""
	}
	f, err := os.Open("/proc/net/route")
	if err != nil {
		return "", ""
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	_ = sc.Scan() // header
	bestIF, bestGW := "", ""
	bestMetric := int(^uint(0) >> 1)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 7 || fields[1] != "00000000" {
			continue
		}
		flags, ferr := strconv.ParseUint(fields[3], 16, 32)
		if ferr == nil && (flags&0x1) == 0 { // RTF_UP
			continue
		}
		metric, merr := strconv.Atoi(fields[6])
		if merr != nil {
			metric = 0
		}
		if metric >= bestMetric && bestIF != "" {
			continue
		}
		gw := ""
		gwHex := fields[2]
		if len(gwHex) == 8 && gwHex != "00000000" {
			var b [4]byte
			if _, err := fmt.Sscanf(gwHex, "%02x%02x%02x%02x", &b[3], &b[2], &b[1], &b[0]); err == nil {
				gw = net.IPv4(b[0], b[1], b[2], b[3]).String()
			}
		}
		bestIF = fields[0]
		bestGW = gw
		bestMetric = metric
	}
	return bestIF, bestGW
}

// DetectPhysicalNICs returns real physical NICs with live IP/CIDR/gateway and inferred DHCP ranges.
func DetectPhysicalNICs(wanIF, lanIF string, demo bool) []NICCandidate {
	if demo {
		return []NICCandidate{
			{
				Name: "ens33", IP: "192.168.1.2", CIDR: "192.168.1.2/24", Gateway: "192.168.1.1",
				MAC: "00:0c:29:4a:1f:02", Up: true, Wireless: false, Speed: "1000Mb/s", Driver: "e1000",
				IsDefault: true, Role: roleFor("ens33", wanIF, lanIF),
				SuggestedL: "192.168.1.2/24", DHCPStart: "192.168.1.100", DHCPEnd: "192.168.1.220",
			},
			{
				Name: "enx00e04c680123", IP: "", CIDR: "", Gateway: "",
				MAC: "00:e0:4c:68:01:23", Up: false, Wireless: false, Speed: "100Mb/s", Driver: "r8152",
				IsDefault: false, Role: roleFor("enx00e04c680123", wanIF, lanIF),
				SuggestedL: "192.168.50.1/24", DHCPStart: "192.168.50.100", DHCPEnd: "192.168.50.220",
			},
			{
				Name: "wlan0", IP: "192.168.43.88", CIDR: "192.168.43.88/24", Gateway: "192.168.43.1",
				MAC: "70:1a:04:9c:21:11", Up: true, Wireless: true, Speed: "54Mb/s", Driver: "rtl8192se",
				IsDefault: false, Role: roleFor("wlan0", wanIF, lanIF),
				SuggestedL: "192.168.43.88/24", DHCPStart: "192.168.43.100", DHCPEnd: "192.168.43.220",
			},
		}
	}
	defIF, defGW := defaultRouteInfo()
	ifaces, err := net.Interfaces()
	if err != nil {
		return []NICCandidate{}
	}
	out := make([]NICCandidate, 0, len(ifaces))
	for _, ifc := range ifaces {
		if isVirtualNIC(ifc.Name) || (ifc.Flags&net.FlagLoopback) != 0 || strings.Contains(ifc.Name, ".") || !IsSafeIFace(ifc.Name) {
			continue
		}
		ipStr, cidrStr := "", ""
		if addrs, err := ifc.Addrs(); err == nil {
			for _, a := range addrs {
				if ipn, ok := a.(*net.IPNet); ok && ipn.IP.To4() != nil {
					ipStr = ipn.IP.To4().String()
					ones, _ := ipn.Mask.Size()
					cidrStr = fmt.Sprintf("%s/%d", ipStr, ones)
					break
				}
			}
		}
		gw := ""
		if ifc.Name == defIF {
			gw = defGW
		}
		wireless := false
		speed := ""
		driver := ""
		if runtime.GOOS == "linux" {
			if _, err := os.Stat(filepath.Join("/sys/class/net", ifc.Name, "wireless")); err == nil {
				wireless = true
			}
			if b, err := os.ReadFile(filepath.Join("/sys/class/net", ifc.Name, "speed")); err == nil {
				s := strings.TrimSpace(string(b))
				if s != "" && s != "-1" {
					speed = s + "Mb/s"
				}
			}
			if dst, err := os.Readlink(filepath.Join("/sys/class/net", ifc.Name, "device/driver")); err == nil {
				driver = filepath.Base(dst)
			}
		}
		sugCIDR, dStart, dEnd := inferSubnet(ipStr, cidrStr, gw)
		out = append(out, NICCandidate{
			Name:       ifc.Name,
			IP:         ipStr,
			CIDR:       cidrStr,
			Gateway:    gw,
			MAC:        ifc.HardwareAddr.String(),
			Up:         (ifc.Flags & net.FlagUp) != 0,
			Wireless:   wireless,
			Speed:      speed,
			Driver:     driver,
			IsDefault:  ifc.Name == defIF,
			Role:       roleFor(ifc.Name, wanIF, lanIF),
			SuggestedL: sugCIDR,
			DHCPStart:  dStart,
			DHCPEnd:    dEnd,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].IsDefault != out[j].IsDefault {
			return out[i].IsDefault
		}
		if out[i].Up != out[j].Up {
			return out[i].Up
		}
		return out[i].Name < out[j].Name
	})
	return out
}

func roleFor(name, wanIF, lanIF string) string {
	switch {
	case name == wanIF && name == lanIF:
		return "WAN+LAN"
	case name == wanIF:
		return "WAN"
	case name == lanIF:
		return "LAN"
	default:
		return "UNUSED"
	}
}

func inferSubnet(ipStr, cidrStr, gw string) (sugCIDR, dhcpStart, dhcpEnd string) {
	calcPool := func(ipn *net.IPNet) (string, string) {
		ones, bits := ipn.Mask.Size()
		if bits != 32 || ones < 1 || ones >= 31 {
			return "", ""
		}
		net4 := ipn.IP.To4()
		if net4 == nil {
			return "", ""
		}
		size := uint64(1) << uint64(32-ones)
		startOff := uint64(100)
		endOff := uint64(220)
		if size <= 256 {
			if size >= 240 {
				startOff, endOff = 100, min(uint64(220), size-2)
			} else if size >= 16 {
				startOff, endOff = size/4, size-2
			} else {
				startOff, endOff = 2, size-2
			}
		}
		if startOff >= endOff || endOff >= size {
			return "", ""
		}
		addOff := func(base net.IP, off uint64) string {
			v := uint64(base[0])<<24 | uint64(base[1])<<16 | uint64(base[2])<<8 | uint64(base[3])
			v += off
			return net.IPv4(byte(v>>24), byte(v>>16), byte(v>>8), byte(v)).String()
		}
		return addOff(net4, startOff), addOff(net4, endOff)
	}
	if ipStr != "" {
		if ip := net.ParseIP(ipStr).To4(); ip != nil {
			sugCIDR = cidrStr
			if sugCIDR == "" {
				sugCIDR = fmt.Sprintf("%s/24", ipStr)
			}
			if _, ipn, err := net.ParseCIDR(sugCIDR); err == nil {
				s, e := calcPool(ipn)
				if s != "" && e != "" {
					return sugCIDR, s, e
				}
			}
			return sugCIDR, "", ""
		}
	}
	if gw != "" {
		if ip := net.ParseIP(gw).To4(); ip != nil {
			return fmt.Sprintf("%d.%d.%d.2/24", ip[0], ip[1], ip[2]),
				fmt.Sprintf("%d.%d.%d.100", ip[0], ip[1], ip[2]),
				fmt.Sprintf("%d.%d.%d.220", ip[0], ip[1], ip[2])
		}
	}
	return "192.168.50.1/24", "192.168.50.100", "192.168.50.220"
}

// ApplyInferredSubnet populates missing/mismatched IP/CIDR/DHCP values from the chosen LAN NIC.
func ApplyInferredSubnet(cfg *store.Config, demo bool) {
	nics := DetectPhysicalNICs(cfg.WANIFace, cfg.LANIFace, demo)
	for _, n := range nics {
		if n.Name != cfg.LANIFace {
			continue
		}
		if cfg.LANCIDR == "" || cfg.LANCIDR == "192.168.1.2/24" && n.CIDR != "" && !strings.HasPrefix(n.IP, "192.168.1.") {
			cfg.LANCIDR = n.SuggestedL
			if ip, _, err := net.ParseCIDR(n.SuggestedL); err == nil {
				cfg.LANIP = ip.String()
			}
			cfg.DHCPStart = n.DHCPStart
			cfg.DHCPEnd = n.DHCPEnd
			if n.Gateway != "" {
				cfg.UpstreamGW = n.Gateway
			}
		}
		return
	}
}

// ValidateModeConfig validates interface names, uniqueness in dual-nic-gw, CIDR, IPv4, gateway, lease, and DHCP bounds.
func ValidateModeConfig(cfg store.Config, demo bool) error {
	if cfg.Mode != "host" && cfg.Mode != "single-nic-gw" && cfg.Mode != "dual-nic-gw" {
		return fmt.Errorf("invalid gateway mode: %s", cfg.Mode)
	}
	if cfg.Mode == "host" {
		return nil
	}
	if !IsSafeIFace(cfg.WANIFace) {
		return fmt.Errorf("invalid WAN interface name: %q", cfg.WANIFace)
	}
	if !IsSafeIFace(cfg.LANIFace) {
		return fmt.Errorf("invalid LAN interface name: %q", cfg.LANIFace)
	}
	if cfg.Mode == "dual-nic-gw" && cfg.WANIFace == cfg.LANIFace {
		return fmt.Errorf("dual-NIC gateway requires different WAN and LAN interfaces (both are %s)", cfg.WANIFace)
	}
	if !demo {
		if _, err := net.InterfaceByName(cfg.WANIFace); err != nil {
			return fmt.Errorf("WAN interface %q does not exist on this system", cfg.WANIFace)
		}
		if _, err := net.InterfaceByName(cfg.LANIFace); err != nil {
			return fmt.Errorf("LAN interface %q does not exist on this system", cfg.LANIFace)
		}
	}
	if cfg.DHCPLease != "" && !IsSafeLease(cfg.DHCPLease) {
		return fmt.Errorf("invalid DHCP lease duration: %q", cfg.DHCPLease)
	}
	if cfg.UpstreamGW != "" {
		if gw := net.ParseIP(strings.TrimSpace(cfg.UpstreamGW)).To4(); gw == nil {
			return fmt.Errorf("invalid upstream gateway IPv4: %q", cfg.UpstreamGW)
		}
	}
	if cfg.LANCIDR != "" {
		ip, ipn, err := net.ParseCIDR(cfg.LANCIDR)
		if err != nil || ip.To4() == nil {
			return fmt.Errorf("invalid LAN IP/CIDR: %q (expected e.g. 192.168.1.2/24)", cfg.LANCIDR)
		}
		if cfg.LANIP != "" {
			if lip := net.ParseIP(cfg.LANIP).To4(); lip == nil || !ipn.Contains(lip) {
				return fmt.Errorf("LAN IP %q is outside LAN subnet %s", cfg.LANIP, ipn.String())
			}
		}
		var s4, e4 net.IP
		if cfg.DHCPStart != "" {
			s4 = net.ParseIP(cfg.DHCPStart).To4()
			if s4 == nil || !ipn.Contains(s4) {
				return fmt.Errorf("DHCP start %q is outside LAN subnet %s", cfg.DHCPStart, ipn.String())
			}
		}
		if cfg.DHCPEnd != "" {
			e4 = net.ParseIP(cfg.DHCPEnd).To4()
			if e4 == nil || !ipn.Contains(e4) {
				return fmt.Errorf("DHCP end %q is outside LAN subnet %s", cfg.DHCPEnd, ipn.String())
			}
		}
		if s4 != nil && e4 != nil && bytes.Compare(s4, e4) > 0 {
			return fmt.Errorf("DHCP start %s must be <= DHCP end %s", s4.String(), e4.String())
		}
	} else if cfg.DHCPStart != "" || cfg.DHCPEnd != "" {
		return fmt.Errorf("LAN IP/CIDR is required when configuring DHCP pool")
	}
	return nil
}

// AutoFixConfigNICs replaces stale default "eth0" entries with detected physical NICs without collapsing dual-NIC WAN==LAN.
func AutoFixConfigNICs(st *store.Store, demo bool) {
	if demo {
		return
	}
	cfg, err := st.GetConfig()
	if err != nil {
		return
	}
	nics := DetectPhysicalNICs(cfg.WANIFace, cfg.LANIFace, false)
	if len(nics) == 0 {
		return
	}
	changed := false
	if _, err := net.InterfaceByName(cfg.WANIFace); err != nil {
		cfg.WANIFace = nics[0].Name
		changed = true
	}
	if _, err := net.InterfaceByName(cfg.LANIFace); err != nil {
		pick := nics[0].Name
		if cfg.Mode == "dual-nic-gw" {
			for _, n := range nics {
				if n.Name != cfg.WANIFace {
					pick = n.Name
					break
				}
			}
		}
		cfg.LANIFace = pick
		changed = true
	}
	if cfg.Mode == "dual-nic-gw" && cfg.WANIFace == cfg.LANIFace {
		if len(nics) >= 2 {
			for _, n := range nics {
				if n.Name != cfg.WANIFace {
					cfg.LANIFace = n.Name
					changed = true
					break
				}
			}
		} else {
			cfg.Mode = "host"
			changed = true
		}
	}
	if changed {
		ApplyInferredSubnet(&cfg, false)
		_ = st.SaveConfig(cfg)
	}
}
