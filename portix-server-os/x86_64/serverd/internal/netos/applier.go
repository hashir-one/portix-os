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
	mu          sync.Mutex
	nftHash     string
	tcHash      string
	dnsCoreHash string // mode + interfaces + range + lease (requires restart)
	dnsDynHash  string // reservations + blocklist + rules (SIGHUP reload only!)
	modePrev    string
	lanPrev     string
	cidrPrev    string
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

	now := time.Now()
	nftRules := RenderNftRuleset(b, now)
	nftSig := shaHex(nftRules)

	tcCmds := PlanTrafficShaping(cfg, b.Devices, now)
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

	if force || pa.nftHash != nftSig {
		if err := ValidateAndApplyNft(nftRules, demo); err != nil {
			return applied, err
		}
		pa.nftHash = nftSig
		applied = append(applied, "nft")
	}

	if !demo && (force || pa.modePrev != cfg.Mode || pa.lanPrev != cfg.LANIFace || pa.cidrPrev != cfg.LANCIDR) {
		if cfg.Mode == "single-nic-gw" || cfg.Mode == "dual-nic-gw" {
			_ = exec.Command("sysctl", "-w", "net.ipv4.ip_forward=1").Run()
			if cfg.Mode == "single-nic-gw" && safeIFaceRe.MatchString(cfg.LANIFace) {
				_ = exec.Command("sysctl", "-w",
					"net.ipv4.conf.all.send_redirects=0",
					"net.ipv4.conf."+cfg.LANIFace+".send_redirects=0",
				).Run()
			}
			// Release old LAN interface back to DHCP if switching onto a different LAN NIC (e.g. dual -> single).
			if pa.lanPrev != "" && pa.lanPrev != cfg.LANIFace && pa.modePrev != "" && pa.modePrev != "host" {
				_ = RestoreDHCPviaNM(pa.lanPrev, false)
			}
			applyVLANs(b.VLANs)
			var nmErr error
			if cfg.Mode == "single-nic-gw" {
				nmErr = PersistStaticIPviaNM(cfg.LANIFace, cfg.LANCIDR, cfg.UpstreamGW, cfg.DNSUpstream, false)
			} else {
				nmErr = PersistStaticIPviaNM(cfg.LANIFace, cfg.LANCIDR, "", nil, false)
			}
			if nmErr != nil {
				return applied, fmt.Errorf("network config: %w", nmErr)
			}
		} else if pa.modePrev != "" && pa.modePrev != "host" && pa.lanPrev != "" {
			if nmErr := RestoreDHCPviaNM(pa.lanPrev, false); nmErr != nil {
				return applied, fmt.Errorf("restore dhcp: %w", nmErr)
			}
		}
		pa.modePrev = cfg.Mode
		pa.lanPrev = cfg.LANIFace
		pa.cidrPrev = cfg.LANCIDR
		applied = append(applied, "nm")
	}

	if force || pa.tcHash != tcSig {
		if err := ApplyTrafficShaping(cfg, b.Devices, demo); err != nil {
			return applied, fmt.Errorf("shaper: %w", err)
		}
		pa.tcHash = tcSig
		applied = append(applied, "tc")
	}

	if force || pa.dnsCoreHash != dnsCoreSig {
		if err := ApplyDnsmasq(b, demo); err != nil {
			return applied, fmt.Errorf("dnsmasq: %w", err)
		}
		pa.dnsCoreHash = dnsCoreSig
		pa.dnsDynHash = dnsDynSig
		applied = append(applied, "dnsmasq-restart")
	} else if pa.dnsDynHash != dnsDynSig {
		// Restart ONLY portix-server dnsmasq via PID file (--conf-file is NOT re-read on SIGHUP!).
		if err := ApplyDnsmasq(b, demo); err != nil {
			return applied, fmt.Errorf("dnsmasq reload: %w", err)
		}
		pa.dnsDynHash = dnsDynSig
		applied = append(applied, "dnsmasq-reload")
	}

	return applied, nil
}

// ReloadDnsmasqConfig safely validates and restarts ONLY portix-server dnsmasq via PID file.
// (dnsmasq does NOT re-read --conf-file on SIGHUP.)
func ReloadDnsmasqConfig(b store.ConfigBundle, demo bool) error {
	if demo || b.Config.Mode == "host" {
		return nil
	}
	return ApplyDnsmasq(b, demo)
}
