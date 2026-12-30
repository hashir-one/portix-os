package netos

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"syscall"

	"github.com/hashir-one/portix-os/portix-server-os/x86_64/serverd/internal/store"
)

const serverDnsmasqPID = "/run/dnsmasq-portix-server.pid"

var safeDomainRe = regexp.MustCompile(`^[a-z0-9.-]{1,128}$`)

func killPIDFile(pidFile string) {
	b, err := os.ReadFile(pidFile)
	if err != nil {
		return
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || pid <= 1 {
		return
	}
	if p, err := os.FindProcess(pid); err == nil {
		_ = p.Signal(syscall.SIGTERM)
	}
	_ = os.Remove(pidFile)
}

// RenderDnsmasqConfig creates a safe, interface-bound dnsmasq config for Single/Dual-NIC GW modes.
func RenderDnsmasqConfig(b store.ConfigBundle) string {
	cfg := b.Config
	var sb strings.Builder
	sb.WriteString("# Managed by PortixOS Server (portixosd)\n")
	sb.WriteString("no-resolv\n")
	sb.WriteString("bind-dynamic\n")
	sb.WriteString("except-interface=lo\n")
	if IsSafeIFace(cfg.LANIFace) {
		fmt.Fprintf(&sb, "interface=%s\n", cfg.LANIFace)
	}
	sb.WriteString("dhcp-authoritative\n")
	sb.WriteString("domain=lan\n")
	sb.WriteString("local=/lan/\n")
	sb.WriteString("dhcp-leasefile=/var/lib/misc/dnsmasq.leases\n")
	for _, u := range cfg.DNSUpstream {
		if ip := net.ParseIP(strings.TrimSpace(u)); ip != nil {
			fmt.Fprintf(&sb, "server=%s\n", ip.String())
		}
	}
	if len(cfg.DNSUpstream) == 0 {
		sb.WriteString("server=1.1.1.1\nserver=8.8.8.8\n")
	}
	lease := strings.TrimSpace(cfg.DHCPLease)
	if !IsSafeLease(lease) {
		lease = "12h"
	}
	dStart := net.ParseIP(strings.TrimSpace(cfg.DHCPStart)).To4()
	dEnd := net.ParseIP(strings.TrimSpace(cfg.DHCPEnd)).To4()
	lanIP := net.ParseIP(strings.TrimSpace(cfg.LANIP)).To4()
	if dStart != nil && dEnd != nil {
		fmt.Fprintf(&sb, "dhcp-range=%s,%s,%s\n", dStart.String(), dEnd.String(), lease)
	}
	if lanIP != nil {
		fmt.Fprintf(&sb, "dhcp-option=option:router,%s\n", lanIP.String())
		fmt.Fprintf(&sb, "dhcp-option=option:dns-server,%s\n", lanIP.String())
	}

	// Static DHCP reservations pin MAC -> IP so rules cannot be bypassed by lease rotation!
	for _, d := range b.Devices {
		if !d.StaticIP {
			continue
		}
		mac, err := net.ParseMAC(d.MAC)
		ip := net.ParseIP(d.IP)
		if err != nil || ip == nil || ip.To4() == nil {
			continue
		}
		name := sanitizeHost(d.Name)
		if name != "" {
			fmt.Fprintf(&sb, "dhcp-host=%s,%s,%s\n", mac.String(), ip.String(), name)
		} else {
			fmt.Fprintf(&sb, "dhcp-host=%s,%s\n", mac.String(), ip.String())
		}
	}

	// Enabled secondary VLAN DHCP pools (validated + per-VLAN router & DNS!)
	for _, v := range b.VLANs {
		if !v.Enabled || v.ID <= 1 || v.ID > 4094 || !IsSafeIFace(v.Parent) {
			continue
		}
		vs := net.ParseIP(strings.TrimSpace(v.DHCPStart)).To4()
		ve := net.ParseIP(strings.TrimSpace(v.DHCPEnd)).To4()
		if vs == nil || ve == nil {
			continue
		}
		vIf := fmt.Sprintf("%s.%d", v.Parent, v.ID)
		fmt.Fprintf(&sb, "interface=%s\n", vIf)
		fmt.Fprintf(&sb, "dhcp-range=interface:%s,%s,%s,12h\n", vIf, vs.String(), ve.String())
		if vGW := vlanGatewayIP(v.CIDR); vGW != "" {
			fmt.Fprintf(&sb, "dhcp-option=interface:%s,option:router,%s\n", vIf, vGW)
			fmt.Fprintf(&sb, "dhcp-option=interface:%s,option:dns-server,%s\n", vIf, vGW)
		}
	}

	// Custom DNS filtering / ad-blocking (respects temporary Pause Adblock 10m timer!)
	if cfg.DNSAdblock && !IsAdblockPaused() {
		if _, err := os.Stat("/etc/portix/dns-blocklist.hosts"); err == nil {
			sb.WriteString("addn-hosts=/etc/portix/dns-blocklist.hosts\n")
		}
	}
	// One-tap App / Category Blocking & SafeSearch (direct ForceSafeSearch IPs require zero local cname targets!)
	for _, dom := range ExpandAppBlockDomains(b.Config.AppBlocks) {
		fmt.Fprintf(&sb, "address=/%s/0.0.0.0\n", dom)
	}
	if b.Config.SafeSearch {
		sb.WriteString("address=/www.google.com/216.239.38.120\n")
		sb.WriteString("address=/google.com/216.239.38.120\n")
		sb.WriteString("address=/www.youtube.com/216.239.38.120\n")
		sb.WriteString("address=/m.youtube.com/216.239.38.120\n")
		sb.WriteString("address=/www.bing.com/204.79.197.220\n")
	}
	for _, r := range b.DNSRules {
		if !r.Enabled || !safeDomainRe.MatchString(strings.ToLower(r.Domain)) {
			continue
		}
		if r.Action == "block" {
			fmt.Fprintf(&sb, "address=/%s/0.0.0.0\n", strings.ToLower(r.Domain))
		}
	}
	return sb.String()
}

func sanitizeHost(s string) string {
	var out strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' {
			out.WriteRune(r)
		} else if r == ' ' || r == '_' {
			out.WriteByte('-')
		}
	}
	return strings.Trim(out.String(), "-")
}

// ApplyDnsmasq validates, starts/reloads ONLY portix-server dnsmasq (never kills Guest AP dnsmasq!).
func ApplyDnsmasq(b store.ConfigBundle, demo bool) error {
	if demo {
		return nil
	}
	if b.Config.Mode == "host" {
		_ = exec.Command("systemctl", "stop", "dnsmasq").Run()
		killPIDFile(serverDnsmasqPID)
		return nil
	}
	_ = os.MkdirAll("/etc/dnsmasq.d", 0755)
	_ = os.MkdirAll("/var/lib/misc", 0755)
	confPath := "/etc/dnsmasq.d/portix-server.conf"
	tmpPath := confPath + ".tmp"
	if err := os.WriteFile(tmpPath, []byte(RenderDnsmasqConfig(b)), 0644); err != nil {
		return err
	}
	if testOut, err := exec.Command("dnsmasq", "--test", "--conf-file="+tmpPath).CombinedOutput(); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("dnsmasq config invalid: %s", strings.TrimSpace(string(testOut)))
	}
	if err := os.Rename(tmpPath, confPath); err != nil {
		return err
	}
	_ = exec.Command("systemctl", "stop", "dnsmasq").Run()
	killPIDFile(serverDnsmasqPID)
	out, err := exec.Command("dnsmasq", "--pid-file="+serverDnsmasqPID, "--conf-file="+confPath).CombinedOutput()
	if err != nil {
		return fmt.Errorf("dnsmasq failed: %s", strings.TrimSpace(string(out)))
	}
	return nil
}

func vlanGatewayIP(cidr string) string {
	ip, ipn, err := net.ParseCIDR(strings.TrimSpace(cidr))
	if err != nil || ip.To4() == nil {
		return ""
	}
	ip4 := ip.To4()
	netIP := ipn.IP.To4()
	if ip4.Equal(netIP) {
		gw := make(net.IP, 4)
		copy(gw, netIP)
		gw[3]++
		if ipn.Contains(gw) {
			return gw.String()
		}
		return ""
	}
	return ip4.String()
}

// ParseDnsmasqLeases reads active DHCP leases safely.
func ParseDnsmasqLeases(raw string) []store.Device {
	var out []store.Device
	for _, ln := range strings.Split(raw, "\n") {
		f := strings.Fields(ln)
		if len(f) < 4 {
			continue
		}
		hw, ok := isValidNonZeroMAC(f[1])
		ip := net.ParseIP(f[2]).To4()
		if !ok || ip == nil {
			continue
		}
		mac := strings.ToLower(hw.String())
		host := f[3]
		if host == "*" {
			host = ""
		}
		out = append(out, store.Device{
			MAC:      mac,
			Hostname: host,
			Name:     host,
			Vendor:   LookupVendor(mac),
			IP:       ip.String(),
			VLANID:   1,
			Online:   true,
		})
	}
	return out
}
