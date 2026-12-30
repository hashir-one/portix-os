package netos

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"github.com/hashir-one/portix-os/portix-server-os/x86_64/serverd/internal/store"
)

var safeIFaceRe = regexp.MustCompile(`^[a-zA-Z0-9._-]{1,16}$`)
var safePortListRe = regexp.MustCompile(`^[0-9,\-]{1,64}$`)

// RenderNftRuleset generates a single atomic `table inet portix_netos` ruleset.
// Strictly isolated from Docker's `ip`/`ip6` chains — never flushes the whole netfilter ruleset!
func RenderNftRuleset(b store.ConfigBundle, now time.Time) string {
	var sb strings.Builder
	cfg := b.Config
	isGW := cfg.Mode == "single-nic-gw" || cfg.Mode == "dual-nic-gw"

	sb.WriteString("table inet portix_netos\n")
	sb.WriteString("delete table inet portix_netos\n")
	sb.WriteString("table inet portix_netos {\n")

	// Accounting sets / counters per managed device & active guest sessions
	sb.WriteString("  chain acct {\n")
	sb.WriteString("    type filter hook forward priority -10; policy accept;\n")
	for _, d := range b.Devices {
		ip := net.ParseIP(d.IP)
		hw, ok := isValidNonZeroMAC(d.MAC)
		if ip == nil || ip.To4() == nil || !ok {
			continue
		}
		tag := strings.ReplaceAll(strings.ToLower(hw.String()), ":", "")
		fmt.Fprintf(&sb, "    ip saddr %s counter comment \"tx_%s\"\n", ip.To4().String(), tag)
		fmt.Fprintf(&sb, "    ip daddr %s counter comment \"rx_%s\"\n", ip.To4().String(), tag)
	}
	if b.GuestConfig.Enabled && safeIFaceRe.MatchString(b.GuestConfig.Iface) {
		for _, g := range b.GuestAllowed {
			if g.ID <= 0 {
				continue
			}
			ip4 := net.ParseIP(strings.TrimSpace(g.IP)).To4()
			if ip4 == nil {
				continue
			}
			fmt.Fprintf(&sb, "    iifname \"%s\" ip saddr %s counter comment \"gtx_%d\"\n", b.GuestConfig.Iface, ip4.String(), g.ID)
			fmt.Fprintf(&sb, "    oifname \"%s\" ip daddr %s counter comment \"grx_%d\"\n", b.GuestConfig.Iface, ip4.String(), g.ID)
		}
	}
	sb.WriteString("  }\n\n")

	// Host INPUT chain (anti-lockout + DoS guards + RFC1918 SSH/Panel + custom INPUT rules)
	sb.WriteString("  chain input {\n")
	sb.WriteString("    type filter hook input priority filter - 5; policy drop;\n")
	sb.WriteString("    iif \"lo\" accept\n")
	sb.WriteString("    ct state established,related accept\n")
	sb.WriteString("    iifname \"docker0\" accept\n")
	sb.WriteString("    iifname \"br-*\" accept\n")
	if cfg.ICMPRateLimit {
		sb.WriteString("    ip protocol icmp limit rate 15/second accept\n")
		sb.WriteString("    ip6 nexthdr ipv6-icmp limit rate 15/second accept\n")
	} else {
		sb.WriteString("    ip protocol icmp accept\n")
		sb.WriteString("    ip6 nexthdr ipv6-icmp accept\n")
	}
	if cfg.SYNFloodGuard {
		// Drop only excess SYN packets (>40/s); legitimate SYNs fall through to ACLs & policy drop!
		sb.WriteString("    tcp flags & (fin | syn | rst | ack) == syn ct state new limit rate over 40/second burst 80 packets drop\n")
	}
	sb.WriteString("    udp dport 5353 accept\n")
	sb.WriteString("    udp sport 67 udp dport 68 accept\n")
	if isGW && safeIFaceRe.MatchString(cfg.LANIFace) {
		fmt.Fprintf(&sb, "    iifname \"%s\" udp dport { 53, 67 } accept\n", cfg.LANIFace)
		fmt.Fprintf(&sb, "    iifname \"%s\" tcp dport 53 accept\n", cfg.LANIFace)
		for _, v := range b.VLANs {
			if v.Enabled && v.ID > 1 && v.ID <= 4094 && safeIFaceRe.MatchString(v.Parent) {
				vName := fmt.Sprintf("%s.%d", v.Parent, v.ID)
				fmt.Fprintf(&sb, "    iifname \"%s\" udp dport { 53, 67 } accept\n", vName)
				fmt.Fprintf(&sb, "    iifname \"%s\" tcp dport 53 accept\n", vName)
			}
		}
	}
	// Guest AP DHCP, DNS & Captive Portal access (explicitly allowed, THEN drop all other guest->host traffic BEFORE RFC1918 admin accept!)
	guestOK := b.GuestConfig.Enabled && safeIFaceRe.MatchString(b.GuestConfig.Iface)
	if guestOK {
		gIf := b.GuestConfig.Iface
		fmt.Fprintf(&sb, "    iifname \"%s\" udp dport { 53, 67 } accept comment \"guest_dns_dhcp\"\n", gIf)
		fmt.Fprintf(&sb, "    iifname \"%s\" tcp dport { 53, 80, 8088 } accept comment \"guest_portal\"\n", gIf)
		fmt.Fprintf(&sb, "    iifname \"%s\" drop comment \"guest_block_admin\"\n", gIf)
	}
	// User custom INPUT ACL rules run BEFORE default management allow rules
	for _, r := range b.ACLRules {
		if !r.Enabled || r.Chain != "INPUT" || r.Locked {
			continue
		}
		if line := renderACLRuleLine(r, cfg); line != "" {
			sb.WriteString("    " + line + "\n")
		}
	}
	// Anti-lockout management access (in dual-nic-gw, NEVER expose SSH/panel on WAN interface!)
	if cfg.Mode == "dual-nic-gw" && safeIFaceRe.MatchString(cfg.WANIFace) {
		fmt.Fprintf(&sb, "    iifname != \"%s\" ip saddr { 10.0.0.0/8, 172.16.0.0/12, 192.168.0.0/16 } tcp dport { 22, 80, 443, 8443 } accept\n", cfg.WANIFace)
		fmt.Fprintf(&sb, "    iifname != \"%s\" ip6 saddr fe80::/10 tcp dport { 22, 80, 443, 8443 } accept\n", cfg.WANIFace)
	} else {
		sb.WriteString("    ip saddr { 10.0.0.0/8, 172.16.0.0/12, 192.168.0.0/16 } tcp dport { 22, 80, 443, 8443 } accept\n")
		sb.WriteString("    ip6 saddr fe80::/10 tcp dport { 22, 80, 443, 8443 } accept\n")
	}
	sb.WriteString("    counter comment \"default_drop_input\"\n")
	sb.WriteString("  }\n\n")

	// Forward chain (only restricts routed traffic in Gateway modes; always preserves Docker!)
	sb.WriteString("  chain forward {\n")
	sb.WriteString("    type filter hook forward priority filter - 5; policy accept;\n")
	sb.WriteString("    ct state established,related accept\n")
	sb.WriteString("    iifname \"docker0\" accept\n")
	sb.WriteString("    iifname \"br-*\" accept\n")
	sb.WriteString("    oifname \"docker0\" accept\n")
	sb.WriteString("    oifname \"br-*\" accept\n")

	if isGW {
		if cfg.BogonFilter && safeIFaceRe.MatchString(cfg.WANIFace) {
			fmt.Fprintf(&sb, "    iifname \"%s\" ip saddr { 0.0.0.0/8, 127.0.0.0/8, 169.254.0.0/16, 224.0.0.0/4 } drop\n", cfg.WANIFace)
		}
		// Anti-lockout admin MAC bypass
		if mac, err := net.ParseMAC(cfg.AdminMAC); err == nil {
			fmt.Fprintf(&sb, "    ether saddr %s accept comment \"admin_antilockout\"\n", mac.String())
		}
		// Per-device blocks, timed pauses, schedules, and over-quota blocks
		for _, d := range b.Devices {
			if d.IsAdmin {
				continue
			}
			mac, merr := net.ParseMAC(d.MAC)
			ip := net.ParseIP(d.IP)
			state := store.ComputeQuotaState(d, now)
			schedBlocked := inBlockedSchedule(d.Schedule, now)
			if state == "blocked" || schedBlocked {
				if merr == nil {
					fmt.Fprintf(&sb, "    ether saddr %s counter drop comment \"blk_%s\"\n", mac.String(), d.MAC)
				}
				if ip != nil && ip.To4() != nil {
					fmt.Fprintf(&sb, "    ip saddr %s counter drop\n", ip.String())
					fmt.Fprintf(&sb, "    ip daddr %s counter drop\n", ip.String())
				}
			} else if cfg.QuarantineUnknown && !d.Trusted && merr == nil {
				fmt.Fprintf(&sb, "    ether saddr %s counter drop comment \"quarantine\"\n", mac.String())
			}
		}
		// VLAN isolation rules
		for _, v := range b.VLANs {
			if v.Enabled && v.Isolated && v.ID > 1 && safeIFaceRe.MatchString(v.Parent) {
				vName := fmt.Sprintf("%s.%d", v.Parent, v.ID)
				fmt.Fprintf(&sb, "    iifname \"%s\" oifname \"%s\" counter drop comment \"vlan_%d_iso\"\n", vName, cfg.LANIFace, v.ID)
			}
		}
		// User custom FWD ACL rules
		for _, r := range b.ACLRules {
			if !r.Enabled || r.Chain != "FWD" || r.Locked {
				continue
			}
			if line := renderACLRuleLine(r, cfg); line != "" {
				sb.WriteString("    " + line + "\n")
			}
		}
	}
	sb.WriteString("  }\n")

	// NAT, Captive-Portal Port-80 Redirect & Port Forwards:
	// Never disturbs Docker's ip/ip6 chains!
	guestNet := ""
	if guestOK {
		guestNet = subnetFromCIDR(b.GuestConfig.SubnetCIDR, b.GuestConfig.GatewayIP)
	}
	needPrerouting := (cfg.Mode == "dual-nic-gw" && safeIFaceRe.MatchString(cfg.WANIFace)) || guestOK
	if needPrerouting {
		sb.WriteString("\n  chain prerouting {\n")
		sb.WriteString("    type nat hook prerouting priority dstnat; policy accept;\n")
		if guestOK {
			// OS captive-portal probes (Android/iOS/Windows) hit TCP port 80 -> redirect unapproved guests to :8088!
			fmt.Fprintf(&sb, "    iifname \"%s\" ether saddr . ip saddr != @guest_allowed tcp dport 80 redirect to :8088 comment \"guest_captive_redir\"\n", b.GuestConfig.Iface)
		}
		if cfg.Mode == "dual-nic-gw" && safeIFaceRe.MatchString(cfg.WANIFace) {
			for _, pf := range b.PortForwards {
				if !pf.Enabled || pf.ExtPort <= 0 || pf.ExtPort > 65535 || pf.IntPort <= 0 || pf.IntPort > 65535 {
					continue
				}
				ip := net.ParseIP(pf.IntIP)
				if ip == nil || ip.To4() == nil {
					continue
				}
				protos := []string{pf.Proto}
				if pf.Proto == "both" {
					protos = []string{"tcp", "udp"}
				}
				for _, pr := range protos {
					if pr == "tcp" || pr == "udp" {
						fmt.Fprintf(&sb, "    iifname \"%s\" %s dport %d dnat ip to %s:%d\n", cfg.WANIFace, pr, pf.ExtPort, ip.To4().String(), pf.IntPort)
					}
				}
			}
		}
		sb.WriteString("  }\n")
	}

	needPostrouting := (cfg.Mode == "dual-nic-gw" && safeIFaceRe.MatchString(cfg.WANIFace)) ||
		(cfg.Mode == "single-nic-gw" && safeIFaceRe.MatchString(cfg.LANIFace) && lanSubnetCIDR(cfg) != "") ||
		(guestOK && guestNet != "")
	if needPostrouting {
		sb.WriteString("\n  chain postrouting {\n")
		sb.WriteString("    type nat hook postrouting priority srcnat; policy accept;\n")
		if cfg.Mode == "dual-nic-gw" && safeIFaceRe.MatchString(cfg.WANIFace) {
			fmt.Fprintf(&sb, "    oifname \"%s\" masquerade comment \"portix_dual_nat\"\n", cfg.WANIFace)
		} else if cfg.Mode == "single-nic-gw" && safeIFaceRe.MatchString(cfg.LANIFace) {
			lanNet := lanSubnetCIDR(cfg)
			if lanNet != "" {
				fmt.Fprintf(&sb, "    iifname \"%s\" oifname \"%s\" ip saddr %s ip daddr != %s masquerade comment \"portix_hairpin_nat\"\n",
					cfg.LANIFace, cfg.LANIFace, lanNet, lanNet)
			}
			for _, v := range b.VLANs {
				if v.Enabled && v.ID > 1 && v.ID <= 4094 {
					vNet := subnetFromCIDR(v.CIDR, "")
					if vNet != "" {
						fmt.Fprintf(&sb, "    oifname \"%s\" ip saddr %s ip daddr != %s masquerade comment \"portix_vlan_%d_nat\"\n",
							cfg.LANIFace, vNet, vNet, v.ID)
					}
				}
			}
		}
		if guestOK && guestNet != "" {
			fmt.Fprintf(&sb, "    oifname != \"%s\" ip saddr %s masquerade comment \"portix_guest_nat\"\n", b.GuestConfig.Iface, guestNet)
		}
		sb.WriteString("  }\n")
	}

	// Guest Open Wi-Fi AP Captive Portal isolation (blocks home LAN; allows only @guest_allowed to WAN!)
	if guestOK {
		gIf := b.GuestConfig.Iface
		sb.WriteString("\n  set guest_allowed {\n")
		sb.WriteString("    type ether_addr . ipv4_addr\n")
		sb.WriteString("    flags timeout\n")
		var validEls []string
		seenEl := map[string]bool{}
		for _, g := range b.GuestAllowed {
			hw, ok := isValidNonZeroMAC(g.MAC)
			ip4 := net.ParseIP(strings.TrimSpace(g.IP)).To4()
			if !ok || ip4 == nil {
				continue
			}
			el := fmt.Sprintf("%s . %s", strings.ToLower(hw.String()), ip4.String())
			if !seenEl[el] {
				seenEl[el] = true
				validEls = append(validEls, el)
			}
		}
		if len(validEls) > 0 {
			fmt.Fprintf(&sb, "    elements = { %s }\n", strings.Join(validEls, ", "))
		}
		sb.WriteString("  }\n")
		sb.WriteString("  chain guest_forward {\n")
		sb.WriteString("    type filter hook forward priority filter - 8; policy accept;\n")
		fmt.Fprintf(&sb, "    iifname \"%s\" ip daddr { 10.0.0.0/8, 172.16.0.0/12, 192.168.0.0/16 } drop comment \"guest_isolate_lan\"\n", gIf)
		fmt.Fprintf(&sb, "    iifname \"%s\" ether saddr . ip saddr @guest_allowed accept\n", gIf)
		fmt.Fprintf(&sb, "    iifname \"%s\" drop comment \"guest_portal_gate\"\n", gIf)
		sb.WriteString("  }\n")
	}

	sb.WriteString("}\n")
	return sb.String()
}

func lanSubnetCIDR(cfg store.Config) string {
	if cfg.LANCIDR != "" {
		if _, ipn, err := net.ParseCIDR(cfg.LANCIDR); err == nil {
			return ipn.String()
		}
	}
	if ip := net.ParseIP(cfg.LANIP).To4(); ip != nil {
		return fmt.Sprintf("%d.%d.%d.0/24", ip[0], ip[1], ip[2])
	}
	return ""
}

func renderACLRuleLine(r store.ACLRule, cfg store.Config) string {
	var parts []string
	if ip := net.ParseIP(strings.TrimSpace(r.Src)); ip != nil {
		if ip4 := ip.To4(); ip4 != nil {
			parts = append(parts, "ip saddr "+ip4.String())
		} else {
			parts = append(parts, "ip6 saddr "+ip.String())
		}
	} else if ip, ipn, err := net.ParseCIDR(strings.TrimSpace(r.Src)); err == nil {
		if ip.To4() != nil {
			parts = append(parts, "ip saddr "+ipn.String())
		} else {
			parts = append(parts, "ip6 saddr "+ipn.String())
		}
	} else if vid, ok := parseVLANID(r.Src); ok && safeIFaceRe.MatchString(cfg.LANIFace) {
		if vid == 1 {
			parts = append(parts, fmt.Sprintf("iifname \"%s\"", cfg.LANIFace))
		} else {
			parts = append(parts, fmt.Sprintf("iifname \"%s.%d\"", cfg.LANIFace, vid))
		}
	} else if r.Src != "" && r.Src != "any" && r.Src != "admin" && r.Src != "rfc1918" {
		return ""
	}
	if strings.EqualFold(strings.TrimSpace(r.Dst), "self") {
		parts = append(parts, "fib daddr type local")
	} else if ip := net.ParseIP(strings.TrimSpace(r.Dst)); ip != nil {
		if ip4 := ip.To4(); ip4 != nil {
			parts = append(parts, "ip daddr "+ip4.String())
		} else {
			parts = append(parts, "ip6 daddr "+ip.String())
		}
	} else if ip, ipn, err := net.ParseCIDR(strings.TrimSpace(r.Dst)); err == nil {
		if ip.To4() != nil {
			parts = append(parts, "ip daddr "+ipn.String())
		} else {
			parts = append(parts, "ip6 daddr "+ipn.String())
		}
	} else if vid, ok := parseVLANID(r.Dst); ok && safeIFaceRe.MatchString(cfg.LANIFace) {
		if vid == 1 {
			parts = append(parts, fmt.Sprintf("oifname \"%s\"", cfg.LANIFace))
		} else {
			parts = append(parts, fmt.Sprintf("oifname \"%s.%d\"", cfg.LANIFace, vid))
		}
	} else if r.Dst != "" && r.Dst != "any" {
		return ""
	}
	p := strings.ToLower(r.Proto)
	if p == "tcp" || p == "udp" {
		portClean := strings.ReplaceAll(strings.TrimSpace(r.DstPort), " ", "")
		if portClean != "" && safePortListRe.MatchString(portClean) {
			parts = append(parts, fmt.Sprintf("%s dport { %s }", p, portClean))
		} else {
			parts = append(parts, fmt.Sprintf("meta l4proto %s", p))
		}
	} else if p == "icmp" {
		parts = append(parts, "ip protocol icmp")
	}
	match := strings.Join(parts, " ")
	switch strings.ToUpper(r.Action) {
	case "ALLOW":
		return match + " counter accept"
	case "LIMIT":
		return match + " counter limit rate over 100/second drop"
	default:
		return match + " counter drop"
	}
}

func inBlockedSchedule(sched string, now time.Time) bool {
	parts := strings.Split(strings.TrimSpace(sched), "-")
	if len(parts) != 2 {
		return false
	}
	parseHM := func(s string) (int, bool) {
		t, err := time.Parse("15:04", strings.TrimSpace(s))
		if err != nil {
			return 0, false
		}
		return t.Hour()*60 + t.Minute(), true
	}
	start, ok1 := parseHM(parts[0])
	end, ok2 := parseHM(parts[1])
	if !ok1 || !ok2 || start == end {
		return false
	}
	cur := now.Hour()*60 + now.Minute()
	if start < end {
		return cur >= start && cur < end
	}
	// Overnight wrap (e.g. 23:00-06:00)
	return cur >= start || cur < end
}

// ValidateAndApplyNft writes the atomic nftables ruleset, checks syntax, and applies it.
func ValidateAndApplyNft(ruleset string, demo bool) error {
	if demo {
		return nil
	}
	tmp, err := os.CreateTemp("", "portix-nft-*.nft")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.WriteString(ruleset); err != nil {
		_ = tmp.Close()
		return err
	}
	_ = tmp.Close()
	if out, err := exec.Command("nft", "--check", "-f", tmp.Name()).CombinedOutput(); err != nil {
		return fmt.Errorf("nft check failed: %s", strings.TrimSpace(string(out)))
	}
	if out, err := exec.Command("nft", "-f", tmp.Name()).CombinedOutput(); err != nil {
		return fmt.Errorf("nft apply failed: %s", strings.TrimSpace(string(out)))
	}
	_ = os.MkdirAll("/etc/portix", 0750)
	_ = os.WriteFile("/etc/portix/portix-netos.nft", []byte(ruleset), 0600)
	return nil
}

// FlushConntrack terminates active flows immediately when a device is blocked/paused.
func FlushConntrack(ip string) {
	parsed := net.ParseIP(ip)
	if parsed == nil || parsed.To4() == nil {
		return
	}
	_ = exec.Command("conntrack", "-D", "-s", parsed.String()).Run()
	_ = exec.Command("conntrack", "-D", "-d", parsed.String()).Run()
}
