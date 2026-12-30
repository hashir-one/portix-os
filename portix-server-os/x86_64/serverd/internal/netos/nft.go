package netos

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/hashir-one/portix-os/portix-server-os/x86_64/serverd/internal/store"
)

// RenderNftRuleset generates a single atomic `table inet portix_netos` ruleset.
// Strictly isolated from Docker's `ip`/`ip6` chains — never flushes the whole netfilter ruleset!
func RenderNftRuleset(b store.ConfigBundle, now time.Time) string {
	var sb strings.Builder
	cfg := b.Config
	isGW := cfg.Mode == "single-nic-gw" || cfg.Mode == "dual-nic-gw"
	lanOK := IsSafeIFace(cfg.LANIFace)
	wanOK := IsSafeIFace(cfg.WANIFace)
	guestOK := b.GuestConfig.Enabled && IsSafeIFace(b.GuestConfig.Iface)
	lanNet := lanSubnetCIDR(cfg)

	sb.WriteString("table inet portix_netos\n")
	sb.WriteString("delete table inet portix_netos\n")
	sb.WriteString("table inet portix_netos {\n")

	// Host INPUT chain (anti-lockout + DoS guards + guest isolation + RFC1918 SSH/Panel + custom INPUT rules)
	sb.WriteString("  chain input {\n")
	sb.WriteString("    type filter hook input priority filter - 5; policy drop;\n")
	sb.WriteString("    iif \"lo\" accept\n")
	sb.WriteString("    ct state established,related accept\n")
	sb.WriteString("    iifname \"docker0\" accept\n")
	sb.WriteString("    iifname \"br-*\" accept\n")
	if cfg.ICMPRateLimit {
		// Always allow essential NDP/RA/PMTU ICMPv6 so LAN IPv6 never breaks under burst!
		sb.WriteString("    ip6 nexthdr ipv6-icmp icmpv6 type { nd-neighbor-solicit, nd-neighbor-advert, nd-router-solicit, nd-router-advert, packet-too-big, time-exceeded, parameter-problem } accept\n")
		sb.WriteString("    ip protocol icmp meter icmp4_lim { ip saddr limit rate 15/second burst 30 packets } accept\n")
		sb.WriteString("    ip6 nexthdr ipv6-icmp meter icmp6_lim { ip6 saddr limit rate 15/second burst 30 packets } accept\n")
	} else {
		sb.WriteString("    ip protocol icmp accept\n")
		sb.WriteString("    ip6 nexthdr ipv6-icmp accept\n")
	}
	if cfg.SYNFloodGuard {
		// Per-source-IP SYN guard prevents one noisy client from starving everyone else's handshakes!
		sb.WriteString("    tcp flags & (fin | syn | rst | ack) == syn ct state new meter syn4_lim { ip saddr limit rate over 40/second burst 80 packets } drop\n")
		sb.WriteString("    tcp flags & (fin | syn | rst | ack) == syn ct state new meter syn6_lim { ip6 saddr limit rate over 40/second burst 80 packets } drop\n")
	}
	sb.WriteString("    udp sport 67 udp dport 68 accept\n")
	if isGW && lanOK {
		fmt.Fprintf(&sb, "    iifname \"%s\" udp dport { 53, 67 } accept\n", cfg.LANIFace)
		fmt.Fprintf(&sb, "    iifname \"%s\" tcp dport 53 accept\n", cfg.LANIFace)
		for _, v := range b.VLANs {
			if v.Enabled && v.ID > 1 && v.ID <= 4094 && IsSafeIFace(v.Parent) {
				vName := fmt.Sprintf("%s.%d", v.Parent, v.ID)
				if len(vName) <= 15 {
					fmt.Fprintf(&sb, "    iifname \"%s\" udp dport { 53, 67 } accept\n", vName)
					fmt.Fprintf(&sb, "    iifname \"%s\" tcp dport 53 accept\n", vName)
				}
			}
		}
	}
	// Guest AP DHCP, DNS & Captive Portal access (explicitly allowed, THEN drop all other guest->host traffic BEFORE RFC1918/mDNS!)
	if guestOK {
		gIf := b.GuestConfig.Iface
		fmt.Fprintf(&sb, "    iifname \"%s\" udp dport { 53, 67 } accept comment \"guest_dns_dhcp\"\n", gIf)
		fmt.Fprintf(&sb, "    iifname \"%s\" tcp dport { 53, 8088 } accept comment \"guest_portal\"\n", gIf)
		fmt.Fprintf(&sb, "    iifname \"%s\" ct status dnat tcp dport 8088 accept comment \"guest_portal_dnat\"\n", gIf)
		fmt.Fprintf(&sb, "    iifname \"%s\" drop comment \"guest_block_admin\"\n", gIf)
	}
	// Isolated secondary VLANs may not access host admin ports (SSH/HTTP/HTTPS/Panel)
	if isGW {
		for _, v := range b.VLANs {
			if v.Enabled && v.Isolated && v.ID > 1 && v.ID <= 4094 && IsSafeIFace(v.Parent) {
				vName := fmt.Sprintf("%s.%d", v.Parent, v.ID)
				if len(vName) <= 15 {
					fmt.Fprintf(&sb, "    iifname \"%s\" tcp dport { 22, 80, 443, 8443 } drop comment \"vlan_%d_block_admin\"\n", vName, v.ID)
				}
			}
		}
	}
	// mDNS only off WAN and below guest_block_admin
	if cfg.Mode == "dual-nic-gw" && wanOK {
		fmt.Fprintf(&sb, "    iifname != \"%s\" udp dport 5353 accept\n", cfg.WANIFace)
	} else {
		sb.WriteString("    udp dport 5353 accept\n")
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
	if cfg.Mode == "dual-nic-gw" && wanOK {
		fmt.Fprintf(&sb, "    iifname != \"%s\" ip saddr { 10.0.0.0/8, 172.16.0.0/12, 192.168.0.0/16 } tcp dport { 22, 80, 443, 8443 } accept\n", cfg.WANIFace)
		fmt.Fprintf(&sb, "    iifname != \"%s\" ip6 saddr fe80::/10 tcp dport { 22, 80, 443, 8443 } accept\n", cfg.WANIFace)
	} else {
		sb.WriteString("    ip saddr { 10.0.0.0/8, 172.16.0.0/12, 192.168.0.0/16 } tcp dport { 22, 80, 443, 8443 } accept\n")
		sb.WriteString("    ip6 saddr fe80::/10 tcp dport { 22, 80, 443, 8443 } accept\n")
	}
	sb.WriteString("    counter comment \"default_drop_input\"\n")
	sb.WriteString("  }\n\n")

	// Trusted MAC set for strict QuarantineUnknown allowlist enforcement
	if isGW && cfg.QuarantineUnknown {
		seenMAC := map[string]bool{}
		var trustedEls []string
		addTrusted := func(raw string) {
			if hw, ok := isValidNonZeroMAC(raw); ok {
				m := strings.ToLower(hw.String())
				if !seenMAC[m] {
					seenMAC[m] = true
					trustedEls = append(trustedEls, m)
				}
			}
		}
		addTrusted(cfg.AdminMAC)
		for _, d := range b.Devices {
			if d.Trusted || d.IsAdmin {
				addTrusted(d.MAC)
			}
		}
		sb.WriteString("  set trusted_macs {\n")
		sb.WriteString("    type ether_addr\n")
		if len(trustedEls) > 0 {
			fmt.Fprintf(&sb, "    elements = { %s }\n", strings.Join(trustedEls, ", "))
		}
		sb.WriteString("  }\n\n")
	}

	// Forward chain (only restricts routed traffic in Gateway modes; preserves Docker off WAN!)
	sb.WriteString("  chain forward {\n")
	sb.WriteString("    type filter hook forward priority filter - 5; policy accept;\n")
	sb.WriteString("    ct state established,related accept\n")
	sb.WriteString("    iifname \"docker0\" accept\n")
	sb.WriteString("    iifname \"br-*\" accept\n")
	if cfg.Mode == "dual-nic-gw" && wanOK {
		fmt.Fprintf(&sb, "    iifname != \"%s\" oifname \"docker0\" accept\n", cfg.WANIFace)
		fmt.Fprintf(&sb, "    iifname != \"%s\" oifname \"br-*\" accept\n", cfg.WANIFace)
	} else {
		sb.WriteString("    oifname \"docker0\" accept\n")
		sb.WriteString("    oifname \"br-*\" accept\n")
	}

	if isGW {
		if cfg.BogonFilter && wanOK {
			fmt.Fprintf(&sb, "    iifname \"%s\" ip saddr { 0.0.0.0/8, 127.0.0.0/8, 169.254.0.0/16, 192.0.2.0/24, 198.51.100.0/24, 203.0.113.0/24, 224.0.0.0/4, 240.0.0.0/4 } drop\n", cfg.WANIFace)
		}
		// Anti-lockout admin MAC bypass
		if hw, ok := isValidNonZeroMAC(cfg.AdminMAC); ok {
			fmt.Fprintf(&sb, "    ether saddr %s accept comment \"admin_antilockout\"\n", strings.ToLower(hw.String()))
		}
		// Quarantine unknown LAN clients immediately (even before DHCP lease sync or for static IPs!)
		if cfg.QuarantineUnknown && lanOK {
			fmt.Fprintf(&sb, "    iifname \"%s\" ether saddr != @trusted_macs counter drop comment \"quarantine\"\n", cfg.LANIFace)
		}
		// Per-device blocks, timed pauses, schedules, and over-quota blocks (deduplicated IPs!)
		seenBlkIP := map[string]bool{}
		for _, d := range b.Devices {
			if d.IsAdmin {
				continue
			}
			hw, okMAC := isValidNonZeroMAC(d.MAC)
			ip := net.ParseIP(d.IP)
			state := store.ComputeQuotaState(d, now)
			schedBlocked := inBlockedSchedule(d.Schedule, now)
			if state == "blocked" || schedBlocked {
				if okMAC {
					mStr := strings.ToLower(hw.String())
					fmt.Fprintf(&sb, "    ether saddr %s counter drop comment \"blk_%s\"\n", mStr, mStr)
					fmt.Fprintf(&sb, "    ether daddr %s counter drop comment \"blk_dl_%s\"\n", mStr, mStr)
				}
				if ip != nil {
					if ip4 := ip.To4(); ip4 != nil {
						ipStr := ip4.String()
						if !seenBlkIP[ipStr] {
							seenBlkIP[ipStr] = true
							fmt.Fprintf(&sb, "    ip saddr %s counter drop\n", ipStr)
							fmt.Fprintf(&sb, "    ip daddr %s counter drop\n", ipStr)
						}
					} else {
						ipStr := ip.String()
						if !seenBlkIP[ipStr] {
							seenBlkIP[ipStr] = true
							fmt.Fprintf(&sb, "    ip6 saddr %s counter drop\n", ipStr)
							fmt.Fprintf(&sb, "    ip6 daddr %s counter drop\n", ipStr)
						}
					}
				}
			} else if cfg.QuarantineUnknown && !d.Trusted && okMAC {
				fmt.Fprintf(&sb, "    ether saddr %s counter drop comment \"quarantine\"\n", strings.ToLower(hw.String()))
			}
		}
		// VLAN isolation rules: in single-nic-gw, LANIFace IS also the modem uplink, so scope drops to lanNet!
		for _, v := range b.VLANs {
			if !v.Enabled || !v.Isolated || v.ID <= 1 || v.ID > 4094 || !IsSafeIFace(v.Parent) {
				continue
			}
			vName := fmt.Sprintf("%s.%d", v.Parent, v.ID)
			if len(vName) > 15 {
				continue
			}
			if lanOK {
				if cfg.Mode == "single-nic-gw" && lanNet != "" {
					fmt.Fprintf(&sb, "    iifname \"%s\" oifname \"%s\" ip daddr %s counter drop comment \"vlan_%d_iso\"\n", vName, cfg.LANIFace, lanNet, v.ID)
				} else if cfg.Mode == "dual-nic-gw" {
					fmt.Fprintf(&sb, "    iifname \"%s\" oifname \"%s\" counter drop comment \"vlan_%d_iso\"\n", vName, cfg.LANIFace, v.ID)
				}
			}
			for _, ov := range b.VLANs {
				if !ov.Enabled || ov.ID <= 1 || ov.ID > 4094 || ov.ID == v.ID || !IsSafeIFace(ov.Parent) {
					continue
				}
				ovName := fmt.Sprintf("%s.%d", ov.Parent, ov.ID)
				if len(ovName) <= 15 {
					fmt.Fprintf(&sb, "    iifname \"%s\" oifname \"%s\" counter drop comment \"vlan_%d_iso_%d\"\n", vName, ovName, v.ID, ov.ID)
				}
			}
			if guestOK {
				fmt.Fprintf(&sb, "    iifname \"%s\" oifname \"%s\" counter drop comment \"vlan_%d_iso_guest\"\n", vName, b.GuestConfig.Iface, v.ID)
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
	sb.WriteString("  }\n\n")

	// Accounting runs at priority 0 (AFTER forward & guest_forward drops) so dropped packets never drain quotas!
	sb.WriteString("  chain acct {\n")
	sb.WriteString("    type filter hook forward priority 0; policy accept;\n")
	seenAcctIP := map[string]bool{}
	for _, d := range b.Devices {
		ip := net.ParseIP(d.IP)
		hw, ok := isValidNonZeroMAC(d.MAC)
		if ip == nil || !ok {
			continue
		}
		tag := strings.ReplaceAll(strings.ToLower(hw.String()), ":", "")
		if ip4 := ip.To4(); ip4 != nil {
			ipStr := ip4.String()
			if seenAcctIP[ipStr] {
				continue
			}
			seenAcctIP[ipStr] = true
			fmt.Fprintf(&sb, "    ip saddr %s counter comment \"tx_%s\"\n", ipStr, tag)
			fmt.Fprintf(&sb, "    ip daddr %s counter comment \"rx_%s\"\n", ipStr, tag)
		} else {
			ipStr := ip.String()
			if seenAcctIP[ipStr] {
				continue
			}
			seenAcctIP[ipStr] = true
			fmt.Fprintf(&sb, "    ip6 saddr %s counter comment \"tx_%s\"\n", ipStr, tag)
			fmt.Fprintf(&sb, "    ip6 daddr %s counter comment \"rx_%s\"\n", ipStr, tag)
		}
	}
	if guestOK {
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
	sb.WriteString("  }\n")

	// NAT, Captive-Portal Port-80 Redirect & Port Forwards (strictly IPv4 masquerade; never NAT66!)
	guestNet := ""
	if guestOK {
		guestNet = subnetFromCIDR(b.GuestConfig.SubnetCIDR, b.GuestConfig.GatewayIP)
	}
	needPrerouting := (cfg.Mode == "dual-nic-gw" && wanOK) || guestOK
	if needPrerouting {
		sb.WriteString("\n  chain prerouting {\n")
		sb.WriteString("    type nat hook prerouting priority dstnat; policy accept;\n")
		if guestOK {
			fmt.Fprintf(&sb, "    iifname \"%s\" ether saddr . ip saddr != @guest_allowed tcp dport 80 redirect to :8088 comment \"guest_captive_redir\"\n", b.GuestConfig.Iface)
		}
		if cfg.Mode == "dual-nic-gw" && wanOK {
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

	needPostrouting := (cfg.Mode == "dual-nic-gw" && wanOK) ||
		(cfg.Mode == "single-nic-gw" && lanOK && lanNet != "") ||
		(guestOK && guestNet != "")
	if needPostrouting {
		sb.WriteString("\n  chain postrouting {\n")
		sb.WriteString("    type nat hook postrouting priority srcnat; policy accept;\n")
		if cfg.Mode == "dual-nic-gw" && wanOK {
			fmt.Fprintf(&sb, "    meta nfproto ipv4 oifname \"%s\" masquerade comment \"portix_dual_nat\"\n", cfg.WANIFace)
		} else if cfg.Mode == "single-nic-gw" && lanOK {
			if lanNet != "" {
				fmt.Fprintf(&sb, "    meta nfproto ipv4 iifname \"%s\" oifname \"%s\" ip saddr %s ip daddr != %s masquerade comment \"portix_hairpin_nat\"\n",
					cfg.LANIFace, cfg.LANIFace, lanNet, lanNet)
			}
			for _, v := range b.VLANs {
				if v.Enabled && v.ID > 1 && v.ID <= 4094 && IsSafeIFace(v.Parent) {
					vName := fmt.Sprintf("%s.%d", v.Parent, v.ID)
					vNet := subnetFromCIDR(v.CIDR, "")
					if vNet != "" && len(vName) <= 15 {
						if lanNet != "" {
							fmt.Fprintf(&sb, "    meta nfproto ipv4 iifname \"%s\" oifname \"%s\" ip saddr %s ip daddr != %s masquerade comment \"portix_vlan_%d_nat\"\n",
								vName, cfg.LANIFace, vNet, lanNet, v.ID)
						} else {
							fmt.Fprintf(&sb, "    meta nfproto ipv4 iifname \"%s\" oifname \"%s\" ip saddr %s ip daddr != %s masquerade comment \"portix_vlan_%d_nat\"\n",
								vName, cfg.LANIFace, vNet, vNet, v.ID)
						}
					}
				}
			}
		}
		if guestOK && guestNet != "" {
			fmt.Fprintf(&sb, "    meta nfproto ipv4 oifname != \"%s\" ip saddr %s masquerade comment \"portix_guest_nat\"\n", b.GuestConfig.Iface, guestNet)
		}
		sb.WriteString("  }\n")
	}

	// Guest Open Wi-Fi AP Captive Portal isolation (blocks home LAN; allows only @guest_allowed to WAN!)
	if guestOK {
		gIf := b.GuestConfig.Iface
		sb.WriteString("\n  set guest_allowed {\n")
		sb.WriteString("    type ether_addr . ipv4_addr\n")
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
	isIPv6 := false
	isIPv4 := false
	src := strings.TrimSpace(r.Src)
	srcLower := strings.ToLower(src)
	switch {
	case src == "" || srcLower == "any":
		// intentionally unconstrained
	case srcLower == "rfc1918":
		isIPv4 = true
		parts = append(parts, "ip saddr { 10.0.0.0/8, 172.16.0.0/12, 192.168.0.0/16 }")
	case srcLower == "admin":
		hw, ok := isValidNonZeroMAC(cfg.AdminMAC)
		if !ok {
			return ""
		}
		parts = append(parts, "ether saddr "+strings.ToLower(hw.String()))
	default:
		if ip := net.ParseIP(src); ip != nil {
			if ip4 := ip.To4(); ip4 != nil {
				isIPv4 = true
				parts = append(parts, "ip saddr "+ip4.String())
			} else {
				isIPv6 = true
				parts = append(parts, "ip6 saddr "+ip.String())
			}
		} else if ip, ipn, err := net.ParseCIDR(src); err == nil {
			if ip.To4() != nil {
				isIPv4 = true
				parts = append(parts, "ip saddr "+ipn.String())
			} else {
				isIPv6 = true
				parts = append(parts, "ip6 saddr "+ipn.String())
			}
		} else if vid, ok := parseVLANID(src); ok && IsSafeIFace(cfg.LANIFace) {
			if vid == 1 {
				parts = append(parts, fmt.Sprintf("iifname \"%s\"", cfg.LANIFace))
			} else {
				parts = append(parts, fmt.Sprintf("iifname \"%s.%d\"", cfg.LANIFace, vid))
			}
		} else {
			return ""
		}
	}

	dst := strings.TrimSpace(r.Dst)
	dstLower := strings.ToLower(dst)
	switch {
	case dst == "" || dstLower == "any":
		// unconstrained
	case dstLower == "self":
		parts = append(parts, "fib daddr type local")
	case dstLower == "rfc1918":
		if isIPv6 {
			return ""
		}
		isIPv4 = true
		parts = append(parts, "ip daddr { 10.0.0.0/8, 172.16.0.0/12, 192.168.0.0/16 }")
	default:
		if ip := net.ParseIP(dst); ip != nil {
			if ip4 := ip.To4(); ip4 != nil {
				if isIPv6 {
					return ""
				}
				isIPv4 = true
				parts = append(parts, "ip daddr "+ip4.String())
			} else {
				if isIPv4 {
					return ""
				}
				isIPv6 = true
				parts = append(parts, "ip6 daddr "+ip.String())
			}
		} else if ip, ipn, err := net.ParseCIDR(dst); err == nil {
			if ip.To4() != nil {
				if isIPv6 {
					return ""
				}
				isIPv4 = true
				parts = append(parts, "ip daddr "+ipn.String())
			} else {
				if isIPv4 {
					return ""
				}
				isIPv6 = true
				parts = append(parts, "ip6 daddr "+ipn.String())
			}
		} else if vid, ok := parseVLANID(dst); ok && IsSafeIFace(cfg.LANIFace) {
			if strings.EqualFold(r.Chain, "INPUT") {
				return "" // oifname never matches in INPUT hook
			}
			if vid == 1 {
				parts = append(parts, fmt.Sprintf("oifname \"%s\"", cfg.LANIFace))
			} else {
				parts = append(parts, fmt.Sprintf("oifname \"%s.%d\"", cfg.LANIFace, vid))
			}
		} else {
			return ""
		}
	}

	p := strings.ToLower(strings.TrimSpace(r.Proto))
	if p == "tcp" || p == "udp" {
		if strings.TrimSpace(r.DstPort) != "" {
			norm, ok := ParseSafePortList(r.DstPort)
			if !ok {
				return ""
			}
			parts = append(parts, fmt.Sprintf("%s dport { %s }", p, norm))
		} else {
			parts = append(parts, fmt.Sprintf("meta l4proto %s", p))
		}
	} else if p == "icmp" {
		if isIPv6 {
			parts = append(parts, "meta l4proto icmpv6")
		} else {
			parts = append(parts, "ip protocol icmp")
		}
	} else if p != "" && p != "any" {
		return ""
	}
	match := strings.Join(parts, " ")
	if match != "" {
		match += " "
	}
	switch strings.ToUpper(strings.TrimSpace(r.Action)) {
	case "ALLOW":
		return match + "counter accept"
	case "LIMIT":
		return match + "counter limit rate over 100/second drop"
	case "DROP":
		return match + "counter drop"
	default:
		return ""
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
	_ = os.MkdirAll("/etc/portix", 0755)
	_ = os.WriteFile("/etc/portix/portix-netos.nft", []byte(ruleset), 0600)
	return nil
}

// FlushConntrack terminates active IPv4 or IPv6 flows immediately when a device is blocked/paused.
func FlushConntrack(ip string) {
	parsed := net.ParseIP(strings.TrimSpace(ip))
	if parsed == nil {
		return
	}
	fam := "ipv6"
	if parsed.To4() != nil {
		fam = "ipv4"
	}
	_ = exec.Command("conntrack", "-f", fam, "-D", "-s", parsed.String()).Run()
	_ = exec.Command("conntrack", "-f", fam, "-D", "-d", parsed.String()).Run()
}
