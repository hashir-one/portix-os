package netos

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/hashir-one/portix-os/portix-server-os/x86_64/serverd/internal/store"
)

// PolicyApplier tracks SHA-256 signatures per subsystem so unchanged rules never restart dnsmasq or tc!
type PolicyApplier struct {
	mu           sync.Mutex
	nftHash      string
	tcHash       string
	dnsCoreHash  string
	dnsDynHash   string
	netMetaHash  string
	modePrev     string
	lanPrev      string
	cidrPrev     string
	failoverIF   string
	guestEnabled bool
}

func NewPolicyApplier() *PolicyApplier {
	return &PolicyApplier{}
}

func shaHex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func (pa *PolicyApplier) Invalidate() {
	pa.mu.Lock()
	defer pa.mu.Unlock()
	pa.nftHash = ""
	pa.tcHash = ""
	pa.dnsCoreHash = ""
	pa.dnsDynHash = ""
	pa.netMetaHash = ""
	pa.modePrev = ""
	pa.lanPrev = ""
	pa.cidrPrev = ""
}

// SetFailoverIFace updates the active egress override (used by watchdog failover) so NAT masquerade follows it.
func (pa *PolicyApplier) SetFailoverIFace(iface string) {
	pa.mu.Lock()
	defer pa.mu.Unlock()
	pa.failoverIF = iface
	pa.nftHash = ""
}

// ApplyFromStore exports the latest bundle INSIDE pa.mu so concurrent async edits never apply stale state!
func (pa *PolicyApplier) ApplyFromStore(export func() (store.ConfigBundle, error), demo bool, force bool) ([]string, error) {
	pa.mu.Lock()
	defer pa.mu.Unlock()
	b, err := export()
	if err != nil {
		return nil, err
	}
	return pa.applyDiffLocked(b, demo, force)
}

// ApplyDiff applies only subsystems whose rendered output actually changed.
func (pa *PolicyApplier) ApplyDiff(b store.ConfigBundle, demo bool, force bool) (applied []string, err error) {
	pa.mu.Lock()
	defer pa.mu.Unlock()
	return pa.applyDiffLocked(b, demo, force)
}

func (pa *PolicyApplier) applyDiffLocked(b store.ConfigBundle, demo bool, force bool) (applied []string, err error) {
	cfg := b.Config
	if err := ValidateModeConfig(cfg, demo); err != nil {
		return nil, err
	}
	// If watchdog failed over to a backup WAN interface, masquerade out that interface dynamically.
	effectiveBundle := b
	if pa.failoverIF != "" && IsSafeIFace(pa.failoverIF) && cfg.Mode == "dual-nic-gw" {
		effectiveBundle.Config.WANIFace = pa.failoverIF
	}

	now := time.Now()
	nftRules := RenderNftRuleset(effectiveBundle, now)
	nftSig := shaHex(nftRules)

	tcCmds := PlanTrafficShapingFull(cfg, b.Devices, b.VLANs, b.GuestConfig, b.GuestAllowed, now)
	var tcBuf strings.Builder
	for _, c := range tcCmds {
		tcBuf.WriteString(strings.Join(c, " "))
		tcBuf.WriteByte('\n')
	}
	tcSig := shaHex(tcBuf.String())

	dnsCore := fmt.Sprintf("%s|%s|%s|%s|%s|%s", cfg.Mode, cfg.LANIFace, cfg.LANIP, cfg.DHCPStart, cfg.DHCPEnd, cfg.DHCPLease)
	dnsCoreSig := shaHex(dnsCore)
	dnsConf := RenderDnsmasqConfig(b)
	blockMeta := ""
	if info, err := os.Stat(adblockHostsPath); err == nil {
		blockMeta = fmt.Sprintf("|%d:%d", info.ModTime().UnixNano(), info.Size())
	}
	dnsDynSig := shaHex(dnsConf + blockMeta + fmt.Sprintf("|paused=%v", IsAdblockPaused()))
	netMeta := fmt.Sprintf("%s|%s|%s|%s|%v|%v", cfg.Mode, cfg.LANIFace, cfg.LANCIDR, cfg.UpstreamGW, cfg.DNSUpstream, b.VLANs)
	netMetaSig := shaHex(netMeta)

	if force || pa.nftHash != nftSig {
		if err := ValidateAndApplyNft(nftRules, demo); err != nil {
			return applied, err
		}
		pa.nftHash = nftSig
		applied = append(applied, "nft")
	}

	var nmDeferredErr error
	oldLAN := pa.lanPrev
	if !demo && (force || pa.netMetaHash != netMetaSig || pa.guestEnabled != b.GuestConfig.Enabled) {
		isGW := cfg.Mode == "single-nic-gw" || cfg.Mode == "dual-nic-gw"
		if isGW || b.GuestConfig.Enabled {
			_ = exec.Command("sysctl", "-w", "net.ipv4.ip_forward=1").Run()
		} else {
			_ = exec.Command("sysctl", "-w", "net.ipv4.ip_forward=0").Run()
		}
		if isGW {
			if cfg.Mode == "single-nic-gw" && IsSafeIFace(cfg.LANIFace) {
				_ = exec.Command("sysctl", "-w",
					"net.ipv4.conf.all.send_redirects=0",
					"net.ipv4.conf."+cfg.LANIFace+".send_redirects=0",
				).Run()
			}
			if oldLAN != "" && oldLAN != cfg.LANIFace && pa.modePrev != "" && pa.modePrev != "host" {
				_ = RestoreDHCPviaNM(oldLAN, false)
			}
			applyVLANs(b.VLANs)
			for _, v := range b.VLANs {
				if v.Enabled && v.ID > 1 && v.ID <= 4094 && IsSafeIFace(v.Parent) {
					vName := fmt.Sprintf("%s.%d", v.Parent, v.ID)
					if len(vName) <= 15 {
						_ = exec.Command("sysctl", "-w", "net.ipv4.conf."+vName+".send_redirects=0").Run()
					}
				}
			}
			var nmErr error
			if cfg.Mode == "single-nic-gw" {
				nmErr = PersistStaticIPviaNM(cfg.LANIFace, cfg.LANCIDR, cfg.UpstreamGW, cfg.DNSUpstream, false)
			} else {
				nmErr = PersistStaticIPviaNM(cfg.LANIFace, cfg.LANCIDR, "", nil, false)
			}
			if nmErr != nil {
				nmDeferredErr = fmt.Errorf("network config: %w", nmErr)
			}
		} else if pa.modePrev != "" && pa.modePrev != "host" && oldLAN != "" {
			// Always proceed with tc/dnsmasq teardown even if modem DHCP is off or unplugged!
			if nmErr := RestoreDHCPviaNM(oldLAN, false); nmErr != nil {
				nmDeferredErr = fmt.Errorf("restore dhcp: %w", nmErr)
			}
		}
		pa.modePrev = cfg.Mode
		pa.lanPrev = cfg.LANIFace
		pa.cidrPrev = cfg.LANCIDR
		pa.netMetaHash = netMetaSig
		pa.guestEnabled = b.GuestConfig.Enabled
		applied = append(applied, "nm")
	}

	if force || pa.tcHash != tcSig {
		if oldLAN != "" && oldLAN != cfg.LANIFace && !demo {
			teardownQdiscs(oldLAN)
		}
		if err := ApplyTrafficShapingFull(cfg, b.Devices, b.VLANs, b.GuestConfig, b.GuestAllowed, demo); err != nil {
			if nmDeferredErr != nil {
				return applied, fmt.Errorf("%v; shaper: %w", nmDeferredErr, err)
			}
			return applied, fmt.Errorf("shaper: %w", err)
		}
		pa.tcHash = tcSig
		applied = append(applied, "tc")
	}

	if force || pa.dnsCoreHash != dnsCoreSig {
		if err := ApplyDnsmasq(b, demo); err != nil {
			if nmDeferredErr != nil {
				return applied, fmt.Errorf("%v; dnsmasq: %w", nmDeferredErr, err)
			}
			return applied, fmt.Errorf("dnsmasq: %w", err)
		}
		pa.dnsCoreHash = dnsCoreSig
		pa.dnsDynHash = dnsDynSig
		applied = append(applied, "dnsmasq-restart")
	} else if pa.dnsDynHash != dnsDynSig {
		if err := ApplyDnsmasq(b, demo); err != nil {
			if nmDeferredErr != nil {
				return applied, fmt.Errorf("%v; dnsmasq reload: %w", nmDeferredErr, err)
			}
			return applied, fmt.Errorf("dnsmasq reload: %w", err)
		}
		pa.dnsDynHash = dnsDynSig
		applied = append(applied, "dnsmasq-reload")
	}

	return applied, nmDeferredErr
}

// ReloadDnsmasqConfig safely validates and restarts ONLY portix-server dnsmasq via PID file.
func ReloadDnsmasqConfig(b store.ConfigBundle, demo bool) error {
	if demo || b.Config.Mode == "host" {
		return nil
	}
	return ApplyDnsmasq(b, demo)
}
