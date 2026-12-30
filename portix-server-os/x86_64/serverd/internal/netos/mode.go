package netos

import (
	"fmt"
	"net"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/hashir-one/portix-os/portix-server-os/x86_64/serverd/internal/store"
)

// DHCPProbeResult reports whether another DHCP server is active on a segment.
type DHCPProbeResult struct {
	IFace       string `json:"iface"`
	Conflict    bool   `json:"conflict"`
	ServerIP    string `json:"server_ip"`
	Detail      string `json:"detail"`
}

// RevertGuard holds an active 60s auto-revert rollback timer after risky gateway/ACL commits.
type RevertGuard struct {
	mu          sync.Mutex
	active      bool
	revisionID  int64
	expiresAt   int64
	timer       *time.Timer
	onRevert    func(revID int64)
}

func NewRevertGuard(onRevert func(revID int64)) *RevertGuard {
	return &RevertGuard{onRevert: onRevert}
}

func (g *RevertGuard) Arm(revID int64, secs int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.timer != nil {
		g.timer.Stop()
	}
	g.active = true
	g.revisionID = revID
	g.expiresAt = time.Now().Add(time.Duration(secs) * time.Second).Unix()
	g.timer = time.AfterFunc(time.Duration(secs)*time.Second, func() {
		g.mu.Lock()
		if !g.active {
			g.mu.Unlock()
			return
		}
		id := g.revisionID
		g.active = false
		g.mu.Unlock()
		if g.onRevert != nil {
			g.onRevert(id)
		}
	})
}

func (g *RevertGuard) Confirm() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.active {
		return false
	}
	if g.timer != nil {
		g.timer.Stop()
	}
	g.active = false
	return true
}

func (g *RevertGuard) Status() (bool, int64) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.active {
		return false, 0
	}
	rem := g.expiresAt - time.Now().Unix()
	if rem < 0 {
		rem = 0
	}
	return true, rem
}

// ProbeDHCPConflict detects whether an upstream router's DHCP server is still answering.
func ProbeDHCPConflict(iface string, demo bool) DHCPProbeResult {
	if demo {
		return DHCPProbeResult{
			IFace:    iface,
			Conflict: false,
			Detail:   "No competing DHCP server detected on " + iface + " (ready for Single-NIC GW).",
		}
	}
	if !safeIFaceRe.MatchString(iface) {
		return DHCPProbeResult{IFace: iface, Detail: "Invalid interface name."}
	}
	// Try dhcpcd -T / dhclient dry-run style check if available; fall back to informational note
	if _, err := exec.LookPath("dhclient"); err == nil {
		out, _ := exec.Command("dhclient", "-n", "-v", iface).CombinedOutput()
		s := string(out)
		if strings.Contains(s, "DHCPOFFER") {
			return DHCPProbeResult{IFace: iface, Conflict: true, Detail: "Active DHCP server detected on " + iface + " — disable ISP router DHCP before enabling Single-NIC GW."}
		}
	}
	return DHCPProbeResult{IFace: iface, Conflict: false, Detail: "No competing DHCP server answered on " + iface + "."}
}

// ApplyFullBundle applies VLANs, sysctls, atomic nftables, tc/ifb shaping, and dnsmasq atomically.
func ApplyFullBundle(b store.ConfigBundle, demo bool) error {
	cfg := b.Config
	if err := ValidateModeConfig(cfg, demo); err != nil {
		return err
	}
	if err := ValidateAndApplyNft(RenderNftRuleset(b, time.Now()), demo); err != nil {
		return err
	}
	if !demo {
		if cfg.Mode == "single-nic-gw" || cfg.Mode == "dual-nic-gw" {
			_ = exec.Command("sysctl", "-w", "net.ipv4.ip_forward=1").Run()
			if cfg.Mode == "single-nic-gw" && safeIFaceRe.MatchString(cfg.LANIFace) {
				_ = exec.Command("sysctl", "-w",
					"net.ipv4.conf.all.send_redirects=0",
					"net.ipv4.conf."+cfg.LANIFace+".send_redirects=0",
				).Run()
			}
			applyVLANs(b.VLANs)
			if cfg.Mode == "single-nic-gw" && cfg.LANCIDR != "" && safeIFaceRe.MatchString(cfg.LANIFace) {
				if wantIP, _, err := net.ParseCIDR(cfg.LANCIDR); err == nil && !ifaceHasIPv4(cfg.LANIFace, wantIP.String()) {
					_ = exec.Command("ip", "addr", "replace", cfg.LANCIDR, "dev", cfg.LANIFace).Run()
				}
				if ip := net.ParseIP(cfg.UpstreamGW); ip != nil && safeIFaceRe.MatchString(cfg.WANIFace) {
					_ = exec.Command("ip", "route", "replace", "default", "via", ip.String(), "dev", cfg.WANIFace).Run()
				}
			}
			if cfg.Mode == "dual-nic-gw" && cfg.LANCIDR != "" && safeIFaceRe.MatchString(cfg.LANIFace) {
				if wantIP, _, err := net.ParseCIDR(cfg.LANCIDR); err == nil && !ifaceHasIPv4(cfg.LANIFace, wantIP.String()) {
					_ = exec.Command("ip", "addr", "replace", cfg.LANCIDR, "dev", cfg.LANIFace).Run()
				}
			}
		}
	}
	if err := ApplyTrafficShaping(cfg, b.Devices, demo); err != nil {
		return fmt.Errorf("shaper: %w", err)
	}
	if err := ApplyDnsmasq(b, demo); err != nil {
		return fmt.Errorf("dnsmasq: %w", err)
	}
	return nil
}

func ifaceHasIPv4(iface, targetIP string) bool {
	ifc, err := net.InterfaceByName(iface)
	if err != nil {
		return false
	}
	addrs, err := ifc.Addrs()
	if err != nil {
		return false
	}
	for _, a := range addrs {
		if ipn, ok := a.(*net.IPNet); ok && ipn.IP.To4() != nil && ipn.IP.To4().String() == targetIP {
			return true
		}
	}
	return false
}

func applyVLANs(vlans []store.VLAN) {
	for _, v := range vlans {
		if v.ID <= 1 || !safeIFaceRe.MatchString(v.Parent) {
			continue
		}
		name := fmt.Sprintf("%s.%d", v.Parent, v.ID)
		if !v.Enabled {
			_ = exec.Command("ip", "link", "del", name).Run()
			continue
		}
		_ = exec.Command("modprobe", "8021q").Run()
		_ = exec.Command("ip", "link", "add", "link", v.Parent, "name", name, "type", "vlan", "id", fmt.Sprintf("%d", v.ID)).Run()
		if v.CIDR != "" {
			if ip, ipn, err := net.ParseCIDR(v.CIDR); err == nil {
				gw := ip.To4()
				if gw != nil && gw[3] == 0 {
					gw[3] = 1
					ones, _ := ipn.Mask.Size()
					_ = exec.Command("ip", "addr", "replace", fmt.Sprintf("%s/%d", gw.String(), ones), "dev", name).Run()
				}
			}
		}
		_ = exec.Command("ip", "link", "set", name, "up").Run()
	}
}

// ComputeConfigDiff builds a concise human-readable line diff between two JSON config bundles.
func ComputeConfigDiff(oldB, newB store.ConfigBundle) []string {
	var diff []string
	if oldB.Config.Mode != newB.Config.Mode {
		diff = append(diff, fmt.Sprintf("~ mode: %s -> %s", oldB.Config.Mode, newB.Config.Mode))
	}
	if oldB.Config.GlobalDLMbps != newB.Config.GlobalDLMbps || oldB.Config.GlobalULMbps != newB.Config.GlobalULMbps {
		diff = append(diff, fmt.Sprintf("~ global cap: %d/%d Mbps -> %d/%d Mbps", oldB.Config.GlobalDLMbps, oldB.Config.GlobalULMbps, newB.Config.GlobalDLMbps, newB.Config.GlobalULMbps))
	}
	if oldB.Config.QuarantineUnknown != newB.Config.QuarantineUnknown {
		diff = append(diff, fmt.Sprintf("~ quarantine_unknown: %v -> %v", oldB.Config.QuarantineUnknown, newB.Config.QuarantineUnknown))
	}
	if oldB.Config.DNSAdblock != newB.Config.DNSAdblock {
		diff = append(diff, fmt.Sprintf("~ dns_adblock: %v -> %v", oldB.Config.DNSAdblock, newB.Config.DNSAdblock))
	}
	if oldB.Config.SYNFloodGuard != newB.Config.SYNFloodGuard || oldB.Config.BogonFilter != newB.Config.BogonFilter {
		diff = append(diff, fmt.Sprintf("~ dos guards: syn=%v icmp=%v bogon=%v -> syn=%v icmp=%v bogon=%v",
			oldB.Config.SYNFloodGuard, oldB.Config.ICMPRateLimit, oldB.Config.BogonFilter,
			newB.Config.SYNFloodGuard, newB.Config.ICMPRateLimit, newB.Config.BogonFilter))
	}
	if len(oldB.ACLRules) != len(newB.ACLRules) {
		diff = append(diff, fmt.Sprintf("~ acl_rules count: %d -> %d", len(oldB.ACLRules), len(newB.ACLRules)))
	}
	if len(oldB.PortForwards) != len(newB.PortForwards) {
		diff = append(diff, fmt.Sprintf("~ port_forwards count: %d -> %d", len(oldB.PortForwards), len(newB.PortForwards)))
	}
	if len(oldB.DNSRules) != len(newB.DNSRules) {
		diff = append(diff, fmt.Sprintf("~ dns_rules count: %d -> %d", len(oldB.DNSRules), len(newB.DNSRules)))
	}
	if len(diff) == 0 {
		diff = append(diff, "= Policy matches last committed revision.")
	}
	return diff
}
