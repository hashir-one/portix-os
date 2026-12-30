package netos

import (
	"fmt"
	"net"
	"os/exec"
	"sync"
	"time"

	"github.com/hashir-one/portix-os/portix-server-os/x86_64/serverd/internal/store"
)

// DHCPProbeResult reports whether another DHCP server is active on a segment.
type DHCPProbeResult struct {
	IFace            string `json:"iface"`
	Conflict         bool   `json:"conflict"`
	ProbeUnavailable bool   `json:"probe_unavailable,omitempty"`
	ServerIP         string `json:"server_ip"`
	Detail           string `json:"detail"`
}

// RevertGuard holds an active 60s auto-revert rollback timer after risky gateway/ACL commits.
type RevertGuard struct {
	mu         sync.Mutex
	active     bool
	gen        uint64
	revisionID int64
	expiresAt  int64
	timer      *time.Timer
	onRevert   func(revID int64)
}

func NewRevertGuard(onRevert func(revID int64)) *RevertGuard {
	return &RevertGuard{onRevert: onRevert}
}

func (g *RevertGuard) Arm(revID int64, secs int) {
	if secs <= 0 {
		secs = 60
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.timer != nil {
		g.timer.Stop()
	}
	g.gen++
	gen := g.gen
	g.active = true
	g.revisionID = revID
	g.expiresAt = time.Now().Add(time.Duration(secs) * time.Second).Unix()
	g.timer = time.AfterFunc(time.Duration(secs)*time.Second, func() {
		g.mu.Lock()
		if !g.active || g.gen != gen {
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
	g.gen++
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

// ProbeDHCPConflict sends a real read-only RFC 2131 UDP DHCPDISCOVER broadcast to detect competing DHCP servers.
func ProbeDHCPConflict(iface string, demo bool) DHCPProbeResult {
	if demo {
		return DHCPProbeResult{
			IFace:    iface,
			Conflict: false,
			Detail:   "No competing DHCP server detected on " + iface + " (2.5s broadcast scan — ready for Single-NIC GW).",
		}
	}
	if !IsSafeIFace(iface) {
		return DHCPProbeResult{IFace: iface, ProbeUnavailable: true, Detail: "Invalid interface name."}
	}
	return probeDHCPBroadcast(iface)
}

func applyVLANs(vlans []store.VLAN) {
	for _, v := range vlans {
		if v.ID <= 1 || v.ID > 4094 || !IsSafeIFace(v.Parent) {
			continue
		}
		name := fmt.Sprintf("%s.%d", v.Parent, v.ID)
		if len(name) > 15 {
			continue
		}
		if !v.Enabled {
			_ = exec.Command("ip", "link", "del", name).Run()
			continue
		}
		_ = exec.Command("modprobe", "8021q").Run()
		_ = exec.Command("ip", "link", "add", "link", v.Parent, "name", name, "type", "vlan", "id", fmt.Sprintf("%d", v.ID)).Run()
		if v.CIDR != "" {
			if gw := vlanGatewayIP(v.CIDR); gw != "" {
				if _, ipn, err := net.ParseCIDR(v.CIDR); err == nil {
					ones, _ := ipn.Mask.Size()
					_ = exec.Command("ip", "addr", "flush", "dev", name).Run()
					_ = exec.Command("ip", "addr", "replace", fmt.Sprintf("%s/%d", gw, ones), "dev", name).Run()
				}
			}
		}
		_ = exec.Command("ip", "link", "set", name, "up").Run()
	}
}

// ComputeConfigDiff builds a concise human-readable line diff between two JSON config bundles.
func ComputeConfigDiff(oldB, newB store.ConfigBundle) []string {
	var diff []string
	oc, nc := oldB.Config, newB.Config
	if oc.Mode != nc.Mode {
		diff = append(diff, fmt.Sprintf("~ mode: %s -> %s", oc.Mode, nc.Mode))
	}
	if oc.WANIFace != nc.WANIFace || oc.LANIFace != nc.LANIFace {
		diff = append(diff, fmt.Sprintf("~ interfaces: wan=%s lan=%s -> wan=%s lan=%s", oc.WANIFace, oc.LANIFace, nc.WANIFace, nc.LANIFace))
	}
	if oc.LANCIDR != nc.LANCIDR || oc.LANIP != nc.LANIP || oc.UpstreamGW != nc.UpstreamGW {
		diff = append(diff, fmt.Sprintf("~ addressing: %s (gw %s) -> %s (gw %s)", oc.LANCIDR, oc.UpstreamGW, nc.LANCIDR, nc.UpstreamGW))
	}
	if oc.DHCPStart != nc.DHCPStart || oc.DHCPEnd != nc.DHCPEnd || oc.DHCPLease != nc.DHCPLease {
		diff = append(diff, fmt.Sprintf("~ dhcp: %s-%s (%s) -> %s-%s (%s)", oc.DHCPStart, oc.DHCPEnd, oc.DHCPLease, nc.DHCPStart, nc.DHCPEnd, nc.DHCPLease))
	}
	if fmt.Sprint(oc.DNSUpstream) != fmt.Sprint(nc.DNSUpstream) {
		diff = append(diff, fmt.Sprintf("~ dns_upstream: %v -> %v", oc.DNSUpstream, nc.DNSUpstream))
	}
	if oc.GlobalDLMbps != nc.GlobalDLMbps || oc.GlobalULMbps != nc.GlobalULMbps || oc.SQMEnabled != nc.SQMEnabled {
		diff = append(diff, fmt.Sprintf("~ global cap: %d/%d Mbps (sqm=%v) -> %d/%d Mbps (sqm=%v)", oc.GlobalDLMbps, oc.GlobalULMbps, oc.SQMEnabled, nc.GlobalDLMbps, nc.GlobalULMbps, nc.SQMEnabled))
	}
	if oc.QuarantineUnknown != nc.QuarantineUnknown {
		diff = append(diff, fmt.Sprintf("~ quarantine_unknown: %v -> %v", oc.QuarantineUnknown, nc.QuarantineUnknown))
	}
	if oc.DNSAdblock != nc.DNSAdblock {
		diff = append(diff, fmt.Sprintf("~ dns_adblock: %v -> %v", oc.DNSAdblock, nc.DNSAdblock))
	}
	if oc.SYNFloodGuard != nc.SYNFloodGuard || oc.ICMPRateLimit != nc.ICMPRateLimit || oc.BogonFilter != nc.BogonFilter {
		diff = append(diff, fmt.Sprintf("~ dos guards: syn=%v icmp=%v bogon=%v -> syn=%v icmp=%v bogon=%v",
			oc.SYNFloodGuard, oc.ICMPRateLimit, oc.BogonFilter,
			nc.SYNFloodGuard, nc.ICMPRateLimit, nc.BogonFilter))
	}
	if oc.SafeSearch != nc.SafeSearch {
		diff = append(diff, fmt.Sprintf("~ safe_search: %v -> %v", oc.SafeSearch, nc.SafeSearch))
	}
	if fmt.Sprint(oc.AppBlocks) != fmt.Sprint(nc.AppBlocks) {
		diff = append(diff, fmt.Sprintf("~ app_blocks: %v -> %v", oc.AppBlocks, nc.AppBlocks))
	}
	if oldB.GuestConfig != newB.GuestConfig {
		diff = append(diff, fmt.Sprintf("~ guest_ap: enabled=%v ssid=%q -> enabled=%v ssid=%q", oldB.GuestConfig.Enabled, oldB.GuestConfig.SSID, newB.GuestConfig.Enabled, newB.GuestConfig.SSID))
	}
	if len(oldB.Devices) != len(newB.Devices) {
		diff = append(diff, fmt.Sprintf("~ devices count: %d -> %d", len(oldB.Devices), len(newB.Devices)))
	} else if fmt.Sprint(oldB.Devices) != fmt.Sprint(newB.Devices) {
		diff = append(diff, "~ devices policy modified")
	}
	if len(oldB.VLANs) != len(newB.VLANs) {
		diff = append(diff, fmt.Sprintf("~ vlans count: %d -> %d", len(oldB.VLANs), len(newB.VLANs)))
	} else if fmt.Sprint(oldB.VLANs) != fmt.Sprint(newB.VLANs) {
		diff = append(diff, "~ vlans modified")
	}
	if len(oldB.ACLRules) != len(newB.ACLRules) {
		diff = append(diff, fmt.Sprintf("~ acl_rules count: %d -> %d", len(oldB.ACLRules), len(newB.ACLRules)))
	} else if fmt.Sprint(oldB.ACLRules) != fmt.Sprint(newB.ACLRules) {
		diff = append(diff, "~ acl_rules modified")
	}
	if len(oldB.PortForwards) != len(newB.PortForwards) {
		diff = append(diff, fmt.Sprintf("~ port_forwards count: %d -> %d", len(oldB.PortForwards), len(newB.PortForwards)))
	} else if fmt.Sprint(oldB.PortForwards) != fmt.Sprint(newB.PortForwards) {
		diff = append(diff, "~ port_forwards modified")
	}
	if len(oldB.DNSRules) != len(newB.DNSRules) {
		diff = append(diff, fmt.Sprintf("~ dns_rules count: %d -> %d", len(oldB.DNSRules), len(newB.DNSRules)))
	} else if fmt.Sprint(oldB.DNSRules) != fmt.Sprint(newB.DNSRules) {
		diff = append(diff, "~ dns_rules modified")
	}
	if len(diff) == 0 {
		diff = append(diff, "= Policy matches last committed revision.")
	}
	return diff
}
