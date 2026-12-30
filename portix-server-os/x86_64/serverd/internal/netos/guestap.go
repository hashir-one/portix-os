package netos

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/hashir-one/portix-os/portix-server-os/x86_64/serverd/internal/store"
)

const (
	guestHostapdPID   = "/run/hostapd-portix-guest.pid"
	guestDnsmasqPID   = "/run/dnsmasq-portix-guest.pid"
	guestHostapdConf  = "/etc/portix/hostapd-guest.conf"
	guestDnsmasqConf  = "/etc/portix/dnsmasq-guest.conf"
	legacyGuestDConf  = "/etc/dnsmasq.d/portix-guest.conf"
)

type APCapability struct {
	Supported       bool   `json:"supported"`
	ConcurrentSTAAP bool   `json:"concurrent_sta_ap"`
	Iface           string `json:"iface"`
	Driver          string `json:"driver"`
	Message         string `json:"message"`
}

// ParseIWListAP parses `iw list` or `iw phy <phyN> info` output to detect AP mode & concurrent STA+AP support.
func ParseIWListAP(raw string) (supportsAP, supportsConcurrent bool) {
	inModes := false
	inCombos := false
	for _, ln := range strings.Split(raw, "\n") {
		trim := strings.TrimSpace(ln)
		if strings.HasPrefix(trim, "Supported interface modes:") {
			inModes = true
			inCombos = false
			continue
		}
		if strings.HasPrefix(trim, "valid interface combinations:") {
			inCombos = true
			inModes = false
			continue
		}
		if inModes {
			if !strings.HasPrefix(trim, "*") {
				inModes = false
			} else if trim == "* AP" {
				supportsAP = true
			}
		}
		if inCombos {
			if strings.HasPrefix(trim, "*") {
				if strings.Contains(trim, "managed") && strings.Contains(trim, "AP") {
					if idx := strings.Index(trim, "total <="); idx >= 0 {
						rest := strings.TrimSpace(trim[idx+len("total <="):])
						fields := strings.Fields(rest)
						if len(fields) > 0 {
							tok := strings.TrimRight(fields[0], ",")
							if n, err := strconv.Atoi(tok); err == nil && n >= 2 {
								supportsConcurrent = true
							}
						}
					} else {
						supportsConcurrent = true
					}
				}
			} else if trim != "" && !strings.HasPrefix(trim, "#") {
				inCombos = false
			}
		}
	}
	return supportsAP, supportsConcurrent
}

func DetectAPCapability(demo bool) APCapability {
	if demo {
		return APCapability{
			Supported:       true,
			ConcurrentSTAAP: false,
			Iface:           "wlan0",
			Driver:          "rtl8192se",
			Message:         "AP mode supported on wlan0 (single-mode). Use Ethernet for internet + wlan0 for Portix-Guest, or add an AP-capable USB Wi-Fi dongle.",
		}
	}
	wifi := WifiStatus(false, false)
	capInfo := APCapability{Iface: wifi.Iface, Driver: wifi.Driver}
	if wifi.Iface == "" {
		capInfo.Message = "No Wi-Fi adapter detected. Plug in an AP-capable USB Wi-Fi dongle to broadcast Portix-Guest."
		return capInfo
	}
	var out []byte
	var err error
	if IsSafeIFace(wifi.Iface) {
		if info, ierr := exec.Command("iw", "dev", wifi.Iface, "info").Output(); ierr == nil {
			for _, ln := range strings.Split(string(info), "\n") {
				f := strings.Fields(ln)
				if len(f) >= 2 && f[0] == "wiphy" {
					out, err = exec.Command("iw", "phy", "phy"+f[1], "info").CombinedOutput()
					break
				}
			}
		}
	}
	if len(out) == 0 {
		capInfo.Message = fmt.Sprintf("Could not query phy info for %s — check wireless driver.", wifi.Iface)
		return capInfo
	}
	if err != nil {
		capInfo.Message = "Could not query iw phy info — check wireless driver."
		return capInfo
	}
	apOK, concOK := ParseIWListAP(string(out))
	capInfo.Supported = apOK
	capInfo.ConcurrentSTAAP = concOK
	switch {
	case !apOK:
		capInfo.Message = fmt.Sprintf("%s does not advertise AP mode in iw info. Plug in a USB Wi-Fi adapter supporting AP mode (e.g. mt7601u / rt2800usb).", wifi.Iface)
	case concOK:
		capInfo.Message = fmt.Sprintf("%s supports AP and concurrent STA+AP mode!", wifi.Iface)
	default:
		capInfo.Message = fmt.Sprintf("%s supports AP mode (not concurrent STA+AP). Connect internet via Ethernet while broadcasting Portix-Guest.", wifi.Iface)
	}
	return capInfo
}

func RenderHostapdGuestConfig(gc store.GuestConfig) string {
	iso := "1"
	if !gc.IsolateClients {
		iso = "0"
	}
	iface := gc.Iface
	if !IsSafeIFace(iface) {
		iface = "wlan0"
	}
	ssid := SanitizeSSID(gc.SSID)
	if ssid == "" {
		ssid = "Portix-Guest"
	}
	return fmt.Sprintf(`# Managed by PortixOS Server (Guest Captive Portal AP)
interface=%s
driver=nl80211
ssid=%s
hw_mode=g
channel=6
ieee80211n=1
country_code=US
auth_algs=1
wmm_enabled=1
ignore_broadcast_ssid=0
ap_isolate=%s
ctrl_interface=/run/hostapd-guest
`, iface, ssid, iso)
}

// deriveGuestNetwork computes (gwIP, netmask, dhcpStart, dhcpEnd) from SubnetCIDR with safe fallbacks.
func deriveGuestNetwork(subnetCIDR, fallbackGW string) (gw, mask, dStart, dEnd string) {
	cidr := strings.TrimSpace(subnetCIDR)
	if ip, ipn, err := net.ParseCIDR(cidr); err == nil && ip.To4() != nil {
		ones, bits := ipn.Mask.Size()
		if bits == 32 && ones <= 30 {
			m := net.IP(ipn.Mask).String()
			ip4 := ip.To4()
			net4 := ipn.IP.To4()
			gwIP := ip4
			if gwIP.Equal(net4) {
				gwIP = make(net.IP, 4)
				copy(gwIP, net4)
				gwIP[3]++
			}
			_, start, end := inferSubnet(gwIP.String(), cidr, "")
			if start != "" && end != "" {
				return gwIP.String(), m, start, end
			}
		}
	}
	gwIP := net.ParseIP(strings.TrimSpace(fallbackGW)).To4()
	if gwIP == nil {
		gwIP = net.IPv4(192, 168, 77, 1)
	}
	p := strings.Split(gwIP.String(), ".")
	prefix := strings.Join(p[:3], ".")
	return gwIP.String(), "255.255.255.0", prefix + ".100", prefix + ".220"
}

func RenderGuestDnsmasqConfig(gc store.GuestConfig) string {
	iface := gc.Iface
	if !IsSafeIFace(iface) {
		iface = "wlan0"
	}
	gw, mask, dStart, dEnd := deriveGuestNetwork(gc.SubnetCIDR, gc.GatewayIP)
	return fmt.Sprintf(`# Managed by PortixOS Server (Guest AP DHCP + Captive Portal probe DNS)
no-resolv
bind-dynamic
interface=%s
except-interface=lo
dhcp-authoritative
bogus-priv
dhcp-range=%s,%s,%s,1h
dhcp-option=option:router,%s
dhcp-option=option:dns-server,%s
dhcp-leasefile=/var/lib/misc/dnsmasq-guest.leases
server=1.1.1.1
server=8.8.8.8
# OS captive-portal probes route straight to PortixOS portal (:8088 via nft port-80 redirect)
address=/captive.apple.com/%s
address=/connectivitycheck.gstatic.com/%s
address=/connectivitycheck.android.com/%s
address=/www.msftconnecttest.com/%s
address=/nmcheck.gnome.org/%s
`, iface, dStart, dEnd, mask, gw, gw, gw, gw, gw, gw, gw)
}

func releaseGuestIface(iface string) {
	if !IsSafeIFace(iface) {
		return
	}
	_ = exec.Command("ip", "addr", "flush", "dev", iface).Run()
	_ = exec.Command("nmcli", "device", "set", iface, "managed", "yes").Run()
}

func isWirelessIFace(iface string) bool {
	if runtime.GOOS != "linux" {
		return true
	}
	_, err := os.Stat(filepath.Join("/sys/class/net", iface, "wireless"))
	return err == nil
}

func readPreviousGuestIface(hPath string) string {
	raw, err := os.ReadFile(hPath)
	if err != nil {
		return ""
	}
	for _, ln := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(ln, "interface=") {
			cand := strings.TrimSpace(strings.TrimPrefix(ln, "interface="))
			if IsSafeIFace(cand) {
				return cand
			}
		}
	}
	return ""
}

// ValidateGuestTarget rejects invalid, non-wireless, or LAN/WAN-colliding guest AP interfaces/CIDRs.
func ValidateGuestTarget(gc store.GuestConfig, reservedIFaces ...string) error {
	if !gc.Enabled {
		return nil
	}
	if !IsSafeIFace(gc.Iface) {
		return fmt.Errorf("invalid Guest Wi-Fi interface: %q", gc.Iface)
	}
	for _, res := range reservedIFaces {
		if res != "" && gc.Iface == res {
			return fmt.Errorf("guest AP interface %q conflicts with active LAN/WAN interface", gc.Iface)
		}
	}
	if !isWirelessIFace(gc.Iface) {
		return fmt.Errorf("guest AP interface %q is not a wireless adapter", gc.Iface)
	}
	ip, ipn, err := net.ParseCIDR(strings.TrimSpace(gc.SubnetCIDR))
	if err != nil || ip.To4() == nil {
		return fmt.Errorf("invalid Guest subnet CIDR: %q", gc.SubnetCIDR)
	}
	ones, bits := ipn.Mask.Size()
	if bits != 32 || ones > 30 {
		return fmt.Errorf("guest subnet CIDR %q must be /30 or larger", gc.SubnetCIDR)
	}
	if gc.GatewayIP != "" {
		gw := net.ParseIP(strings.TrimSpace(gc.GatewayIP)).To4()
		if gw == nil || !ipn.Contains(gw) {
			return fmt.Errorf("guest gateway IP %q is outside subnet %s", gc.GatewayIP, ipn.String())
		}
	}
	return nil
}

// ApplyGuestAP validates inputs FIRST, then starts or stops the isolated hostapd + guest dnsmasq instance safely.
func ApplyGuestAP(gc store.GuestConfig, demo bool, reservedIFaces ...string) error {
	if demo {
		return nil
	}
	// Validate BEFORE killing any currently running working Guest AP!
	if gc.Enabled {
		if err := ValidateGuestTarget(gc, reservedIFaces...); err != nil {
			return err
		}
	}
	_ = os.Remove(legacyGuestDConf)
	prevIface := readPreviousGuestIface(guestHostapdConf)
	killPIDFile(guestHostapdPID, "hostapd", guestHostapdConf)
	killPIDFile(guestDnsmasqPID, "dnsmasq", guestDnsmasqConf)

	if !gc.Enabled {
		_ = os.Remove(guestHostapdConf)
		_ = os.Remove(guestDnsmasqConf)
		if prevIface != "" {
			releaseGuestIface(prevIface)
		}
		if IsSafeIFace(gc.Iface) && gc.Iface != prevIface {
			releaseGuestIface(gc.Iface)
		}
		return nil
	}
	if prevIface != "" && prevIface != gc.Iface {
		releaseGuestIface(prevIface)
	}
	_ = exec.Command("rfkill", "unblock", "wifi").Run()
	_ = exec.Command("nmcli", "device", "set", gc.Iface, "managed", "no").Run()
	time.Sleep(300 * time.Millisecond) // allow wpa_supplicant to release nl80211
	_ = exec.Command("ip", "addr", "flush", "dev", gc.Iface).Run()

	gw, _, _, _ := deriveGuestNetwork(gc.SubnetCIDR, gc.GatewayIP)
	_, ipn, _ := net.ParseCIDR(strings.TrimSpace(gc.SubnetCIDR))
	ones, _ := ipn.Mask.Size()
	if out, err := exec.Command("ip", "addr", "replace", fmt.Sprintf("%s/%d", gw, ones), "dev", gc.Iface).CombinedOutput(); err != nil {
		releaseGuestIface(gc.Iface)
		return fmt.Errorf("guest ip assign failed: %s", strings.TrimSpace(string(out)))
	}
	_ = exec.Command("ip", "link", "set", gc.Iface, "up").Run()

	_ = os.MkdirAll("/etc/portix", 0755)
	_ = os.MkdirAll("/var/lib/misc", 0755)

	hTmp := guestHostapdConf + ".tmp"
	dTmp := guestDnsmasqConf + ".tmp"
	if err := os.WriteFile(hTmp, []byte(RenderHostapdGuestConfig(gc)), 0640); err != nil {
		releaseGuestIface(gc.Iface)
		return err
	}
	if err := os.WriteFile(dTmp, []byte(RenderGuestDnsmasqConfig(gc)), 0644); err != nil {
		_ = os.Remove(hTmp)
		releaseGuestIface(gc.Iface)
		return err
	}
	if out, err := exec.Command("dnsmasq", "--test", "--conf-file="+dTmp).CombinedOutput(); err != nil {
		_ = os.Remove(hTmp)
		_ = os.Remove(dTmp)
		releaseGuestIface(gc.Iface)
		return fmt.Errorf("guest dnsmasq invalid: %s", strings.TrimSpace(string(out)))
	}
	if err := os.Rename(hTmp, guestHostapdConf); err != nil {
		_ = os.Remove(dTmp)
		releaseGuestIface(gc.Iface)
		return err
	}
	if err := os.Rename(dTmp, guestDnsmasqConf); err != nil {
		_ = os.Remove(guestHostapdConf)
		releaseGuestIface(gc.Iface)
		return err
	}
	if out, err := exec.Command("hostapd", "-B", "-P", guestHostapdPID, guestHostapdConf).CombinedOutput(); err != nil {
		_ = os.Remove(guestHostapdConf)
		_ = os.Remove(guestDnsmasqConf)
		releaseGuestIface(gc.Iface)
		return fmt.Errorf("hostapd failed: %s", strings.TrimSpace(string(out)))
	}
	if out, err := exec.Command("dnsmasq", "--pid-file="+guestDnsmasqPID, "--conf-file="+guestDnsmasqConf).CombinedOutput(); err != nil {
		killPIDFile(guestHostapdPID, "hostapd", guestHostapdConf)
		_ = os.Remove(guestHostapdConf)
		_ = os.Remove(guestDnsmasqConf)
		releaseGuestIface(gc.Iface)
		return fmt.Errorf("guest dnsmasq failed: %s", strings.TrimSpace(string(out)))
	}
	return nil
}
