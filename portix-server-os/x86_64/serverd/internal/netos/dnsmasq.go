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
	"syscall"
	"time"

	"github.com/hashir-one/portix-os/portix-server-os/x86_64/serverd/internal/store"
)

const (
	serverDnsmasqPID  = "/run/dnsmasq-portix-server.pid"
	serverDnsmasqConf = "/etc/portix/dnsmasq-server.conf"
	legacyServerConf  = "/etc/dnsmasq.d/portix-server.conf"
)

func procMatches(pid int, expectedName, expectedArg string) bool {
	if runtime.GOOS != "linux" {
		return true
	}
	raw, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "cmdline"))
	if err != nil {
		return false
	}
	cmdline := strings.ReplaceAll(string(raw), "\x00", " ")
	commBytes, _ := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "comm"))
	comm := strings.TrimSpace(string(commBytes))
	if expectedName != "" && comm != expectedName && !strings.Contains(cmdline, expectedName) {
		return false
	}
	if expectedArg != "" && !strings.Contains(cmdline, expectedArg) {
		return false
	}
	return true
}

func killPIDFile(pidFile, expectedName, expectedArg string) {
	b, err := os.ReadFile(pidFile)
	if err != nil {
		return
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || pid <= 1 {
		_ = os.Remove(pidFile)
		return
	}
	if !procMatches(pid, expectedName, expectedArg) {
		// Stale PID file pointing to a reused/different process; never kill it!
		_ = os.Remove(pidFile)
		return
	}
	p, err := os.FindProcess(pid)
	if err != nil {
		_ = os.Remove(pidFile)
		return
	}
	_ = p.Signal(syscall.SIGTERM)
	if runtime.GOOS == "linux" {
		procDir := filepath.Join("/proc", strconv.Itoa(pid))
		deadline := time.Now().Add(2500 * time.Millisecond)
		for time.Now().Before(deadline) {
			if _, serr := os.Stat(procDir); os.IsNotExist(serr) {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		if _, serr := os.Stat(procDir); serr == nil && procMatches(pid, expectedName, expectedArg) {
			_ = p.Signal(syscall.SIGKILL)
			time.Sleep(150 * time.Millisecond)
		}
	}
	_ = os.Remove(pidFile)
}

func isReservedLocalDomain(d string) bool {
	switch d {
	case "localhost", "localhost.localdomain", "broadcasthost", "portix.local", "local":
		return true
	}
	return strings.HasSuffix(d, ".localhost")
}

// RenderDnsmasqConfig creates a safe, interface-bound dnsmasq 2.89 config for Single/Dual-NIC GW modes.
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
	var validUpstreams []string
	for _, u := range cfg.DNSUpstream {
		if ip := net.ParseIP(strings.TrimSpace(u)); ip != nil {
			validUpstreams = append(validUpstreams, ip.String())
			fmt.Fprintf(&sb, "server=%s\n", ip.String())
		}
	}
	if len(validUpstreams) == 0 {
		validUpstreams = []string{"1.1.1.1", "8.8.8.8"}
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

	// Static DHCP reservations pin MAC -> IP (deduplicated IPs and hostnames so dnsmasq never rejects config!)
	seenResIP := map[string]bool{}
	seenResName := map[string]bool{}
	for _, d := range b.Devices {
		if !d.StaticIP {
			continue
		}
		hw, ok := isValidNonZeroMAC(d.MAC)
		ip := net.ParseIP(d.IP).To4()
		if !ok || ip == nil {
			continue
		}
		ipStr := ip.String()
		if seenResIP[ipStr] {
			continue
		}
		seenResIP[ipStr] = true
		name := sanitizeHost(d.Name)
		if name != "" && !seenResName[name] {
			seenResName[name] = true
			fmt.Fprintf(&sb, "dhcp-host=%s,%s,%s\n", strings.ToLower(hw.String()), ipStr, name)
		} else {
			fmt.Fprintf(&sb, "dhcp-host=%s,%s\n", strings.ToLower(hw.String()), ipStr)
		}
	}

	// Enabled secondary VLAN DHCP pools using dnsmasq 2.89 tag syntax (NOT deprecated interface: prefix!).
	for _, v := range b.VLANs {
		if !v.Enabled || v.ID <= 1 || v.ID > 4094 || !IsSafeIFace(v.Parent) {
			continue
		}
		vIf := fmt.Sprintf("%s.%d", v.Parent, v.ID)
		if len(vIf) > 15 {
			continue
		}
		vs := net.ParseIP(strings.TrimSpace(v.DHCPStart)).To4()
		ve := net.ParseIP(strings.TrimSpace(v.DHCPEnd)).To4()
		if vs == nil || ve == nil {
			continue
		}
		tag := fmt.Sprintf("vlan%d", v.ID)
		fmt.Fprintf(&sb, "interface=%s\n", vIf)
		fmt.Fprintf(&sb, "dhcp-range=set:%s,%s,%s,12h\n", tag, vs.String(), ve.String())
		if vGW := vlanGatewayIP(v.CIDR); vGW != "" {
			fmt.Fprintf(&sb, "dhcp-option=tag:%s,option:router,%s\n", tag, vGW)
			fmt.Fprintf(&sb, "dhcp-option=tag:%s,option:dns-server,%s\n", tag, vGW)
		}
	}

	// Collect explicit allowlist domains so users can override AppBlocks / adblock cleanly.
	allowDomains := map[string]bool{}
	var allowList []string
	for _, r := range b.DNSRules {
		dom := strings.ToLower(strings.TrimSpace(r.Domain))
		if !r.Enabled || !IsSafeDomain(dom) || isReservedLocalDomain(dom) {
			continue
		}
		if r.Action == "allow" && !allowDomains[dom] {
			allowDomains[dom] = true
			allowList = append(allowList, dom)
		}
	}

	// Custom DNS filtering / ad-blocking (respects temporary Pause Adblock timer!)
	if cfg.DNSAdblock && !IsAdblockPaused() {
		if _, err := os.Stat(adblockHostsPath); err == nil {
			fmt.Fprintf(&sb, "addn-hosts=%s\n", adblockHostsPath)
		}
	}
	// One-tap App / Category Blocking (`/#` returns 0.0.0.0 for A and :: for AAAA in dnsmasq 2.89!)
	for _, dom := range ExpandAppBlockDomains(b.Config.AppBlocks) {
		if allowDomains[dom] {
			continue
		}
		fmt.Fprintf(&sb, "address=/%s/#\n", dom)
	}
	// Exact-match host-record entries for SafeSearch so *.google.com (mail/drive/docs/accounts) is NOT hijacked!
	if b.Config.SafeSearch {
		sb.WriteString("host-record=google.com,216.239.38.120\n")
		sb.WriteString("host-record=www.google.com,216.239.38.120\n")
		sb.WriteString("host-record=www.youtube.com,216.239.38.120\n")
		sb.WriteString("host-record=m.youtube.com,216.239.38.120\n")
		sb.WriteString("host-record=www.bing.com,204.79.197.220\n")
	}
	for _, r := range b.DNSRules {
		dom := strings.ToLower(strings.TrimSpace(r.Domain))
		if !r.Enabled || !IsSafeDomain(dom) || isReservedLocalDomain(dom) {
			continue
		}
		if r.Action == "block" && !allowDomains[dom] {
			fmt.Fprintf(&sb, "address=/%s/#\n", dom)
		}
	}
	for _, dom := range allowList {
		fmt.Fprintf(&sb, "server=/%s/%s\n", dom, validUpstreams[0])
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
		if out.Len() >= 63 {
			break
		}
	}
	return strings.Trim(out.String(), "-")
}

// ApplyDnsmasq validates, starts/reloads ONLY portix-server dnsmasq (never kills Guest AP dnsmasq!).
func ApplyDnsmasq(b store.ConfigBundle, demo bool) error {
	if demo {
		return nil
	}
	_ = os.Remove(legacyServerConf)
	if b.Config.Mode == "host" {
		_ = exec.Command("systemctl", "stop", "dnsmasq").Run()
		killPIDFile(serverDnsmasqPID, "dnsmasq", serverDnsmasqConf)
		_ = os.Remove(serverDnsmasqConf)
		return nil
	}
	_ = os.MkdirAll("/etc/portix", 0755)
	_ = os.MkdirAll("/var/lib/misc", 0755)
	tmpPath := serverDnsmasqConf + ".tmp"
	if err := os.WriteFile(tmpPath, []byte(RenderDnsmasqConfig(b)), 0644); err != nil {
		return err
	}
	if testOut, err := exec.Command("dnsmasq", "--test", "--conf-file="+tmpPath).CombinedOutput(); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("dnsmasq config invalid: %s", strings.TrimSpace(string(testOut)))
	}
	if err := os.Rename(tmpPath, serverDnsmasqConf); err != nil {
		return err
	}
	_ = exec.Command("systemctl", "stop", "dnsmasq").Run()
	killPIDFile(serverDnsmasqPID, "dnsmasq", serverDnsmasqConf)
	out, err := exec.Command("dnsmasq", "--pid-file="+serverDnsmasqPID, "--conf-file="+serverDnsmasqConf).CombinedOutput()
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
	ones, bits := ipn.Mask.Size()
	if bits != 32 || ones >= 31 {
		return ""
	}
	ip4 := ip.To4()
	netIP := ipn.IP.To4()
	bcast := make(net.IP, 4)
	for i := 0; i < 4; i++ {
		bcast[i] = netIP[i] | ^ipn.Mask[i]
	}
	if ip4.Equal(bcast) {
		return ""
	}
	if ip4.Equal(netIP) {
		gw := make(net.IP, 4)
		copy(gw, netIP)
		gw[3]++
		if ipn.Contains(gw) && !gw.Equal(bcast) {
			return gw.String()
		}
		return ""
	}
	return ip4.String()
}

// ParseDnsmasqLeases reads active, unexpired DHCP leases safely.
func ParseDnsmasqLeases(raw string) []store.Device {
	return ParseDnsmasqLeasesAt(raw, time.Now(), nil)
}

// ParseDnsmasqLeasesAt reads active, unexpired DHCP leases and maps IPs onto VLAN IDs when vlans are provided.
func ParseDnsmasqLeasesAt(raw string, now time.Time, vlans []store.VLAN) []store.Device {
	var out []store.Device
	nowUnix := now.Unix()
	for _, ln := range strings.Split(raw, "\n") {
		f := strings.Fields(ln)
		if len(f) < 4 {
			continue
		}
		exp, _ := strconv.ParseInt(f[0], 10, 64)
		if exp > 0 && exp <= nowUnix {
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
		vid := 1
		for _, v := range vlans {
			if !v.Enabled || v.ID <= 1 || v.CIDR == "" {
				continue
			}
			if _, ipn, err := net.ParseCIDR(v.CIDR); err == nil && ipn.Contains(ip) {
				vid = v.ID
				break
			}
		}
		out = append(out, store.Device{
			MAC:      mac,
			Hostname: host,
			Name:     host,
			Vendor:   LookupVendor(mac),
			IP:       ip.String(),
			VLANID:   vid,
			Online:   true,
		})
	}
	return out
}
