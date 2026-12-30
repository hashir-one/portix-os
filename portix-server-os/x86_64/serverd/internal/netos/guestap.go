package netos

import (
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/hashir-one/portix-os/portix-server-os/x86_64/serverd/internal/store"
)

type APCapability struct {
	Supported        bool   `json:"supported"`
	ConcurrentSTAAP  bool   `json:"concurrent_sta_ap"`
	Iface            string `json:"iface"`
	Driver           string `json:"driver"`
	Message          string `json:"message"`
}

// ParseIWListAP parses `iw list` output to detect AP mode & concurrent STA+AP support.
func ParseIWListAP(raw string) (supportsAP, supportsConcurrent bool) {
	inModes := false
	for _, ln := range strings.Split(raw, "\n") {
		trim := strings.TrimSpace(ln)
		if strings.HasPrefix(trim, "Supported interface modes:") {
			inModes = true
			continue
		}
		if inModes {
			if !strings.HasPrefix(trim, "*") {
				inModes = false
			} else if trim == "* AP" {
				supportsAP = true
			}
		}
		if strings.Contains(trim, "managed") && strings.Contains(trim, "AP") && strings.Contains(trim, "valid interface combinations") {
			supportsConcurrent = true
		}
		if strings.Contains(trim, "#{ managed }") && strings.Contains(trim, "AP") {
			supportsConcurrent = true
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
	out, err := exec.Command("iw", "list").CombinedOutput()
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
	ssid := strings.TrimSpace(gc.SSID)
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
`, gc.Iface, ssid, iso)
}

func RenderGuestDnsmasqConfig(gc store.GuestConfig) string {
	gw := gc.GatewayIP
	if gw == "" {
		gw = "192.168.77.1"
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
# OS captive-portal probes route straight to PortixOS portal (:8088)
address=/captive.apple.com/%s
address=/connectivitycheck.gstatic.com/%s
address=/connectivitycheck.android.com/%s
address=/www.msftconnecttest.com/%s
address=/nmcheck.gnome.org/%s
`, gc.Iface, prefix, prefix, gw, gw, gw, gw, gw, gw, gw)
}

// ApplyGuestAP starts or stops the isolated hostapd + guest dnsmasq instance safely.
func ApplyGuestAP(gc store.GuestConfig, demo bool) error {
	if demo {
		return nil
	}
	_ = exec.Command("pkill", "-f", "hostapd-guest.conf").Run()
	_ = exec.Command("pkill", "-f", "portix-guest.conf").Run()
	if !gc.Enabled || !safeIFaceRe.MatchString(gc.Iface) {
		return nil
	}
	_ = exec.Command("rfkill", "unblock", "wifi").Run()
	_ = exec.Command("nmcli", "device", "set", gc.Iface, "managed", "no").Run()
	_ = exec.Command("ip", "addr", "replace", gc.SubnetCIDR, "dev", gc.Iface).Run()
	_ = exec.Command("ip", "link", "set", gc.Iface, "up").Run()

	_ = os.MkdirAll("/etc/portix", 0750)
	_ = os.MkdirAll("/etc/dnsmasq.d", 0755)
	_ = os.MkdirAll("/var/lib/misc", 0755)

	hPath := "/etc/portix/hostapd-guest.conf"
	if err := os.WriteFile(hPath, []byte(RenderHostapdGuestConfig(gc)), 0640); err != nil {
		return err
	}
	dPath := "/etc/dnsmasq.d/portix-guest.conf"
	if err := os.WriteFile(dPath, []byte(RenderGuestDnsmasqConfig(gc)), 0644); err != nil {
		return err
	}
	if out, err := exec.Command("dnsmasq", "--test", "--conf-file="+dPath).CombinedOutput(); err != nil {
		return fmt.Errorf("guest dnsmasq invalid: %s", strings.TrimSpace(string(out)))
	}
	if out, err := exec.Command("hostapd", "-B", hPath).CombinedOutput(); err != nil {
		return fmt.Errorf("hostapd failed: %s", strings.TrimSpace(string(out)))
	}
	if out, err := exec.Command("dnsmasq", "--conf-file="+dPath).CombinedOutput(); err != nil {
		_ = exec.Command("pkill", "-f", "hostapd-guest.conf").Run()
		return fmt.Errorf("guest dnsmasq failed: %s", strings.TrimSpace(string(out)))
	}
	return nil
}
