package ipv6

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Muhammedhashirm009/portix/internal/database"
	"github.com/Muhammedhashirm009/portix/internal/tunnel"
	"github.com/Muhammedhashirm009/portix/internal/validate"
)

const (
	StateNoIPv6          = "no_ipv6"
	StateOutboundOnly    = "outbound_only"
	StateBlockedInbound  = "blocked_inbound"
	StateReadyUnblocked  = "ready_unblocked"
	StateActive          = "active"
	StateFallbackTunnel  = "fallback_tunnel"
	StateError           = "error"

	defaultEnabledFlag   = "/etc/portix/ipv6-direct.enabled"
	defaultProbeFlag     = "/run/portix-ipv6-probe.active"
	defaultCFCIDRsPath   = "/etc/portix/cf-ips-v6.conf"
	defaultEdgeConfPath  = "/etc/nginx/http.d/portix-ipv6-edge.conf"
	defaultProbeConfPath = "/etc/nginx/http.d/zz-portix-v6probe.conf"
	defaultOriginCert    = "/etc/portix/ipv6-origin.crt"
	defaultOriginKey     = "/etc/portix/ipv6-origin.key"
	defaultSelfCert      = "/etc/portix/ipv6-selfsigned.crt"
	defaultSelfKey       = "/etc/portix/ipv6-selfsigned.key"
	defaultFirewallBin   = "/usr/local/bin/portixos-firewall"
)

// Fallback Cloudflare IPv6 CIDRs used if fetching https://www.cloudflare.com/ips-v6 fails.
var defaultCFIPv6CIDRs = []string{
	"2400:cb00::/32",
	"2606:4700::/32",
	"2803:f800::/32",
	"2405:b500::/32",
	"2405:8100::/32",
	"2a06:98c0::/29",
}

// HostnameStatus describes one ingress hostname's IPv6 opt-in status.
type HostnameStatus struct {
	Domain      string `json:"domain"`
	Target      string `json:"target"`
	Port        int    `json:"port"`
	AppType     string `json:"app_type"`
	IsPanel     bool   `json:"is_panel"`
	Eligible    bool   `json:"eligible"`
	IPv6Direct  bool   `json:"ipv6_direct"`
	IPv6LastIP  string `json:"ipv6_last_ip"`
}

// CertInfo describes non-secret metadata for the active IPv6 TLS certificate.
type CertInfo struct {
	Installed  bool     `json:"installed"`
	SelfSigned bool     `json:"self_signed"`
	CommonName string   `json:"common_name"`
	DNSNames   []string `json:"dns_names"`
	Issuer     string   `json:"issuer"`
	ExpiresAt  string   `json:"expires_at"`
	Expired    bool     `json:"expired"`
}

// Status is returned by GET /api/network/ipv6/status.
type Status struct {
	State          string           `json:"state"`
	Enabled        bool             `json:"enabled"`
	Interface      string           `json:"interface"`
	CurrentIPv6    string           `json:"current_ipv6"`
	Prefix         string           `json:"prefix"`
	LastIPv6       string           `json:"last_ipv6"`
	LastProbeAt    string           `json:"last_probe_at"`
	LastSyncAt     string           `json:"last_sync_at"`
	LastError      string           `json:"last_error"`
	HasOriginCert  bool             `json:"has_origin_cert"`
	CertInfo       CertInfo         `json:"cert_info"`
	CFConfigured   bool             `json:"cf_configured"`
	ZoneName       string           `json:"zone_name"`
	CFCIDRsCount   int              `json:"cf_cidrs_count"`
	ProbeLatencyMs int64            `json:"probe_latency_ms"`
	Hostnames      []HostnameStatus `json:"hostnames"`
	Rotations      []string         `json:"rotations"`
}

// Manager coordinates IPv6 detection, safe Cloudflare-proxied probing, AAAA DDNS,
// Cloudflare-only PORTIX_INPUT6 rules, Nginx front-door config, and automatic tunnel fallback.
type Manager struct {
	opMu sync.Mutex
	mu   sync.RWMutex

	tunnelMgr *tunnel.Manager

	// Paths (overridable in unit tests)
	enabledFlagPath  string
	probeFlagPath    string
	cfCIDRsPath      string
	edgeConfPath     string
	probeConfPath    string
	originCertPath   string
	originKeyPath    string
	selfCertPath     string
	selfKeyPath      string
	firewallBin      string

	nginxScanDirs    []string
	statusFilePath   string
	ipcSocketPath    string
	ipcListener      net.Listener

	// Runtime state
	state           string
	currentIface    string
	currentIPv6     string
	currentPrefix   string
	lastProbedPfx   string
	lastProbeAt     string
	lastSyncAt      string
	lastError       string
	lastLatencyMs   int64
	cfCIDRs         []string
	rotations       []string
	missingTicks    int
	failProbeTicks  int
	stopCh          chan struct{}

	// Replaceable hooks for testing
	detectIPv6Func func() (iface, ipv6, prefix string)
	outboundV6Func func() bool
	fetchCFCIDRs   func() ([]string, error)
	probeHTTPFunc  func(fqdn string) (string, int64, error)
	runCmd         func(name string, args ...string) (string, error)
	cfClientFunc   func() (client *tunnel.CloudflareClient, zoneName, appsTunnelID, panelDomain string)
}

var (
	defaultMgrMu sync.RWMutex
	defaultMgr   *Manager
)

// Init initializes and returns the singleton IPv6 manager (idempotent — never replaces an existing instance).
func Init(tm *tunnel.Manager) *Manager {
	defaultMgrMu.Lock()
	defer defaultMgrMu.Unlock()
	if defaultMgr != nil {
		return defaultMgr
	}
	defaultMgr = NewManager(tm)
	return defaultMgr
}

// Get returns the singleton IPv6 manager (initializing lazily if needed).
func Get(tm *tunnel.Manager) *Manager {
	defaultMgrMu.RLock()
	m := defaultMgr
	defaultMgrMu.RUnlock()
	if m != nil {
		return m
	}
	return Init(tm)
}

// NewManager creates an IPv6 manager with safe tunnel-always defaults.
func NewManager(tm *tunnel.Manager) *Manager {
	m := &Manager{
		tunnelMgr:       tm,
		enabledFlagPath: defaultEnabledFlag,
		probeFlagPath:   defaultProbeFlag,
		cfCIDRsPath:     defaultCFCIDRsPath,
		edgeConfPath:    defaultEdgeConfPath,
		probeConfPath:   defaultProbeConfPath,
		originCertPath:  defaultOriginCert,
		originKeyPath:   defaultOriginKey,
		selfCertPath:    defaultSelfCert,
		selfKeyPath:     defaultSelfKey,
		firewallBin:     defaultFirewallBin,
		nginxScanDirs:   []string{"/etc/nginx/http.d", "/etc/nginx/sites-enabled"},
		statusFilePath:  DefaultStatusFile,
		ipcSocketPath:   DefaultSocketPath,
		state:           StateNoIPv6,
		cfCIDRs:         append([]string(nil), defaultCFIPv6CIDRs...),
		stopCh:          make(chan struct{}),
	}
	m.detectIPv6Func = defaultDetectGlobalIPv6
	m.outboundV6Func = defaultCheckOutboundIPv6
	m.fetchCFCIDRs = fetchCloudflareIPv6CIDRs
	m.probeHTTPFunc = defaultProbeHTTPSOverIPv4
	m.runCmd = func(name string, args ...string) (string, error) {
		out, err := exec.Command(name, args...).CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}
	m.cfClientFunc = m.loadCFContextFromDB
	m.loadPersistedState()
	return m
}

func (m *Manager) loadCFContextFromDB() (*tunnel.CloudflareClient, string, string, string) {
	db := database.DB()
	if db == nil {
		return nil, "", "", ""
	}
	var token, accountID, zoneID, zoneName, appsID, panelDomain string
	_ = db.QueryRow(
		`SELECT COALESCE(api_token,''), COALESCE(account_id,''), COALESCE(zone_id,''), COALESCE(zone_name,''),
		        COALESCE(tunnel_apps_id,''), COALESCE(panel_domain,'')
		 FROM cloudflare_config WHERE id = 1`,
	).Scan(&token, &accountID, &zoneID, &zoneName, &appsID, &panelDomain)
	if token == "" || zoneID == "" {
		return nil, zoneName, appsID, panelDomain
	}
	return tunnel.NewCloudflareClient(token, accountID, zoneID, zoneName), zoneName, appsID, panelDomain
}

func (m *Manager) loadPersistedState() {
	if s := getSettingVal("ipv6_probe_state"); s != "" {
		m.state = s
	}
	m.lastProbeAt = getSettingVal("ipv6_probe_at")
	m.lastSyncAt = getSettingVal("ipv6_last_sync_at")
	m.lastError = getSettingVal("ipv6_last_error")
	m.lastProbedPfx = getSettingVal("ipv6_last_probed_prefix")
	if raw := getSettingVal("ipv6_rotations"); raw != "" {
		var r []string
		if json.Unmarshal([]byte(raw), &r) == nil {
			m.rotations = r
		}
	}
}

func getSettingVal(key string) string {
	db := database.DB()
	if db == nil {
		return ""
	}
	var v string
	_ = db.QueryRow("SELECT value FROM settings WHERE key = ?", key).Scan(&v)
	return v
}

func setSettingVal(key, val string) {
	db := database.DB()
	if db == nil {
		return
	}
	_, _ = db.Exec(
		"INSERT INTO settings (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value=excluded.value",
		key, val,
	)
}

func (m *Manager) isEnabled() bool {
	return getSettingVal("ipv6_direct_enabled") == "true"
}

func (m *Manager) recordRotationLocked(msg string) {
	entry := fmt.Sprintf("%s %s", time.Now().Format("2006-01-02 15:04:05"), msg)
	m.rotations = append([]string{entry}, m.rotations...)
	if len(m.rotations) > 10 {
		m.rotations = m.rotations[:10]
	}
	if b, err := json.Marshal(m.rotations); err == nil {
		setSettingVal("ipv6_rotations", string(b))
	}
}

func isIgnoredWANInterface(name string) bool {
	low := strings.ToLower(name)
	for _, pfx := range []string{"lo", "rndis", "usb", "docker", "br-", "veth", "tun", "tap", "virbr", "wg"} {
		if low == pfx || strings.HasPrefix(low, pfx) {
			return true
		}
	}
	return false
}

// isGlobalUnicastIPv6 reports whether ip is a routable public IPv6 (2000::/3, excluding ULA/link-local/v4-mapped).
func isGlobalUnicastIPv6(ip net.IP) bool {
	if ip == nil || ip.To4() != nil {
		return false
	}
	ip16 := ip.To16()
	if ip16 == nil || !ip.IsGlobalUnicast() {
		return false
	}
	// Reject ULA fc00::/7 and link-local fe80::/10 explicitly.
	if ip16[0]&0xfe == 0xfc || (ip16[0] == 0xfe && ip16[1]&0xc0 == 0x80) {
		return false
	}
	// Require 2000::/3 (global unicast allocation space).
	return ip16[0]&0xe0 == 0x20
}

type ipv6Candidate struct {
	iface     string
	ip        string
	prefix    string
	temporary bool
	deprecated bool
}

// parseProcIfInet6 parses Linux /proc/net/if_inet6 to respect temporary/deprecated/tentative flags.
func parseProcIfInet6(content string) []ipv6Candidate {
	var out []ipv6Candidate
	for _, raw := range strings.Split(content, "\n") {
		f := strings.Fields(raw)
		if len(f) < 6 || len(f[0]) != 32 {
			continue
		}
		ifname := f[5]
		if isIgnoredWANInterface(ifname) {
			continue
		}
		b, err := hex.DecodeString(f[0])
		if err != nil || len(b) != 16 {
			continue
		}
		ip := net.IP(b)
		if !isGlobalUnicastIPv6(ip) {
			continue
		}
		flags, _ := strconv.ParseUint(f[4], 16, 8)
		if flags&0x40 != 0 { // IFA_F_TENTATIVE
			continue
		}
		pfxLen64, _ := strconv.ParseUint(f[2], 16, 8)
		pfxLen := int(pfxLen64)
		if pfxLen <= 0 || pfxLen > 128 {
			pfxLen = 64
		}
		out = append(out, ipv6Candidate{
			iface:      ifname,
			ip:         ip.String(),
			prefix:     ipv6Prefix(ip, pfxLen),
			temporary:  flags&0x01 != 0, // IFA_F_TEMPORARY
			deprecated: flags&0x20 != 0, // IFA_F_DEPRECATED
		})
	}
	return pickBestCandidates(out)
}

func ipv6Prefix(ip net.IP, bits int) string {
	if bits > 64 {
		bits = 64
	}
	mask := net.CIDRMask(bits, 128)
	return fmt.Sprintf("%s/%d", ip.Mask(mask).String(), bits)
}

func pickBestCandidates(cands []ipv6Candidate) []ipv6Candidate {
	sort.SliceStable(cands, func(i, j int) bool {
		if cands[i].deprecated != cands[j].deprecated {
			return !cands[i].deprecated
		}
		if cands[i].temporary != cands[j].temporary {
			return !cands[i].temporary
		}
		return cands[i].iface < cands[j].iface
	})
	return cands
}

func defaultDetectGlobalIPv6() (string, string, string) {
	if b, err := os.ReadFile("/proc/net/if_inet6"); err == nil {
		if cands := parseProcIfInet6(string(b)); len(cands) > 0 && !cands[0].deprecated {
			return cands[0].iface, cands[0].ip, cands[0].prefix
		}
		return "", "", ""
	}
	// Portable fallback (e.g. non-Linux tests)
	ifcs, err := net.Interfaces()
	if err != nil {
		return "", "", ""
	}
	var cands []ipv6Candidate
	for _, ifc := range ifcs {
		if ifc.Flags&net.FlagUp == 0 || isIgnoredWANInterface(ifc.Name) {
			continue
		}
		addrs, _ := ifc.Addrs()
		for _, a := range addrs {
			ipn, ok := a.(*net.IPNet)
			if !ok || !isGlobalUnicastIPv6(ipn.IP) {
				continue
			}
			ones, _ := ipn.Mask.Size()
			cands = append(cands, ipv6Candidate{
				iface:  ifc.Name,
				ip:     ipn.IP.String(),
				prefix: ipv6Prefix(ipn.IP, ones),
			})
		}
	}
	if len(cands) == 0 {
		return "", "", ""
	}
	cands = pickBestCandidates(cands)
	return cands[0].iface, cands[0].ip, cands[0].prefix
}

func defaultCheckOutboundIPv6() bool {
	d := net.Dialer{Timeout: 4 * time.Second}
	conn, err := d.DialContext(context.Background(), "tcp6", "[2606:4700:4700::1111]:443")
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

func ParseIPv6CIDRList(raw string) []string {
	seen := map[string]bool{}
	var out []string
	for _, ln := range strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n") {
		ln = strings.TrimSpace(ln)
		if ln == "" || strings.HasPrefix(ln, "#") {
			continue
		}
		ip, ipnet, err := net.ParseCIDR(ln)
		if err != nil || ip.To4() != nil || ipnet == nil {
			continue
		}
		s := ipnet.String()
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

func fetchCloudflareIPv6CIDRs() ([]string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", "https://www.cloudflare.com/ips-v6", nil)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return nil, err
	}
	list := ParseIPv6CIDRList(string(b))
	if len(list) == 0 {
		return nil, fmt.Errorf("cloudflare ips-v6 response empty")
	}
	return list, nil
}

func defaultProbeHTTPSOverIPv4(fqdn string) (string, int64, error) {
	// Bypass hotspot/router DNS (which caches NXDOMAIN on newly created probe records).
	publicResolver := &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
			d := net.Dialer{Timeout: 3 * time.Second}
			for _, ns := range []string{"1.1.1.1:53", "8.8.8.8:53"} {
				if c, err := d.DialContext(ctx, "udp", ns); err == nil {
					return c, nil
				}
			}
			return d.DialContext(ctx, "udp", "1.1.1.1:53")
		},
	}
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	tr := &http.Transport{
		DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return dialer.DialContext(ctx, "tcp4", addr)
			}
			ips, rerr := publicResolver.LookupIP(ctx, "ip4", host)
			if rerr == nil && len(ips) > 0 {
				return dialer.DialContext(ctx, "tcp4", net.JoinHostPort(ips[0].String(), port))
			}
			// Fallback to system resolver if direct 1.1.1.1/8.8.8.8 UDP is blocked.
			return dialer.DialContext(ctx, "tcp4", addr)
		},
		DisableKeepAlives: true,
	}
	client := &http.Client{Transport: tr, Timeout: 8 * time.Second}
	start := time.Now()
	resp, err := client.Get("https://" + fqdn + "/.well-known/portix-v6probe")
	lat := time.Since(start).Milliseconds()
	if err != nil {
		return "", lat, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 256))
	if err != nil {
		return "", lat, err
	}
	if resp.StatusCode != http.StatusOK {
		return "", lat, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return strings.TrimSpace(string(b)), lat, nil
}

func (m *Manager) ensureCFCIDRsFile() ([]string, error) {
	if list, err := m.fetchCFCIDRs(); err == nil && len(list) > 0 {
		m.mu.Lock()
		m.cfCIDRs = list
		m.mu.Unlock()
	}
	m.mu.RLock()
	cidrs := append([]string(nil), m.cfCIDRs...)
	m.mu.RUnlock()
	if len(cidrs) == 0 {
		cidrs = append([]string(nil), defaultCFIPv6CIDRs...)
	}
	var b strings.Builder
	b.WriteString("# Portix managed Cloudflare official IPv6 CIDRs\n")
	for _, c := range cidrs {
		b.WriteString(c + "\n")
	}
	if err := os.MkdirAll(filepath.Dir(m.cfCIDRsPath), 0755); err != nil {
		return cidrs, err
	}
	tmp := m.cfCIDRsPath + ".tmp"
	if err := os.WriteFile(tmp, []byte(b.String()), 0644); err != nil {
		return cidrs, err
	}
	return cidrs, os.Rename(tmp, m.cfCIDRsPath)
}

func (m *Manager) ensureTLSCertPaths() (certPath, keyPath string, err error) {
	if st1, e1 := os.Stat(m.originCertPath); e1 == nil && !st1.IsDir() {
		if st2, e2 := os.Stat(m.originKeyPath); e2 == nil && !st2.IsDir() {
			return m.originCertPath, m.originKeyPath, nil
		}
	}
	if st1, e1 := os.Stat(m.selfCertPath); e1 == nil && !st1.IsDir() {
		if st2, e2 := os.Stat(m.selfKeyPath); e2 == nil && !st2.IsDir() {
			return m.selfCertPath, m.selfKeyPath, nil
		}
	}
	if err := generateSelfSignedCert(m.selfCertPath, m.selfKeyPath); err != nil {
		return "", "", err
	}
	return m.selfCertPath, m.selfKeyPath, nil
}

func generateSelfSignedCert(certPath, keyPath string) error {
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 62))
	if err != nil {
		return err
	}
	tmpl := x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: "portix-ipv6-origin"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(365 * 24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &priv.PublicKey, priv)
	if err != nil {
		return err
	}
	keyDER, err := x509.MarshalECPrivateKey(priv)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(certPath), 0755); err != nil {
		return err
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	if err := os.WriteFile(certPath, certPEM, 0644); err != nil {
		return err
	}
	return os.WriteFile(keyPath, keyPEM, 0600)
}

// SaveOriginCert validates and installs a user-provided Cloudflare Origin CA cert/key (for Full Strict TLS).
// Rolls back cert/key files if Nginx rejects the updated config.
func (m *Manager) SaveOriginCert(certPEM, keyPEM string) error {
	certPEM = strings.TrimSpace(certPEM)
	keyPEM = strings.TrimSpace(keyPEM)
	if certPEM == "" || keyPEM == "" {
		return fmt.Errorf("both certificate and private key PEM are required")
	}
	pair, err := tls.X509KeyPair([]byte(certPEM), []byte(keyPEM))
	if err != nil {
		return fmt.Errorf("invalid TLS certificate/key pair: %w", err)
	}
	if len(pair.Certificate) > 0 {
		if leaf, err := x509.ParseCertificate(pair.Certificate[0]); err == nil && time.Now().After(leaf.NotAfter) {
			return fmt.Errorf("certificate expired on %s", leaf.NotAfter.Format("2006-01-02"))
		}
	}
	if err := os.MkdirAll(filepath.Dir(m.originCertPath), 0755); err != nil {
		return err
	}
	prevCert, hadCert := os.ReadFile(m.originCertPath)
	prevKey, hadKey := os.ReadFile(m.originKeyPath)
	if err := os.WriteFile(m.originCertPath, []byte(certPEM+"\n"), 0644); err != nil {
		return err
	}
	if err := os.WriteFile(m.originKeyPath, []byte(keyPEM+"\n"), 0600); err != nil {
		return err
	}
	m.opMu.Lock()
	defer m.opMu.Unlock()
	if m.isEnabled() {
		if err := m.syncNginxEdgeLocked(nil, false); err != nil {
			if hadCert == nil {
				_ = os.WriteFile(m.originCertPath, prevCert, 0644)
			} else {
				_ = os.Remove(m.originCertPath)
			}
			if hadKey == nil {
				_ = os.WriteFile(m.originKeyPath, prevKey, 0600)
			} else {
				_ = os.Remove(m.originKeyPath)
			}
			return err
		}
	}
	_ = m.WriteStatusFile()
	return nil
}

// RemoveOriginCert removes a custom Origin CA cert/key and falls back cleanly to the self-signed cert.
func (m *Manager) RemoveOriginCert() error {
	_ = os.Remove(m.originCertPath)
	_ = os.Remove(m.originKeyPath)
	m.opMu.Lock()
	defer m.opMu.Unlock()
	if m.isEnabled() {
		if err := m.syncNginxEdgeLocked(nil, false); err != nil {
			return err
		}
	}
	_ = m.WriteStatusFile()
	return nil
}

func (m *Manager) readCertInfo() CertInfo {
	if m.hasOriginCert() {
		return parseCertInfoFile(m.originCertPath, true, false)
	}
	if st, err := os.Stat(m.selfCertPath); err == nil && !st.IsDir() {
		return parseCertInfoFile(m.selfCertPath, false, true)
	}
	return CertInfo{Installed: false, SelfSigned: true, DNSNames: []string{}}
}

func parseCertInfoFile(path string, installed, selfSigned bool) CertInfo {
	ci := CertInfo{Installed: installed, SelfSigned: selfSigned, DNSNames: []string{}}
	b, err := os.ReadFile(path)
	if err != nil {
		return ci
	}
	block, _ := pem.Decode(b)
	if block == nil {
		return ci
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return ci
	}
	ci.CommonName = cert.Subject.CommonName
	if len(cert.DNSNames) > 0 {
		ci.DNSNames = append([]string(nil), cert.DNSNames...)
	}
	ci.Issuer = cert.Issuer.CommonName
	ci.ExpiresAt = cert.NotAfter.Format("2006-01-02")
	ci.Expired = time.Now().After(cert.NotAfter)
	return ci
}

func (m *Manager) hasOriginCert() bool {
	st1, e1 := os.Stat(m.originCertPath)
	st2, e2 := os.Stat(m.originKeyPath)
	return e1 == nil && !st1.IsDir() && e2 == nil && !st2.IsDir()
}

func parseLocalTargetPort(target string) (int, bool) {
	t := strings.TrimSpace(target)
	if !strings.HasPrefix(t, "http://127.0.0.1:") && !strings.HasPrefix(t, "http://localhost:") {
		return 0, false
	}
	rest := strings.TrimPrefix(strings.TrimPrefix(t, "http://127.0.0.1:"), "http://localhost:")
	if idx := strings.IndexByte(rest, '/'); idx >= 0 {
		rest = rest[:idx]
	}
	p, err := strconv.Atoi(rest)
	if err != nil || p < 1 || p > 65535 {
		return 0, false
	}
	return p, true
}

func (m *Manager) listHostnames(panelDomain string) []HostnameStatus {
	db := database.DB()
	if db == nil {
		return []HostnameStatus{}
	}
	rows, err := db.Query(
		`SELECT domain, target, app_type, COALESCE(ipv6_direct,0), COALESCE(ipv6_last_ip,'')
		 FROM tunnel_ingress_rules WHERE enabled = 1 ORDER BY domain ASC`,
	)
	if err != nil {
		return []HostnameStatus{}
	}
	defer rows.Close()
	var list []HostnameStatus
	for rows.Next() {
		var h HostnameStatus
		var direct int
		if err := rows.Scan(&h.Domain, &h.Target, &h.AppType, &direct, &h.IPv6LastIP); err != nil {
			continue
		}
		h.IPv6Direct = direct != 0
		h.IsPanel = panelDomain != "" && strings.EqualFold(h.Domain, panelDomain)
		port, ok := parseLocalTargetPort(h.Target)
		h.Port = port
		h.Eligible = ok && !h.IsPanel && !strings.HasPrefix(strings.ToLower(h.Target), "ssh://")
		list = append(list, h)
	}
	if list == nil {
		list = []HostnameStatus{}
	}
	return list
}

// detectExistingIPv6Defaults checks existing Nginx configs (excluding skipPath) for [::]:80 or [::]:443 default_server.
// Prevents Alpine's stock /etc/nginx/http.d/default.conf from colliding with portix-ipv6-edge.conf.
func detectExistingIPv6Defaults(dirs []string, skipPath string) (has80, has443 bool) {
	skipClean := filepath.Clean(skipPath)
	for _, dir := range dirs {
		matches, err := filepath.Glob(filepath.Join(dir, "*.conf"))
		if err != nil {
			continue
		}
		for _, p := range matches {
			if filepath.Clean(p) == skipClean {
				continue
			}
			b, err := os.ReadFile(p)
			if err != nil {
				continue
			}
			for _, raw := range strings.Split(string(b), "\n") {
				ln := strings.TrimSpace(raw)
				if ln == "" || strings.HasPrefix(ln, "#") {
					continue
				}
				low := strings.ToLower(ln)
				if strings.HasPrefix(low, "listen ") && strings.Contains(low, "default_server") && strings.Contains(low, "[::]:") {
					if strings.Contains(low, "[::]:80") {
						has80 = true
					}
					if strings.Contains(low, "[::]:443") {
						has443 = true
					}
				}
			}
		}
	}
	return has80, has443
}

// RenderNginxEdgeConfig builds the dual-stack Nginx front-door config for opted-in hostnames only.
// Only emits default_server on [::]:80 or [::]:443 when no other Nginx config already owns it.
func RenderNginxEdgeConfig(hosts []HostnameStatus, cfCIDRs []string, certPath, keyPath string, emitDefault80, emitDefault443 bool) (string, error) {
	var b strings.Builder
	b.WriteString("# Portix managed — optional Direct IPv6 front-door (Cloudflare Proxied only)\n")
	if len(cfCIDRs) > 0 {
		for _, cidr := range cfCIDRs {
			b.WriteString("set_real_ip_from " + cidr + ";\n")
		}
		b.WriteString("real_ip_header CF-Connecting-IP;\n")
	}
	if emitDefault80 || emitDefault443 {
		b.WriteString("\nserver {\n")
		if emitDefault80 {
			b.WriteString("    listen [::]:80 default_server;\n")
		}
		if emitDefault443 {
			b.WriteString("    listen [::]:443 ssl default_server;\n")
			fmt.Fprintf(&b, "    ssl_certificate %s;\n", certPath)
			fmt.Fprintf(&b, "    ssl_certificate_key %s;\n", keyPath)
			b.WriteString("    ssl_protocols TLSv1.2 TLSv1.3;\n")
		}
		b.WriteString("    server_name _;\n")
		b.WriteString("    return 444;\n")
		b.WriteString("}\n")
	}

	for _, h := range hosts {
		if !h.IPv6Direct || !h.Eligible {
			continue
		}
		if err := validate.NginxSafe(h.Domain); err != nil {
			return "", fmt.Errorf("unsafe domain %q: %w", h.Domain, err)
		}
		if err := validate.PortNumber(h.Port); err != nil {
			return "", fmt.Errorf("invalid port %d for %s: %w", h.Port, h.Domain, err)
		}
		b.WriteString("\nserver {\n")
		b.WriteString("    listen [::]:80;\n")
		b.WriteString("    listen [::]:443 ssl;\n")
		fmt.Fprintf(&b, "    server_name %s;\n", h.Domain)
		fmt.Fprintf(&b, "    ssl_certificate %s;\n", certPath)
		fmt.Fprintf(&b, "    ssl_certificate_key %s;\n", keyPath)
		b.WriteString("    ssl_protocols TLSv1.2 TLSv1.3;\n")
		b.WriteString("    ssl_prefer_server_ciphers on;\n")
		b.WriteString("    client_max_body_size 100M;\n")
		b.WriteString("    location / {\n")
		fmt.Fprintf(&b, "        proxy_pass http://127.0.0.1:%d;\n", h.Port)
		b.WriteString("        proxy_http_version 1.1;\n")
		b.WriteString("        proxy_set_header Upgrade $http_upgrade;\n")
		b.WriteString("        proxy_set_header Connection \"upgrade\";\n")
		b.WriteString("        proxy_set_header Host $host;\n")
		b.WriteString("        proxy_set_header X-Real-IP $remote_addr;\n")
		b.WriteString("        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;\n")
		b.WriteString("        proxy_set_header X-Forwarded-Proto https;\n")
		b.WriteString("        proxy_read_timeout 86400;\n")
		b.WriteString("    }\n")
		b.WriteString("}\n")
	}
	return b.String(), nil
}

// syncNginxEdgeLocked writes & validates portix-ipv6-edge.conf.
// When overrideHosts is non-nil (and forceWrite is true), uses overrideHosts before DB/DNS flips (transactional apply).
func (m *Manager) syncNginxEdgeLocked(overrideHosts []HostnameStatus, forceWrite bool) error {
	hosts := overrideHosts
	if hosts == nil {
		_, _, _, panelDomain := m.cfClientFunc()
		hosts = m.listHostnames(panelDomain)
	}
	hasAny := false
	for _, h := range hosts {
		if h.IPv6Direct && h.Eligible {
			hasAny = true
			break
		}
	}
	if (!forceWrite && !m.isEnabled()) || !hasAny {
		if err := os.Remove(m.edgeConfPath); err != nil && !os.IsNotExist(err) {
			return err
		}
		_, _ = m.runCmd("nginx", "-s", "reload")
		return nil
	}
	certPath, keyPath, err := m.ensureTLSCertPaths()
	if err != nil {
		return err
	}
	m.mu.RLock()
	cidrs := append([]string(nil), m.cfCIDRs...)
	scanDirs := append([]string(nil), m.nginxScanDirs...)
	m.mu.RUnlock()
	has80, has443 := detectExistingIPv6Defaults(scanDirs, m.edgeConfPath)
	conf, err := RenderNginxEdgeConfig(hosts, cidrs, certPath, keyPath, !has80, !has443)
	if err != nil {
		return err
	}
	prev, hadPrev := os.ReadFile(m.edgeConfPath)
	if err := os.MkdirAll(filepath.Dir(m.edgeConfPath), 0755); err != nil {
		return err
	}
	if err := os.WriteFile(m.edgeConfPath, []byte(conf), 0644); err != nil {
		return err
	}
	if out, err := m.runCmd("nginx", "-t"); err != nil {
		if hadPrev == nil {
			_ = os.WriteFile(m.edgeConfPath, prev, 0644)
		} else {
			_ = os.Remove(m.edgeConfPath)
		}
		return fmt.Errorf("nginx -t failed (rolled back): %s", out)
	}
	if out, err := m.runCmd("nginx", "-s", "reload"); err != nil {
		if hadPrev == nil {
			_ = os.WriteFile(m.edgeConfPath, prev, 0644)
		} else {
			_ = os.Remove(m.edgeConfPath)
		}
		return fmt.Errorf("nginx reload failed (rolled back): %s", out)
	}
	return nil
}

func (m *Manager) applyFirewall() {
	if _, err := os.Stat(m.firewallBin); err == nil {
		_, _ = m.runCmd(m.firewallBin)
	}
}

// GetStatus returns the live snapshot for the Tunnels UI card.
func (m *Manager) GetStatus() Status {
	iface, ipv6, prefix := m.detectIPv6Func()
	cf, zoneName, _, panelDomain := m.cfClientFunc()

	m.mu.Lock()
	m.currentIface = iface
	m.currentIPv6 = ipv6
	m.currentPrefix = prefix
	if ipv6 == "" && !m.isEnabled() {
		m.state = StateNoIPv6
	}
	state := m.state
	lastProbe := m.lastProbeAt
	lastSync := m.lastSyncAt
	lastErr := m.lastError
	latMs := m.lastLatencyMs
	cidrsCnt := len(m.cfCIDRs)
	rots := append([]string(nil), m.rotations...)
	m.mu.Unlock()

	if rots == nil {
		rots = []string{}
	}
	return Status{
		State:          state,
		Enabled:        m.isEnabled(),
		Interface:      iface,
		CurrentIPv6:    ipv6,
		Prefix:         prefix,
		LastIPv6:       getSettingVal("ipv6_last_ip"),
		LastProbeAt:    lastProbe,
		LastSyncAt:     lastSync,
		LastError:      lastErr,
		HasOriginCert:  m.hasOriginCert(),
		CertInfo:       m.readCertInfo(),
		CFConfigured:   cf != nil && zoneName != "",
		ZoneName:       zoneName,
		CFCIDRsCount:   cidrsCnt,
		ProbeLatencyMs: latMs,
		Hostnames:      m.listHostnames(panelDomain),
		Rotations:      rots,
	}
}

// ProbeInbound performs a safe, self-cleaning Cloudflare-proxied IPv6 reachability test.
func (m *Manager) ProbeInbound() (Status, error) {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	return m.probeInboundLocked()
}

func (m *Manager) probeInboundLocked() (Status, error) {
	nowStr := time.Now().Format("2006-01-02 15:04:05")
	iface, ipv6, prefix := m.detectIPv6Func()
	m.mu.Lock()
	m.currentIface, m.currentIPv6, m.currentPrefix = iface, ipv6, prefix
	m.lastProbeAt = nowStr
	m.mu.Unlock()
	setSettingVal("ipv6_probe_at", nowStr)

	if ipv6 == "" {
		m.setState(StateNoIPv6, "No global non-temporary IPv6 address found on WAN interface")
		return m.GetStatus(), nil
	}
	if !m.outboundV6Func() {
		m.setState(StateOutboundOnly, "Global IPv6 present, but outbound IPv6 connectivity failed")
		return m.GetStatus(), nil
	}
	cf, zoneName, _, _ := m.cfClientFunc()
	if cf == nil || zoneName == "" {
		m.setState(StateOutboundOnly, "Outbound IPv6 works — configure Cloudflare API credentials to verify inbound access")
		return m.GetStatus(), nil
	}

	cidrs, _ := m.ensureCFCIDRsFile()
	certPath, keyPath, err := m.ensureTLSCertPaths()
	if err != nil {
		m.setState(StateError, "TLS cert prep failed: "+err.Error())
		return m.GetStatus(), err
	}
	nonceBytes := make([]byte, 12)
	_, _ = rand.Read(nonceBytes)
	nonce := "portix-v6-" + hex.EncodeToString(nonceBytes)
	probeHost := "portix-v6probe." + zoneName

	// Setup temp probe Nginx block & firewall flag (always cleaned up!)
	_ = os.MkdirAll(filepath.Dir(m.probeFlagPath), 0755)
	_ = os.WriteFile(m.probeFlagPath, []byte(nowStr+"\n"), 0644)
	m.applyFirewall()

	probeConf := fmt.Sprintf("# Portix temp IPv6 probe\nserver {\n    listen [::]:80;\n    listen [::]:443 ssl;\n    server_name %s;\n    ssl_certificate %s;\n    ssl_certificate_key %s;\n    location = /.well-known/portix-v6probe {\n        add_header Content-Type text/plain;\n        return 200 \"%s\";\n    }\n    location / { return 404; }\n}\n", probeHost, certPath, keyPath, nonce)
	_ = os.WriteFile(m.probeConfPath, []byte(probeConf), 0644)
	if out, err := m.runCmd("nginx", "-t"); err != nil {
		_ = os.Remove(m.probeConfPath)
		_ = os.Remove(m.probeFlagPath)
		m.applyFirewall()
		m.setState(StateError, "nginx -t failed for probe: "+out)
		return m.GetStatus(), err
	}
	_, _ = m.runCmd("nginx", "-s", "reload")

	var probeRecID string
	defer func() {
		if probeRecID != "" {
			_ = cf.DeleteDNSRecord(probeRecID)
		}
		_ = os.Remove(m.probeConfPath)
		_ = os.Remove(m.probeFlagPath)
		_, _ = m.runCmd("nginx", "-s", "reload")
		m.applyFirewall()
	}()

	rec, err := cf.UpsertAAAARecord(probeHost, ipv6, true, false)
	if err != nil {
		m.setState(StateError, "Failed to create temporary probe AAAA record: "+err.Error())
		return m.GetStatus(), err
	}
	probeRecID = rec.ID

	var lastErr error
	var latMs int64
	matched := false
	for attempt := 0; attempt < 4; attempt++ {
		sleepSec := attempt + 2 // 2s, 3s, 4s, 5s
		time.Sleep(time.Duration(sleepSec) * time.Second)
		body, lat, perr := m.probeHTTPFunc(probeHost)
		latMs = lat
		if perr == nil && body == nonce {
			matched = true
			break
		}
		if perr != nil {
			lastErr = perr
		} else {
			lastErr = fmt.Errorf("unexpected response body")
		}
	}

	m.mu.Lock()
	m.lastLatencyMs = latMs
	m.mu.Unlock()

	if !matched {
		isDNSMiss := lastErr != nil && (strings.Contains(strings.ToLower(lastErr.Error()), "no such host") ||
			strings.Contains(strings.ToLower(lastErr.Error()), "server misbehaving"))
		if isDNSMiss && !m.isEnabled() {
			msg := fmt.Sprintf("DNS propagation delayed for %s (%v) — tap Check IPv6 again", probeHost, lastErr)
			m.setState(StateOutboundOnly, msg)
			return m.GetStatus(), nil
		}
		m.mu.Lock()
		m.lastProbedPfx = prefix
		m.mu.Unlock()
		setSettingVal("ipv6_last_probed_prefix", prefix)
		msg := fmt.Sprintf("Inbound IPv6 from Cloudflare (%d CIDRs) did not reach this host (%v)", len(cidrs), lastErr)
		if m.isEnabled() {
			m.setState(StateActive, msg)
		} else {
			m.setState(StateBlockedInbound, msg)
		}
		return m.GetStatus(), nil
	}

	m.mu.Lock()
	m.lastProbedPfx = prefix
	m.mu.Unlock()
	setSettingVal("ipv6_last_probed_prefix", prefix)

	if m.isEnabled() {
		m.setState(StateActive, "")
	} else {
		m.setState(StateReadyUnblocked, "")
	}
	return m.GetStatus(), nil
}

func (m *Manager) setState(state, errMsg string) {
	m.mu.Lock()
	m.state = state
	m.lastError = errMsg
	m.mu.Unlock()
	setSettingVal("ipv6_probe_state", state)
	setSettingVal("ipv6_last_error", errMsg)
	_ = m.WriteStatusFile()
}

// Configure enables/disables Direct IPv6 for the chosen app hostnames (never stops cloudflared).
func (m *Manager) Configure(enabled bool, domains []string) (Status, error) {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	return m.configureLocked(enabled, domains)
}

// SetDomainDirect enables or disables Direct IPv6 (Cloudflare-proxied AAAA) for one app hostname
// while preserving Cloudflare Tunnel rules and all other opted-in hostnames.
func (m *Manager) SetDomainDirect(domain string, enable bool) (Status, error) {
	domain = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(domain), "."))
	if domain == "" {
		return m.GetStatus(), fmt.Errorf("domain is required")
	}
	m.opMu.Lock()
	defer m.opMu.Unlock()

	_, _, _, panelDomain := m.cfClientFunc()
	hosts := m.listHostnames(panelDomain)
	hadDomain := false
	found := false
	eligible := false
	nextDomains := make([]string, 0, len(hosts)+1)
	for _, h := range hosts {
		low := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(h.Domain), "."))
		if low == domain {
			found = true
			eligible = h.Eligible
			if h.IPv6Direct {
				hadDomain = true
			}
			continue
		}
		if h.IPv6Direct && h.Eligible {
			nextDomains = append(nextDomains, h.Domain)
		}
	}
	if enable {
		if !found {
			return m.GetStatus(), fmt.Errorf("hostname %s not found in tunnel ingress rules yet", domain)
		}
		if !eligible {
			return m.GetStatus(), fmt.Errorf("hostname %s is not eligible for Direct IPv6 (panel and SSH remain tunnel-only)", domain)
		}
		nextDomains = append(nextDomains, domain)
		return m.configureLocked(true, nextDomains)
	}
	if !hadDomain {
		return m.GetStatus(), nil
	}
	if len(nextDomains) == 0 {
		return m.revertAllLocked("Last Direct IPv6 site switched to Cloudflare Tunnel")
	}
	return m.configureLocked(true, nextDomains)
}

func (m *Manager) configureLocked(enabled bool, domains []string) (Status, error) {
	if !enabled {
		return m.revertAllLocked("Disabled by user — reverted to Cloudflare Tunnel")
	}

	cf, _, appsTunnelID, panelDomain := m.cfClientFunc()
	if cf == nil || appsTunnelID == "" {
		return m.GetStatus(), fmt.Errorf("Cloudflare API and apps tunnel must be configured first")
	}
	_, ipv6, prefix := m.detectIPv6Func()
	if ipv6 == "" {
		return m.GetStatus(), fmt.Errorf("no global IPv6 address available on WAN interface")
	}

	m.mu.RLock()
	curState := m.state
	m.mu.RUnlock()
	if curState != StateReadyUnblocked && curState != StateActive {
		return m.GetStatus(), fmt.Errorf("run Check IPv6 first — inbound IPv6 must be verified unblocked before enabling")
	}

	selected := map[string]bool{}
	for _, d := range domains {
		d = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(d), "."))
		if d != "" {
			selected[d] = true
		}
	}
	if len(selected) == 0 {
		return m.GetStatus(), fmt.Errorf("select at least one app hostname to route via Direct IPv6")
	}

	if _, err := m.ensureCFCIDRsFile(); err != nil {
		return m.GetStatus(), err
	}

	db := database.DB()
	hosts := m.listHostnames(panelDomain)
	candidateHosts := make([]HostnameStatus, len(hosts))
	eligibleSelected := 0
	for i, h := range hosts {
		candidateHosts[i] = h
		want := selected[strings.ToLower(h.Domain)] && h.Eligible
		candidateHosts[i].IPv6Direct = want
		if want {
			eligibleSelected++
		}
	}
	if eligibleSelected == 0 {
		return m.GetStatus(), fmt.Errorf("no eligible app hostnames matched (panel domain and SSH remain tunnel-only)")
	}

	// Transactional step 1: validate & reload Nginx front-door BEFORE switching any Cloudflare DNS records!
	prevEdge, hadPrevEdge := os.ReadFile(m.edgeConfPath)
	if err := m.syncNginxEdgeLocked(candidateHosts, true); err != nil {
		m.mu.Lock()
		m.lastError = err.Error()
		m.mu.Unlock()
		setSettingVal("ipv6_last_error", err.Error())
		_ = m.WriteStatusFile()
		return m.GetStatus(), err
	}

	// Transactional step 2: flip selected hostnames to proxied AAAA (and revert unselected ones to tunnel CNAME).
	changed := 0
	for _, h := range hosts {
		low := strings.ToLower(h.Domain)
		if selected[low] {
			if !h.Eligible {
				continue
			}
			if _, err := cf.UpsertAAAARecord(h.Domain, ipv6, true, true); err != nil {
				if changed == 0 {
					// Restore previous Nginx edge config if zero DNS records were modified.
					if hadPrevEdge == nil {
						_ = os.WriteFile(m.edgeConfPath, prevEdge, 0644)
					} else {
						_ = os.Remove(m.edgeConfPath)
					}
					_, _ = m.runCmd("nginx", "-s", "reload")
				}
				return m.GetStatus(), fmt.Errorf("%s: %w", h.Domain, err)
			}
			_, _ = db.Exec("UPDATE tunnel_ingress_rules SET ipv6_direct = 1, ipv6_last_ip = ? WHERE domain = ?", ipv6, h.Domain)
			changed++
		} else if h.IPv6Direct {
			_, _ = cf.RevertToTunnelCNAME(h.Domain, appsTunnelID, h.IPv6LastIP)
			_, _ = db.Exec("UPDATE tunnel_ingress_rules SET ipv6_direct = 0, ipv6_last_ip = '' WHERE domain = ?", h.Domain)
		}
	}

	setSettingVal("ipv6_direct_enabled", "true")
	setSettingVal("ipv6_last_ip", ipv6)
	nowStr := time.Now().Format("2006-01-02 15:04:05")
	setSettingVal("ipv6_last_sync_at", nowStr)
	m.mu.Lock()
	m.lastSyncAt = nowStr
	m.currentIPv6 = ipv6
	m.currentPrefix = prefix
	m.missingTicks = 0
	m.failProbeTicks = 0
	m.recordRotationLocked(fmt.Sprintf("Enabled on %d hostname(s) -> %s", changed, ipv6))
	m.mu.Unlock()

	_ = os.MkdirAll(filepath.Dir(m.enabledFlagPath), 0755)
	_ = os.WriteFile(m.enabledFlagPath, []byte(nowStr+"\n"), 0644)
	m.applyFirewall()
	m.setState(StateActive, "")
	return m.GetStatus(), nil
}

// RevertAll switches all opted-in hostnames safely back to Cloudflare Tunnel CNAMEs and closes 80/443.
func (m *Manager) RevertAll(reason string) (Status, error) {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	return m.revertAllLocked(reason)
}

func (m *Manager) revertAllLocked(reason string) (Status, error) {
	cf, _, appsTunnelID, panelDomain := m.cfClientFunc()
	hosts := m.listHostnames(panelDomain)
	db := database.DB()
	var firstErr error
	for _, h := range hosts {
		if !h.IPv6Direct {
			continue
		}
		if cf != nil && appsTunnelID != "" {
			if _, err := cf.RevertToTunnelCNAME(h.Domain, appsTunnelID, h.IPv6LastIP); err != nil && firstErr == nil {
				firstErr = err
			}
		}
		_, _ = db.Exec("UPDATE tunnel_ingress_rules SET ipv6_direct = 0, ipv6_last_ip = '' WHERE domain = ?", h.Domain)
	}
	setSettingVal("ipv6_direct_enabled", "false")
	_ = os.Remove(m.enabledFlagPath)
	_ = m.syncNginxEdgeLocked(nil, false)
	m.applyFirewall()
	nextState := StateNoIPv6
	if _, v6, _ := m.detectIPv6Func(); v6 != "" {
		nextState = StateFallbackTunnel
	}
	m.mu.Lock()
	m.recordRotationLocked(reason)
	m.mu.Unlock()
	m.setState(nextState, reason)
	return m.GetStatus(), firstErr
}

// StartWatcher runs a lightweight 15s local netlink loop (zero DNS calls on IPv4-only home modems)
// and publishes local non-secret status + a root-only Unix IPC socket for portixos-ui.
func (m *Manager) StartWatcher() {
	// Self-heal missing edge config after upgrades (e.g. v1.1.11 duplicate default_server rollback).
	if m.isEnabled() {
		if _, err := os.Stat(m.edgeConfPath); os.IsNotExist(err) {
			m.opMu.Lock()
			if err := m.syncNginxEdgeLocked(nil, false); err != nil {
				log.Printf("[ipv6] startup self-heal failed: %v", err)
			} else {
				log.Printf("[ipv6] startup self-heal restored %s", m.edgeConfPath)
				m.applyFirewall()
			}
			m.opMu.Unlock()
		}
	}
	_ = m.WriteStatusFile()
	m.StartIPCServer()
	go func() {
		tk := time.NewTicker(15 * time.Second)
		defer tk.Stop()
		for {
			select {
			case <-m.stopCh:
				return
			case <-tk.C:
				m.watcherTick()
			}
		}
	}()
}

// Stop stops the background watcher goroutine and local IPC socket.
func (m *Manager) Stop() {
	m.stopIPCServer()
	select {
	case <-m.stopCh:
	default:
		close(m.stopCh)
	}
}

func (m *Manager) watcherTick() {
	defer func() { _ = m.WriteStatusFile() }()
	iface, ipv6, prefix := m.detectIPv6Func()
	m.mu.Lock()
	m.currentIface, m.currentIPv6, m.currentPrefix = iface, ipv6, prefix
	lastProbed := m.lastProbedPfx
	m.mu.Unlock()

	if !m.isEnabled() {
		if ipv6 == "" {
			return
		}
		// Only auto-probe once when a brand-new global IPv6 prefix appears (never spams home modems).
		if prefix != "" && prefix != lastProbed {
			cf, zone, _, _ := m.cfClientFunc()
			if cf != nil && zone != "" {
				log.Printf("[ipv6] New global IPv6 prefix %s detected on %s — running non-disruptive inbound check...", prefix, iface)
				_, _ = m.ProbeInbound()
			}
		}
		return
	}

	// Active mode: watch for IPv6 loss or prefix rotation.
	if ipv6 == "" {
		m.mu.Lock()
		m.missingTicks++
		ticks := m.missingTicks
		m.mu.Unlock()
		if ticks >= 6 { // ~90s without global IPv6 -> auto-revert to tunnel
			log.Printf("[ipv6] Global IPv6 absent for ~90s — auto-reverting to Cloudflare Tunnel")
			_, _ = m.RevertAll("Auto-reverted to tunnel: global IPv6 disappeared")
		}
		return
	}

	m.mu.Lock()
	m.missingTicks = 0
	m.mu.Unlock()

	lastIP := getSettingVal("ipv6_last_ip")
	if lastIP == ipv6 {
		return
	}

	m.opMu.Lock()
	defer m.opMu.Unlock()
	cf, _, _, panelDomain := m.cfClientFunc()
	if cf == nil {
		return
	}
	hosts := m.listHostnames(panelDomain)
	db := database.DB()
	updated := 0
	for _, h := range hosts {
		if !h.IPv6Direct || !h.Eligible {
			continue
		}
		if _, err := cf.UpsertAAAARecord(h.Domain, ipv6, true, true); err != nil {
			log.Printf("[ipv6] Prefix rotation DDNS update failed for %s: %v", h.Domain, err)
			continue
		}
		_, _ = db.Exec("UPDATE tunnel_ingress_rules SET ipv6_last_ip = ? WHERE domain = ?", ipv6, h.Domain)
		updated++
	}
	if updated > 0 {
		nowStr := time.Now().Format("2006-01-02 15:04:05")
		setSettingVal("ipv6_last_ip", ipv6)
		setSettingVal("ipv6_last_sync_at", nowStr)
		m.mu.Lock()
		m.lastSyncAt = nowStr
		m.recordRotationLocked(fmt.Sprintf("Prefix rotated %s -> %s (%d host(s))", lastIP, ipv6, updated))
		m.mu.Unlock()
		// Verify new prefix is still unblocked; revert cleanly if 3 consecutive failures.
		st, _ := m.probeInboundLocked()
		if st.State == StateBlockedInbound {
			m.mu.Lock()
			m.failProbeTicks++
			ft := m.failProbeTicks
			m.mu.Unlock()
			if ft >= 3 {
				_, _ = m.revertAllLocked("Auto-reverted to tunnel: rotated IPv6 prefix blocked inbound")
			}
		} else {
			m.mu.Lock()
			m.failProbeTicks = 0
			m.mu.Unlock()
		}
	}
}
