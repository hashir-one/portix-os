package netos

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"regexp"
	"strings"

	"github.com/hashir-one/portix-os/portix-server-os/x86_64/serverd/internal/store"
)

var safeDomainRe = regexp.MustCompile(`^[a-z0-9.-]{1,128}$`)

// RenderDnsmasqConfig creates a safe, interface-bound dnsmasq config for Single/Dual-NIC GW modes.
func RenderDnsmasqConfig(b store.ConfigBundle) string {
	cfg := b.Config
	var sb strings.Builder
	sb.WriteString("# Managed by PortixOS Server (portixosd)\n")
	sb.WriteString("no-resolv\n")
	sb.WriteString("bind-dynamic\n")
	sb.WriteString("except-interface=lo\n")
	fmt.Fprintf(&sb, "interface=%s\n", cfg.LANIFace)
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
	lease := cfg.DHCPLease
	if lease == "" {
		lease = "12h"
	}
	fmt.Fprintf(&sb, "dhcp-range=%s,%s,%s\n", cfg.DHCPStart, cfg.DHCPEnd, lease)
	fmt.Fprintf(&sb, "dhcp-option=option:router,%s\n", cfg.LANIP)
	fmt.Fprintf(&sb, "dhcp-option=option:dns-server,%s\n", cfg.LANIP)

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

	// Enabled secondary VLAN DHCP pools
	for _, v := range b.VLANs {
		if v.Enabled && v.ID > 1 && v.DHCPStart != "" && v.DHCPEnd != "" {
			vIf := fmt.Sprintf("%s.%d", v.Parent, v.ID)
			fmt.Fprintf(&sb, "interface=%s\n", vIf)
			fmt.Fprintf(&sb, "dhcp-range=interface:%s,%s,%s,12h\n", vIf, v.DHCPStart, v.DHCPEnd)
		}
	}

	// Custom DNS filtering / ad-blocking (respects temporary Pause Adblock 10m timer!)
	if cfg.DNSAdblock && !IsAdblockPaused() {
		if _, err := os.Stat("/etc/portix/dns-blocklist.hosts"); err == nil {
			sb.WriteString("addn-hosts=/etc/portix/dns-blocklist.hosts\n")
		}
	}
	// One-tap App / Category Blocking & SafeSearch
	for _, dom := range ExpandAppBlockDomains(b.Config.AppBlocks) {
		fmt.Fprintf(&sb, "address=/%s/0.0.0.0\n", dom)
	}
	if b.Config.SafeSearch {
		sb.WriteString("cname=www.google.com,forcesafesearch.google.com\n")
		sb.WriteString("cname=www.youtube.com,restrict.youtube.com\n")
		sb.WriteString("cname=www.bing.com,strict.bing.com\n")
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

// ApplyDnsmasq validates, starts/reloads dnsmasq in gateway mode, or stops it cleanly in Host Only mode.
func ApplyDnsmasq(b store.ConfigBundle, demo bool) error {
	if demo {
		return nil
	}
	if b.Config.Mode == "host" {
		_ = exec.Command("systemctl", "stop", "dnsmasq").Run()
		_ = exec.Command("pkill", "-x", "dnsmasq").Run()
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
	_ = exec.Command("pkill", "-x", "dnsmasq").Run()
	out, err := exec.Command("dnsmasq", "--conf-file="+confPath).CombinedOutput()
	if err != nil {
		return fmt.Errorf("dnsmasq failed: %s", strings.TrimSpace(string(out)))
	}
	return nil
}

// ParseDnsmasqLeases reads active DHCP leases safely.
func ParseDnsmasqLeases(raw string) []store.Device {
	var out []store.Device
	for _, ln := range strings.Split(raw, "\n") {
		f := strings.Fields(ln)
		if len(f) < 4 {
			continue
		}
		mac := strings.ToLower(f[1])
		ip := f[2]
		host := f[3]
		if host == "*" {
			host = ""
		}
		out = append(out, store.Device{
			MAC:      mac,
			Hostname: host,
			Name:     host,
			Vendor:   LookupVendor(mac),
			IP:       ip,
			VLANID:   1,
			Online:   true,
		})
	}
	return out
}
