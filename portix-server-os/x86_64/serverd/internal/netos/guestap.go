package netos

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"

	"github.com/hashir-one/portix-os/portix-server-os/x86_64/serverd/internal/store"
)

const (
	guestHostapdPID = "/run/hostapd-portix-guest.pid"
	guestDnsmasqPID = "/run/dnsmasq-portix-guest.pid"
)

type APCapability struct {
	Supported        bool   `json:"supported"`
	ConcurrentSTAAP  bool   `json:"concurrent_sta_ap"`
	Iface            string `json:"iface"`
	Driver           string `json:"driver"`
	Message          string `json:"message"`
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
					// Confirm total >= 2 (not a mutually exclusive total <= 1 combo)
					if idx := strings.Index(trim, "total <="); idx >= 0 {
						rest := strings.TrimSpace(trim[idx+len("total <="):])
						tok := strings.TrimRight(strings.Fields(rest)[0], ",")
						if n, err := strconv.Atoi(tok); err == nil && n >= 2 {
							supportsConcurrent = true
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
		out, err = exec.Command("iw", "list").CombinedOutput()
	}
	if err != nil {
		capInfo.Message = "Could not query iw list — check wireless driver."
		return capInfo
	}
	apOK, concOK := ParseIWListAP(string(out))
	capInfo.Supported = apOK
	capInfo.ConcurrentSTAAP = concOK
	switch {
	case !apOK:
		capInfo.Message = fmt.Sprintf("%s does not advertise AP mode in iw list. Plug in a USB Wi-Fi adapter supporting AP mode (e.g. mt7601u / rt2800usb).", wifi.Iface)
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
auth_algs=1
wmm_enabled=1
ignore_broadcast_ssid=0
ap_isolate=%s
`, iface, ssid, iso)
}

func RenderGuestDnsmasqConfig(gc store.GuestConfig) string {
	iface := gc.Iface
	if !IsSafeIFace(iface) {
		iface = "wlan0"
	}
	gwIP := net.ParseIP(strings.TrimSpace(gc.GatewayIP)).To4()
	gw := "192.168.77.1"
	if gwIP != nil {
		gw = gwIP.String()
	}
	prefix := "192.168.77"
	if p := strings.Split(gw, "."); len(p) == 4 {
		prefix = strings.Join(p[:3], ".")
	}
	return fmt.Sprintf(`# Managed by PortixOS Server (Guest AP DHCP + Captive Portal probe DNS)
no-resolv
bind-dynamic
interface=%s
except-interface=lo
dhcp-range=%s.100,%s.220,255.255.255.0,1h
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
`, iface, prefix, prefix, gw, gw, gw, gw, gw, gw, gw)
}

func releaseGuestIface(iface string) {
	if !IsSafeIFace(iface) {
		return
	}
	_ = exec.Command("ip", "addr", "flush", "dev", iface).Run()
	_ = exec.Command("nmcli", "device", "set", iface, "managed", "yes").Run()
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

// ApplyGuestAP starts or stops the isolated hostapd + guest dnsmasq instance safely using PID files.
func ApplyGuestAP(gc store.GuestConfig, demo bool) error {
	if demo {
		return nil
	}
	hPath := "/etc/portix/hostapd-guest.conf"
	prevIface := readPreviousGuestIface(hPath)
	killPIDFile(guestHostapdPID)
	killPIDFile(guestDnsmasqPID)
	if !gc.Enabled {
		if prevIface != "" {
			releaseGuestIface(prevIface)
		}
		if IsSafeIFace(gc.Iface) && gc.Iface != prevIface {
			releaseGuestIface(gc.Iface)
		}
		return nil
	}
	if !IsSafeIFace(gc.Iface) {
		return fmt.Errorf("invalid Guest Wi-Fi interface: %q", gc.Iface)
	}
	if ip, _, err := net.ParseCIDR(strings.TrimSpace(gc.SubnetCIDR)); err != nil || ip.To4() == nil {
		return fmt.Errorf("invalid Guest subnet CIDR: %q", gc.SubnetCIDR)
	}
	if prevIface != "" && prevIface != gc.Iface {
		releaseGuestIface(prevIface)
	}
	_ = exec.Command("rfkill", "unblock", "wifi").Run()
	_ = exec.Command("nmcli", "device", "set", gc.Iface, "managed", "no").Run()
	if out, err := exec.Command("ip", "addr", "replace", strings.TrimSpace(gc.SubnetCIDR), "dev", gc.Iface).CombinedOutput(); err != nil {
		releaseGuestIface(gc.Iface)
		return fmt.Errorf("guest ip assign failed: %s", strings.TrimSpace(string(out)))
	}
	_ = exec.Command("ip", "link", "set", gc.Iface, "up").Run()

	_ = os.MkdirAll("/etc/portix", 0750)
	_ = os.MkdirAll("/etc/dnsmasq.d", 0755)
	_ = os.MkdirAll("/var/lib/misc", 0755)

	if err := os.WriteFile(hPath, []byte(RenderHostapdGuestConfig(gc)), 0640); err != nil {
		releaseGuestIface(gc.Iface)
		return err
	}
	dPath := "/etc/dnsmasq.d/portix-guest.conf"
	if err := os.WriteFile(dPath, []byte(RenderGuestDnsmasqConfig(gc)), 0644); err != nil {
		releaseGuestIface(gc.Iface)
		return err
	}
	if out, err := exec.Command("dnsmasq", "--test", "--conf-file="+dPath).CombinedOutput(); err != nil {
		releaseGuestIface(gc.Iface)
		return fmt.Errorf("guest dnsmasq invalid: %s", strings.TrimSpace(string(out)))
	}
	if out, err := exec.Command("hostapd", "-B", "-P", guestHostapdPID, hPath).CombinedOutput(); err != nil {
		releaseGuestIface(gc.Iface)
		return fmt.Errorf("hostapd failed: %s", strings.TrimSpace(string(out)))
	}
	if out, err := exec.Command("dnsmasq", "--pid-file="+guestDnsmasqPID, "--conf-file="+dPath).CombinedOutput(); err != nil {
		killPIDFile(guestHostapdPID)
		releaseGuestIface(gc.Iface)
		return fmt.Errorf("guest dnsmasq failed: %s", strings.TrimSpace(string(out)))
	}
	return nil
}
