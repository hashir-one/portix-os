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

// ApplyDiff applies only subsystems whose rendered output actually changed.
func (pa *PolicyApplier) ApplyDiff(b store.ConfigBundle, demo bool, force bool) (applied []string, err error) {
	pa.mu.Lock()
	defer pa.mu.Unlock()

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
	dnsDynSig := shaHex(dnsConf)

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
			applyVLANs(b.VLANs)
			if cfg.Mode == "single-nic-gw" {
				_ = PersistStaticIPviaNM(cfg.LANIFace, cfg.LANCIDR, cfg.UpstreamGW, cfg.DNSUpstream, false)
			} else {
				_ = PersistStaticIPviaNM(cfg.LANIFace, cfg.LANCIDR, "", nil, false)
			}
		} else if pa.modePrev != "" && pa.modePrev != "host" && pa.lanPrev != "" {
			_ = RestoreDHCPviaNM(pa.lanPrev, false)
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
		if err := ReloadDnsmasqConfig(b, demo); err != nil {
			return applied, fmt.Errorf("dnsmasq reload: %w", err)
		}
		pa.dnsDynHash = dnsDynSig
		applied = append(applied, "dnsmasq-sighup")
	}

	return applied, nil
}

// ReloadDnsmasqConfig updates portix-server.conf atomically and sends SIGHUP instead of restarting!
func ReloadDnsmasqConfig(b store.ConfigBundle, demo bool) error {
	if demo || b.Config.Mode == "host" {
		return nil
	}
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
	// If dnsmasq isn't running yet, start it cleanly; otherwise SIGHUP reloads without drops
	if err := exec.Command("pkill", "-HUP", "-x", "dnsmasq").Run(); err != nil {
		return ApplyDnsmasq(b, demo)
	}
	return nil
}
