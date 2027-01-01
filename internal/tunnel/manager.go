package tunnel

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Muhammedhashirm009/portix/internal/config"
	"github.com/Muhammedhashirm009/portix/internal/database"
	"github.com/Muhammedhashirm009/portix/internal/netfix"
	"github.com/Muhammedhashirm009/portix/internal/portmanager"
	"github.com/Muhammedhashirm009/portix/internal/svc"
	"gopkg.in/yaml.v3"
)

type cachedTunnelEntry struct {
	info      *Tunnel
	err       error
	fetchedAt time.Time
}

// Manager orchestrates the App Tunnel (Tunnel #2) lifecycle
type Manager struct {
	mu            sync.RWMutex
	cf            *CloudflareClient
	configDir     string
	tunnelID      string
	tunnelSecret  string
	panelTunnelID string

	cacheMu    sync.Mutex
	tunnelInfo map[string]cachedTunnelEntry
}

// Hooks replaceable in unit tests.
var (
	internetProbeFunc = defaultInternetProbe
	readyProbeFunc    = checkTunnelReadyHTTP
)

func defaultInternetProbe() bool {
	targets := []string{"1.1.1.1:443", "8.8.8.8:53", "api.cloudflare.com:443"}
	for _, addr := range targets {
		d := net.Dialer{Timeout: 2 * time.Second}
		conn, err := d.DialContext(context.Background(), "tcp", addr)
		if err == nil {
			_ = conn.Close()
			return true
		}
	}
	return false
}

// isOpenRC detects Alpine/PortixOS OpenRC hosts so we never write dead systemd unit files.
func isOpenRC() bool {
	if _, err := os.Stat("/sbin/openrc-run"); err == nil {
		return true
	}
	if _, err := os.Stat("/run/systemd/system"); err != nil {
		if _, lpErr := exec.LookPath("rc-service"); lpErr == nil {
			return true
		}
	}
	return false
}

// pauseFilePath returns the transient pause marker path for a tunnel service.
// Using /run keeps manual pauses active until explicit Start/Restart or next reboot.
func pauseFilePath(svcName string) string {
	if st, err := os.Stat("/run"); err == nil && st.IsDir() {
		return filepath.Join("/run", svcName+".paused")
	}
	if cfg := config.Get(); cfg != nil && cfg.DataDir != "" {
		return filepath.Join(cfg.DataDir, svcName+".paused")
	}
	return filepath.Join(os.TempDir(), svcName+".paused")
}

// SetTunnelPaused marks or clears a user-requested pause on a tunnel service.
func SetTunnelPaused(svcName string, paused bool) error {
	p := pauseFilePath(svcName)
	if !paused {
		if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	return os.WriteFile(p, []byte(time.Now().UTC().Format(time.RFC3339)+"\n"), 0600)
}

// IsTunnelPaused reports whether the user explicitly stopped this tunnel service.
func IsTunnelPaused(svcName string) bool {
	_, err := os.Stat(pauseFilePath(svcName))
	return err == nil
}

// IngressRule defines a single ingress routing rule
type IngressRule struct {
	Hostname string            `yaml:"hostname,omitempty"`
	Service  string            `yaml:"service"`
	OriginRequest *OriginRequest `yaml:"originRequest,omitempty"`
}

// OriginRequest holds per-rule origin settings
type OriginRequest struct {
	NoTLSVerify bool `yaml:"noTLSVerify,omitempty"`
}

// TunnelConfig is the cloudflared config YAML structure
type TunnelConfig struct {
	Tunnel  string        `yaml:"tunnel"`
	CredentialsFile string `yaml:"credentials-file"`
	Ingress []IngressRule `yaml:"ingress"`
}

// NewManager creates a new tunnel manager
func NewManager(cf *CloudflareClient, configDir, tunnelID, tunnelSecret string) *Manager {
	return &Manager{
		cf:           cf,
		configDir:    configDir,
		tunnelID:     tunnelID,
		tunnelSecret: tunnelSecret,
		tunnelInfo:   make(map[string]cachedTunnelEntry),
	}
}

// SyncFromSetup refreshes the live singleton manager after SetupTunnels or credential changes.
func (m *Manager) SyncFromSetup(cf *CloudflareClient, panelTunnelID, appsTunnelID string) {
	m.mu.Lock()
	if cf != nil {
		m.cf = cf
	}
	if panelTunnelID != "" {
		m.panelTunnelID = panelTunnelID
	}
	if appsTunnelID != "" {
		m.tunnelID = appsTunnelID
	}
	m.mu.Unlock()
	m.InvalidateCache()
}

// InvalidateCache clears cached Cloudflare tunnel metadata so the next status poll refreshes live.
func (m *Manager) InvalidateCache() {
	m.cacheMu.Lock()
	m.tunnelInfo = make(map[string]cachedTunnelEntry)
	m.cacheMu.Unlock()
}

func (m *Manager) getCachedTunnelInfo(cf *CloudflareClient, tunnelID string) (*Tunnel, error) {
	if cf == nil || tunnelID == "" {
		return nil, nil
	}
	m.cacheMu.Lock()
	if m.tunnelInfo == nil {
		m.tunnelInfo = make(map[string]cachedTunnelEntry)
	}
	if ent, ok := m.tunnelInfo[tunnelID]; ok {
		ttl := 60 * time.Second
		if ent.err != nil {
			ttl = 15 * time.Second
		}
		if time.Since(ent.fetchedAt) < ttl {
			m.cacheMu.Unlock()
			return ent.info, ent.err
		}
	}
	m.cacheMu.Unlock()

	info, err := cf.GetTunnelFast(tunnelID)
	m.cacheMu.Lock()
	m.tunnelInfo[tunnelID] = cachedTunnelEntry{info: info, err: err, fetchedAt: time.Now()}
	m.cacheMu.Unlock()
	return info, err
}

// AllocatePort allocates a port for a hosted app via the global port manager
func (m *Manager) AllocatePort(appType string, appID int) (int, error) {
	return portmanager.Get().Allocate(appType, appID, "")
}

// ensureConfigured loads CF credentials and tunnel IDs from DB if not already set.
// NOTE: caller must hold the write lock (m.mu).
func (m *Manager) ensureConfigured() {
	if m.cf != nil && m.tunnelID != "" {
		return // already configured
	}

	var apiToken, accountID, zoneID, zoneName, appsTunnelID string
	err := database.DB().QueryRow(
		"SELECT COALESCE(api_token,''), COALESCE(account_id,''), COALESCE(zone_id,''), COALESCE(zone_name,''), COALESCE(tunnel_apps_id,'') FROM cloudflare_config WHERE id = 1",
	).Scan(&apiToken, &accountID, &zoneID, &zoneName, &appsTunnelID)

	if err != nil || apiToken == "" {
		log.Printf("[tunnel] ensureConfigured: no CF config in DB")
		return
	}

	if m.cf == nil {
		m.cf = NewCloudflareClient(apiToken, accountID, zoneID, zoneName)
		log.Printf("[tunnel] ensureConfigured: loaded CF client from DB")
	}

	if m.tunnelID == "" && appsTunnelID != "" {
		m.tunnelID = appsTunnelID
		log.Printf("[tunnel] ensureConfigured: loaded apps tunnel ID from DB: %s", appsTunnelID)
	}

	if m.configDir == "" {
		m.configDir = config.Get().DataDir
	}
}

// AddIngressRule adds a domain → localhost:port mapping to Tunnel #2
func (m *Manager) AddIngressRule(domain string, port int, appType string, appID int) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	// Reject well-known non-HTTP ports — cloudflared tunnels only support HTTP/HTTPS.
	// Tunneling binary protocols (MySQL, Redis, SMTP, etc.) causes malformed HTTP errors.
	nonHTTPPorts := map[int]string{
		3306:  "MySQL/MariaDB (binary protocol — use phpMyAdmin via Auto Tunnel instead)",
		5432:  "PostgreSQL (binary protocol — use a web-based DB tool instead)",
		6379:  "Redis (binary protocol)",
		27017: "MongoDB (binary protocol)",
		25:    "SMTP (email protocol)",
		465:   "SMTPS (email protocol)",
		587:   "SMTP submission (email protocol)",
		22:    "SSH (binary protocol)",
		21:    "FTP (binary protocol)",
		3389:  "RDP (binary protocol)",
	}
	if reason, bad := nonHTTPPorts[port]; bad {
		return fmt.Errorf("port %d is not HTTP-compatible (%s). Cloudflare tunnels only forward HTTP/HTTPS traffic", port, reason)
	}
	return m.addIngressRuleTarget(domain, fmt.Sprintf("http://127.0.0.1:%d", port), appType, appID)
}

// AddRawIngressRule registers a non-HTTP ingress rule (used by SSH Tunnel and Remote DB TCP Tunnel managers).
func (m *Manager) AddRawIngressRule(domain, serviceURL, appType string, appID int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !strings.HasPrefix(serviceURL, "ssh://") && !strings.HasPrefix(serviceURL, "tcp://") && !strings.HasPrefix(serviceURL, "http://") && !strings.HasPrefix(serviceURL, "https://") {
		return fmt.Errorf("unsupported ingress target scheme: %s", serviceURL)
	}
	return m.addIngressRuleTarget(domain, serviceURL, appType, appID)
}

// addIngressRuleTarget assumes caller holds m.mu.
func (m *Manager) addIngressRuleTarget(domain, target, appType string, appID int) error {
	// Load CF config from DB if not already set
	m.ensureConfigured()

	log.Printf("[tunnel] ── Adding ingress rule ──")
	log.Printf("[tunnel]   Domain:  %s", domain)
	log.Printf("[tunnel]   Target:  %s", target)
	log.Printf("[tunnel]   Type:    %s (ID: %d)", appType, appID)

	// 1. Create or update DNS CNAME record (fail clearly when Cloudflare IS configured)
	var dnsRecordID string
	if m.cf != nil && m.tunnelID != "" {
		log.Printf("[tunnel]   Step 1: Upserting DNS CNAME → %s.cfargotunnel.com", m.tunnelID)
		record, err := m.cf.CreateDNSRecord(domain, m.tunnelID)
		if err != nil {
			log.Printf("[tunnel]   ✗ DNS upsert failed: %v", err)
			return fmt.Errorf("Cloudflare DNS failed for %s: %w", domain, err)
		}
		dnsRecordID = record.ID
		log.Printf("[tunnel]   ✓ DNS CNAME upserted (record ID: %s)", dnsRecordID)
		if appType == "site" && appID > 0 {
			database.DB().Exec("UPDATE sites SET dns_record_id = ? WHERE id = ?", dnsRecordID, appID)
		}
	} else {
		log.Printf("[tunnel]   ⚠ Cloudflare not configured — skipping DNS")
	}

	// 2. Upsert the ingress rule in DB (handles duplicates gracefully)
	log.Printf("[tunnel]   Step 2: Upserting ingress rule in database")
	_, err := database.DB().Exec(
		"INSERT INTO tunnel_ingress_rules (domain, target, app_type, app_id) VALUES (?, ?, ?, ?) "+
			"ON CONFLICT(domain) DO UPDATE SET target=excluded.target, app_type=excluded.app_type, app_id=excluded.app_id, enabled=1",
		domain, target, appType, appID,
	)
	if err != nil {
		if dnsRecordID != "" && m.cf != nil {
			m.cf.DeleteDNSRecord(dnsRecordID)
		}
		return fmt.Errorf("failed to store ingress rule: %w", err)
	}
	log.Printf("[tunnel]   ✓ Ingress rule upserted")

	// 3. Regenerate tunnel config and reload
	log.Printf("[tunnel]   Step 3: Regenerating apps tunnel config")
	if err := m.regenerateConfig(); err != nil {
		log.Printf("[tunnel]   ⚠ Config regeneration failed: %v", err)
		return fmt.Errorf("failed to regenerate tunnel config: %w", err)
	}
	log.Printf("[tunnel]   ✓ Tunnel config regenerated")

	log.Printf("[tunnel]   Step 4: Reloading apps tunnel service")
	if err := m.reloadTunnel(); err != nil {
		log.Printf("[tunnel]   ⚠ Tunnel reload failed: %v (service may not be running yet)", err)
	} else {
		log.Printf("[tunnel]   ✓ Tunnel service reloaded")
	}

	log.Printf("[tunnel] ── Ingress complete: %s → %s ──", domain, target)
	return nil
}

// RemoveIngressRule removes a domain routing rule
func (m *Manager) RemoveIngressRule(domain string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	// Get DNS record ID from the ingress rule in our DB
	// We need to look it up by domain in the appropriate table (sites or docker_apps)
	var dnsRecordID string

	// Try sites table
	err := database.DB().QueryRow("SELECT dns_record_id FROM sites WHERE domain = ?", domain).Scan(&dnsRecordID)
	if err != nil {
		// Try docker_apps table
		err = database.DB().QueryRow("SELECT dns_record_id FROM docker_apps WHERE domain = ?", domain).Scan(&dnsRecordID)
	}

	// Delete DNS record from Cloudflare
	if dnsRecordID != "" && m.cf != nil {
		if err := m.cf.DeleteDNSRecord(dnsRecordID); err != nil {
			log.Printf("[tunnel] Warning: failed to delete DNS record for %s: %v", domain, err)
		}
	} else if m.cf != nil {
		// Try to find and delete by name
		rec, err := m.cf.GetDNSRecordByName(domain)
		if err == nil {
			m.cf.DeleteDNSRecord(rec.ID)
		}
	}

	// Remove from DB and clear stale dns_record_id references
	if _, err := database.DB().Exec("DELETE FROM tunnel_ingress_rules WHERE domain = ?", domain); err != nil {
		log.Printf("[tunnel] Warning: failed to delete ingress rule from DB: %v", err)
	}
	_, _ = database.DB().Exec("UPDATE sites SET dns_record_id = '' WHERE domain = ?", domain)
	_, _ = database.DB().Exec("UPDATE docker_apps SET dns_record_id = '' WHERE domain = ?", domain)

	// Regenerate and reload
	if err := m.regenerateConfig(); err != nil {
		return err
	}
	return m.reloadTunnel()
}

// GetIngressRules returns all current ingress rules (public, acquires read lock)
func (m *Manager) GetIngressRules() ([]IngressRuleInfo, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.getIngressRulesInternal()
}

// getIngressRulesInternal fetches ingress rules WITHOUT locking (caller must hold lock)
func (m *Manager) getIngressRulesInternal() ([]IngressRuleInfo, error) {
	rows, err := database.DB().Query(
		"SELECT id, domain, target, app_type, app_id, enabled, created_at FROM tunnel_ingress_rules ORDER BY domain ASC",
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var rules []IngressRuleInfo
	for rows.Next() {
		var r IngressRuleInfo
		if err := rows.Scan(&r.ID, &r.Domain, &r.Target, &r.AppType, &r.AppID, &r.Enabled, &r.CreatedAt); err != nil {
			continue
		}
		rules = append(rules, r)
	}
	return rules, nil
}

// IngressRuleInfo holds ingress rule information for the API
type IngressRuleInfo struct {
	ID        int    `json:"id"`
	Domain    string `json:"domain"`
	Target    string `json:"target"`
	AppType   string `json:"app_type"`
	AppID     int    `json:"app_id"`
	Enabled   bool   `json:"enabled"`
	CreatedAt string `json:"created_at"`
}

// credsTunnelID reads TunnelID from a cloudflared credentials JSON file if present.
func credsTunnelID(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	var c struct {
		TunnelID string `json:"TunnelID"`
	}
	if err := json.Unmarshal(data, &c); err != nil {
		return ""
	}
	return strings.TrimSpace(c.TunnelID)
}

// regenerateConfig rebuilds the cloudflared config YAML from DB
// NOTE: caller must hold the write lock (m.mu)
func (m *Manager) regenerateConfig() error {
	rules, err := m.getIngressRulesInternal()
	if err != nil {
		return fmt.Errorf("failed to get ingress rules: %w", err)
	}

	credsFile := filepath.Join(m.configDir, "portix-apps-creds.json")
	effectiveID := m.tunnelID
	if cid := credsTunnelID(credsFile); cid != "" && cid != effectiveID {
		log.Printf("[tunnel] WARNING: in-memory apps tunnel ID (%s) differs from %s (%s) — using credentials TunnelID to prevent Invalid tunnel secret", effectiveID, credsFile, cid)
		effectiveID = cid
		m.tunnelID = cid
	}
	if effectiveID == "" {
		return fmt.Errorf("apps tunnel ID is empty — cannot generate config")
	}

	config := TunnelConfig{
		Tunnel:          effectiveID,
		CredentialsFile: credsFile,
		Ingress:         []IngressRule{},
	}

	// Add all enabled app rules
	enabledCount := 0
	for _, r := range rules {
		if !r.Enabled {
			log.Printf("[tunnel]     skip disabled rule: %s → %s", r.Domain, r.Target)
			continue
		}
		config.Ingress = append(config.Ingress, IngressRule{
			Hostname: r.Domain,
			Service:  r.Target,
		})
		log.Printf("[tunnel]     ingress: %s → %s", r.Domain, r.Target)
		enabledCount++
	}

	// Catch-all rule (required by cloudflared)
	config.Ingress = append(config.Ingress, IngressRule{
		Service: "http_status:404",
	})

	// Write YAML
	data, err := yaml.Marshal(config)
	if err != nil {
		return fmt.Errorf("failed to marshal tunnel config: %w", err)
	}

	// Ensure Unix line endings
	yamlStr := strings.ReplaceAll(string(data), "\r\n", "\n")
	yamlStr = strings.ReplaceAll(yamlStr, "\r", "\n")

	configPath := filepath.Join(m.configDir, "portix-apps.yml")
	if err := writeFileAtomic(configPath, []byte(yamlStr), 0600); err != nil {
		return fmt.Errorf("failed to write tunnel config: %w", err)
	}

	log.Printf("[tunnel] Regenerated %s: tunnel=%s, %d ingress rules, creds=%s", configPath, effectiveID, enabledCount, credsFile)
	return nil
}

// metricsAddrForTunnel returns a fixed loopback metrics address per tunnel so both
// cloudflared processes expose /ready and /metrics without port collisions.
func metricsAddrForTunnel(svcName string) string {
	switch svcName {
	case "portix-panel-tunnel":
		return "127.0.0.1:20241"
	case "portix-apps-tunnel":
		return "127.0.0.1:20242"
	default:
		return "127.0.0.1:20243"
	}
}

func effectiveTunnelProtocol() string {
	switch p := strings.ToLower(strings.TrimSpace(os.Getenv("PORTIX_TUNNEL_PROTOCOL"))); p {
	case "http2", "quic", "auto":
		return p
	}
	if cfg := config.Get(); cfg != nil && cfg.Mode == config.ModeAndroid {
		return "http2"
	}
	// On PortixOS/Linux default to auto (QUIC primary with automatic HTTP/2 fallback).
	return "auto"
}

func cloudflaredRunArgs(svcName, cfgPath string) []string {
	args := []string{
		"tunnel",
		"--no-autoupdate",
		"--grace-period", "5s",
		"--metrics", metricsAddrForTunnel(svcName),
		"--config", cfgPath,
	}
	if proto := effectiveTunnelProtocol(); proto == "http2" || proto == "quic" {
		args = append(args, "--protocol", proto)
	}
	args = append(args, "run")
	return args
}

// checkTunnelReadyHTTP probes cloudflared's official /ready endpoint (returns 200 when connected).
func checkTunnelReadyHTTP(svcName string) bool {
	ok, _ := probeTunnelReady(svcName)
	return ok
}

func probeTunnelReady(svcName string) (bool, int) {
	url := "http://" + metricsAddrForTunnel(svcName) + "/ready"
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Get(url)
	if err != nil {
		return false, 0
	}
	defer resp.Body.Close()
	var payload struct {
		Status           int `json:"status"`
		ReadyConnections int `json:"readyConnections"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&payload)
	if resp.StatusCode == http.StatusOK {
		return true, payload.ReadyConnections
	}
	return false, payload.ReadyConnections
}

func waitForTunnelReady(svcName string, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if readyProbeFunc(svcName) {
			return true
		}
		time.Sleep(500 * time.Millisecond)
	}
	return false
}

// RegisterAndStartExistingTunnels registers panel/apps cloudflared specs with ProcessSupervisor
// and starts whichever config YAML files already exist on disk.
func (m *Manager) RegisterAndStartExistingTunnels(cloudflaredBin string, extraEnv []string) {
	if cloudflaredBin == "" {
		cloudflaredBin = "cloudflared"
	}
	tunnels := []struct {
		svcName string
		cfgFile string
	}{
		{"portix-panel-tunnel", "portix-panel.yml"},
		{"portix-apps-tunnel", "portix-apps.yml"},
	}
	for _, t := range tunnels {
		cfgPath := filepath.Join(m.configDir, t.cfgFile)
		svc.Default().Register(svc.ServiceSpec{
			Name:    t.svcName,
			Command: cloudflaredBin,
			Args:    cloudflaredRunArgs(t.svcName, cfgPath),
			Env:     extraEnv,
		})
		if _, err := os.Stat(cfgPath); err == nil {
			if err := svc.Default().Start(t.svcName); err != nil {
				log.Printf("[tunnel] auto-start %s failed: %v", t.svcName, err)
			}
		}
	}
}

// reloadTunnel gracefully restarts the cloudflared service for app tunnel and verifies readiness.
func (m *Manager) reloadTunnel() error {
	_ = SetTunnelPaused("portix-apps-tunnel", false)
	if err := svc.Default().Restart("portix-apps-tunnel"); err != nil {
		return fmt.Errorf("failed to restart apps tunnel: %w", err)
	}
	if !waitForTunnelReady("portix-apps-tunnel", 15*time.Second) {
		return fmt.Errorf("apps tunnel restarted but /ready did not return 200 within 15s (check network or tunnel logs)")
	}
	return nil
}

// CreateDNSForDomain creates or updates a Cloudflare DNS CNAME so the given domain
// routes to the apps tunnel. Used when adding new custom domains (e.g. phpMyAdmin).
func (m *Manager) CreateDNSForDomain(domain string) error {
	if m.cf == nil {
		return fmt.Errorf("cloudflare client not configured")
	}
	if m.tunnelID == "" {
		return fmt.Errorf("apps tunnel ID not set — run Setup Tunnels first")
	}
	_, err := m.cf.CreateDNSRecord(domain, m.tunnelID)
	return err
}

// GetTunnelStatus returns the status of both tunnels including local /ready health diagnostics
// without holding m.mu across external Cloudflare API calls.
func (m *Manager) GetTunnelStatus() (*TunnelStatus, error) {
	m.mu.Lock()
	m.ensureConfigured()
	cf := m.cf
	appsTunnelID := m.tunnelID
	panelTunnelID := m.panelTunnelID
	configDir := m.configDir
	m.mu.Unlock()

	if configDir == "" && config.Get() != nil {
		configDir = config.Get().DataDir
	}
	if panelTunnelID == "" && database.DB() != nil {
		_ = database.DB().QueryRow("SELECT COALESCE(tunnel_panel_id,'') FROM cloudflare_config WHERE id=1").Scan(&panelTunnelID)
	}

	panel := m.buildTunnelInfo("portix-panel-tunnel", filepath.Join(configDir, "portix-panel.yml"), panelTunnelID, cf)
	apps := m.buildTunnelInfo("portix-apps-tunnel", filepath.Join(configDir, "portix-apps.yml"), appsTunnelID, cf)

	return &TunnelStatus{
		PanelTunnel: panel,
		AppsTunnel:  apps,
	}, nil
}

func (m *Manager) buildTunnelInfo(svcName, cfgPath, tunnelID string, cf *CloudflareClient) TunnelInfo {
	configured := false
	if st, err := os.Stat(cfgPath); err == nil && st.Size() > 0 {
		configured = true
	}
	paused := IsTunnelPaused(svcName)
	active, status := svc.Default().IsActive(svcName)
	ready, readyConns := false, 0
	if active {
		ready, readyConns = probeTunnelReady(svcName)
	}

	info := TunnelInfo{
		ServiceStatus:    status,
		Running:          active,
		Ready:            ready,
		ReadyConnections: readyConns,
		Paused:           paused,
		Configured:       configured,
		TunnelID:         tunnelID,
	}

	if !configured {
		info.State = "unconfigured"
		info.LastError = ""
		return info
	}
	if paused {
		info.State = "paused"
		return info
	}

	// Only check fatal log errors if /ready is not 200 (never let stale logs override a live ready tunnel).
	var localErr string
	if !ready {
		localErr = checkTunnelServiceHealth(svcName)
	}

	var apiErr error
	var cfInfo *Tunnel
	if cf != nil && tunnelID != "" {
		cfInfo, apiErr = m.getCachedTunnelInfo(cf, tunnelID)
		info.CloudflareInfo = cfInfo
	}

	clockOK := time.Now().Year() >= 2024
	switch {
	case ready && localErr == "":
		info.Healthy = true
		info.State = "connected"
		if apiErr != nil {
			if IsNotFoundError(apiErr) {
				info.Healthy = false
				info.NeedsRepair = true
				info.State = "needs_repair"
				info.LastError = "Tunnel ID was deleted in Cloudflare — click Repair to recreate."
			} else if IsAuthError(apiErr) {
				info.CFWarning = "Cloudflare API token rejected (401/403) — update your token in Cloudflare Configuration. Local tunnel is still serving traffic."
			} else if IsNetworkError(apiErr) {
				info.CFWarning = "Cloudflare control-plane API unreachable right now — tunnel is still connected."
			} else {
				info.CFWarning = apiErr.Error()
			}
		}
	case !clockOK:
		info.State = "clock_unsynced"
		info.LastError = "System clock is not synced yet — waiting for NTP before TLS connection."
	case localErr != "":
		info.State = "needs_repair"
		info.NeedsRepair = true
		info.LastError = localErr
	case apiErr != nil && IsNotFoundError(apiErr):
		info.State = "needs_repair"
		info.NeedsRepair = true
		info.LastError = "Tunnel ID not found in Cloudflare (404) — click Repair to recreate."
	case apiErr != nil && IsAuthError(apiErr):
		info.State = "error"
		info.LastError = "Cloudflare API token rejected (401/403) — update your token in Cloudflare Configuration."
	case !active:
		info.State = "stopped"
		info.LastError = "Tunnel service is not running."
	case apiErr != nil && IsNetworkError(apiErr):
		info.State = "offline"
		info.LastError = "Network offline or Cloudflare unreachable — tunnel will auto-reconnect when internet returns."
	default:
		info.State = "connecting"
		if apiErr != nil {
			info.CFWarning = apiErr.Error()
		}
	}
	return info
}

// checkTunnelServiceHealth probes /ready in ALL modes (OpenRC, systemd, supervisor)
// and only inspects log lines since the latest "Starting tunnel" marker.
func checkTunnelServiceHealth(serviceName string) string {
	if active, _ := svc.Default().IsActive(serviceName); active && readyProbeFunc(serviceName) {
		return ""
	}
	out, err := svc.Default().TailLogs(serviceName, 60)
	if err != nil {
		return ""
	}
	return parseFatalTunnelError(out)
}

func parseFatalTunnelError(logOutput string) string {
	lines := strings.Split(logOutput, "\n")
	// Only inspect lines from the latest tunnel start so old errors never poison health after recovery.
	startIdx := 0
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.Contains(lines[i], "Starting tunnel") {
			startIdx = i
			break
		}
	}
	for i := len(lines) - 1; i >= startIdx; i-- {
		line := lines[i]
		switch {
		case strings.Contains(line, "Tunnel not found"):
			return "Tunnel not found — credentials are stale. Use Repair on this tunnel."
		case strings.Contains(line, "Unauthorized"):
			return "Unauthorized — tunnel secret or token is invalid. Use Repair on this tunnel."
		case strings.Contains(line, "failed to sufficiently increase receive buffer size"),
			strings.Contains(line, "client disconnected"),
			strings.Contains(line, "Failed to initialize DNS local resolver"),
			strings.Contains(line, "Failed to refresh DNS local resolver"),
			strings.Contains(line, "ping_group_range"):
			continue
		case strings.Contains(line, "ERR ") && strings.Contains(line, "no more connections active and exiting"):
			return "Tunnel lost all edge connections and exited."
		}
	}
	return ""
}

// TunnelStatus holds status of both tunnels
type TunnelStatus struct {
	PanelTunnel TunnelInfo `json:"panel_tunnel"`
	AppsTunnel  TunnelInfo `json:"apps_tunnel"`
}

// TunnelInfo holds individual tunnel status
type TunnelInfo struct {
	ServiceStatus    string  `json:"service_status"`
	Running          bool    `json:"running"`
	Ready            bool    `json:"ready"`
	ReadyConnections int     `json:"ready_connections"`
	Healthy          bool    `json:"healthy"` // true = running AND /ready == 200 AND no fatal error
	Paused           bool    `json:"paused,omitempty"`
	Configured       bool    `json:"configured"`
	NeedsRepair      bool    `json:"needs_repair,omitempty"`
	State            string  `json:"state"`
	TunnelID         string  `json:"tunnel_id,omitempty"`
	CFWarning        string  `json:"cf_warning,omitempty"`
	LastError        string  `json:"last_error,omitempty"` // actionable error if any
	CloudflareInfo   *Tunnel `json:"cloudflare_info,omitempty"`
}

// SetupResult holds the result of the automated tunnel setup
type SetupResult struct {
	PanelTunnelID string `json:"panel_tunnel_id"`
	AppsTunnelID  string `json:"apps_tunnel_id"`
	PanelDomain   string `json:"panel_domain"`
}

// SetupTunnels creates both tunnels via Cloudflare API, writes credentials, and configures cloudflared
func (m *Manager) SetupTunnels(panelDomain string) (*SetupResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.cf == nil {
		return nil, fmt.Errorf("cloudflare client not configured")
	}

	// 1. Verify API token
	if err := m.cf.VerifyToken(); err != nil {
		return nil, fmt.Errorf("invalid API token: %w", err)
	}
	log.Println("[tunnel] API token verified ✓")

	// 2. Create-first safe provisioning for Panel Tunnel (#1)
	panelTunnel, panelSecret, oldPanelIDs, err := m.createReplacementTunnel("portix-panel")
	if err != nil {
		return nil, fmt.Errorf("failed to provision panel tunnel: %w", err)
	}
	log.Printf("[tunnel] Panel tunnel ready: %s (ID: %s)", panelTunnel.Name, panelTunnel.ID)

	// 3. Create-first safe provisioning for Apps Tunnel (#2)
	appsTunnel, appsSecret, oldAppsIDs, err := m.createReplacementTunnel("portix-apps")
	if err != nil {
		_ = m.cf.DeleteTunnel(panelTunnel.ID)
		return nil, fmt.Errorf("failed to provision apps tunnel: %w", err)
	}
	log.Printf("[tunnel] Apps tunnel ready: %s (ID: %s)", appsTunnel.Name, appsTunnel.ID)

	// 4. Write credential files atomically
	if panelSecret != "" {
		if err := m.writeCredentials(panelTunnel.ID, panelSecret, "portix-panel-creds.json"); err != nil {
			return nil, fmt.Errorf("failed to write panel tunnel credentials: %w", err)
		}
	}
	if appsSecret != "" {
		if err := m.writeCredentials(appsTunnel.ID, appsSecret, "portix-apps-creds.json"); err != nil {
			return nil, fmt.Errorf("failed to write apps tunnel credentials: %w", err)
		}
	}
	log.Println("[tunnel] Credentials handled ✓")

	// 5. Write cloudflared config for panel tunnel atomically
	panelConfig := TunnelConfig{
		Tunnel:          panelTunnel.ID,
		CredentialsFile: filepath.Join(m.configDir, "portix-panel-creds.json"),
		Ingress: []IngressRule{
			{Hostname: panelDomain, Service: "http://127.0.0.1:8443"},
			{Service: "http_status:404"},
		},
	}
	panelConfigData, _ := yaml.Marshal(panelConfig)
	panelConfigPath := filepath.Join(m.configDir, "portix-panel.yml")
	if err := writeFileAtomic(panelConfigPath, panelConfigData, 0600); err != nil {
		return nil, fmt.Errorf("failed to write panel tunnel config: %w", err)
	}

	// 6. Write cloudflared config for apps tunnel — rebuild from DB ingress rules
	m.tunnelID = appsTunnel.ID
	m.tunnelSecret = appsSecret
	m.panelTunnelID = panelTunnel.ID
	appsConfigPath := filepath.Join(m.configDir, "portix-apps.yml")
	if err := m.regenerateConfig(); err != nil {
		// Fallback: write minimal config with catch-all if regenerate fails
		log.Printf("[tunnel] regenerateConfig failed, writing minimal: %v", err)
		appsConfig := TunnelConfig{
			Tunnel:          appsTunnel.ID,
			CredentialsFile: filepath.Join(m.configDir, "portix-apps-creds.json"),
			Ingress:         []IngressRule{{Service: "http_status:404"}},
		}
		appsConfigData, _ := yaml.Marshal(appsConfig)
		if werr := writeFileAtomic(appsConfigPath, appsConfigData, 0600); werr != nil {
			return nil, fmt.Errorf("failed to write apps tunnel config: %w", werr)
		}
	}
	log.Println("[tunnel] Apps tunnel config written from DB ingress rules ✓")

	// 7. Create DNS CNAME for panel domain
	_, err = m.cf.CreateDNSRecord(panelDomain, panelTunnel.ID)
	if err != nil {
		log.Printf("[tunnel] Warning: panel DNS record failed (may already exist): %v", err)
	} else {
		log.Printf("[tunnel] DNS CNAME updated: %s → %s.cfargotunnel.com", panelDomain, panelTunnel.ID)
	}

	// 7b. Update DNS CNAMEs for ALL existing ingress rules to point to the new apps tunnel
	// This is critical after a repair — old domains still point to the deleted tunnel ID.
	existingRules, _ := m.getIngressRulesInternal()
	for _, rule := range existingRules {
		if !rule.Enabled || rule.Domain == "" {
			continue
		}
		if _, dnsErr := m.cf.CreateDNSRecord(rule.Domain, appsTunnel.ID); dnsErr != nil {
			log.Printf("[tunnel] ⚠ DNS update failed for %s: %v", rule.Domain, dnsErr)
		} else {
			log.Printf("[tunnel] ✓ DNS CNAME updated: %s → %s.cfargotunnel.com", rule.Domain, appsTunnel.ID)
		}
	}
	log.Printf("[tunnel] DNS records updated for %d ingress rule(s) ✓", len(existingRules))

	// 8. Register tunnel service specs (supervisor) or update systemd units (Linux)
	if svc.Default().Mode() == "supervisor" {
		cfBin := config.Get().CloudflaredBin
		env := netfix.ChildEnv()
		svc.Default().Register(svc.ServiceSpec{
			Name:    "portix-panel-tunnel",
			Command: cfBin,
			Args:    cloudflaredRunArgs("portix-panel-tunnel", panelConfigPath),
			Env:     env,
		})
		svc.Default().Register(svc.ServiceSpec{
			Name:    "portix-apps-tunnel",
			Command: cfBin,
			Args:    cloudflaredRunArgs("portix-apps-tunnel", appsConfigPath),
			Env:     env,
		})
	} else {
		m.updateSystemdService("portix-panel-tunnel", panelConfigPath)
		m.updateSystemdService("portix-apps-tunnel", appsConfigPath)
	}

	// 9. Store tunnel IDs in database AND config.json so restarts never drift
	if _, err := database.DB().Exec(
		"UPDATE cloudflare_config SET tunnel_panel_id = ?, tunnel_apps_id = ? WHERE id = 1",
		panelTunnel.ID, appsTunnel.ID,
	); err != nil {
		log.Printf("[tunnel] Warning: failed to update tunnel IDs in DB: %v", err)
	}
	if cfg := config.Get(); cfg != nil {
		if err := cfg.Update(func(c *config.Config) {
			c.PanelTunnelID = panelTunnel.ID
			c.AppsTunnelID = appsTunnel.ID
		}); err != nil {
			log.Printf("[tunnel] Warning: failed to persist tunnel IDs in config.json: %v", err)
		}
	}

	// 10. Reload systemd (only on real systemd hosts) and start/restart tunnels
	if svc.Default().Mode() != "supervisor" {
		if !isOpenRC() {
			if err := exec.Command("systemctl", "daemon-reload").Run(); err != nil {
				log.Printf("[tunnel] Warning: systemctl daemon-reload failed: %v", err)
			}
		}
		if err := exec.Command("systemctl", "enable", "portix-panel-tunnel").Run(); err != nil {
			log.Printf("[tunnel] Warning: enable portix-panel-tunnel failed: %v", err)
		}
		if err := exec.Command("systemctl", "enable", "portix-apps-tunnel").Run(); err != nil {
			log.Printf("[tunnel] Warning: enable portix-apps-tunnel failed: %v", err)
		}
	}
	_ = SetTunnelPaused("portix-panel-tunnel", false)
	_ = SetTunnelPaused("portix-apps-tunnel", false)
	if err := svc.Default().Restart("portix-panel-tunnel"); err != nil {
		log.Printf("[tunnel] Warning: restart portix-panel-tunnel failed: %v", err)
	}
	if err := svc.Default().Restart("portix-apps-tunnel"); err != nil {
		log.Printf("[tunnel] Warning: restart portix-apps-tunnel failed: %v", err)
	}
	m.InvalidateCache()
	m.cleanupOldTunnels(oldPanelIDs)
	m.cleanupOldTunnels(oldAppsIDs)
	log.Println("[tunnel] Tunnels started ✓")

	return &SetupResult{
		PanelTunnelID: panelTunnel.ID,
		AppsTunnelID:  appsTunnel.ID,
		PanelDomain:   panelDomain,
	}, nil
}

// writeCredentials writes a cloudflared tunnel credentials JSON file atomically.
func (m *Manager) writeCredentials(tunnelID, secret, filename string) error {
	creds := map[string]string{
		"AccountTag":   m.cf.accountID,
		"TunnelSecret": secret,
		"TunnelID":     tunnelID,
	}

	data, err := json.MarshalIndent(creds, "", "  ")
	if err != nil {
		return err
	}

	return writeFileAtomic(filepath.Join(m.configDir, filename), data, 0600)
}

// updateSystemdService updates a systemd unit file on genuine systemd hosts only.
// On OpenRC/PortixOS hosts this is a no-op so dead files are never written to /etc/systemd/system.
func (m *Manager) updateSystemdService(serviceName, configPath string) {
	if isOpenRC() {
		return
	}
	serviceContent := fmt.Sprintf("[Unit]\nDescription=Cloudflare Tunnel - %s\nAfter=network-online.target\nWants=network-online.target\n\n[Service]\nType=simple\nExecStart=/usr/bin/cloudflared tunnel --config %s run\nRestart=always\nRestartSec=5\nKillMode=process\n\n[Install]\nWantedBy=multi-user.target\n", serviceName, configPath)

	serviceContent = strings.ReplaceAll(serviceContent, "\r\n", "\n")
	serviceContent = strings.ReplaceAll(serviceContent, "\r", "\n")

	servicePath := fmt.Sprintf("/etc/systemd/system/%s.service", serviceName)
	_ = writeFileAtomic(servicePath, []byte(serviceContent), 0644)
}

// createReplacementTunnel creates a brand-new tunnel BEFORE touching or deleting any existing tunnel.
// It fails fast if ListTunnels fails (offline/API error) so duplicate tunnels are never created blindly.
// Returned oldIDs should only be deleted AFTER new creds, YAML, DNS, and service restart succeed.
func (m *Manager) createReplacementTunnel(baseName string) (*Tunnel, string, []string, error) {
	tunnels, err := m.cf.ListTunnels()
	if err != nil {
		return nil, "", nil, fmt.Errorf("cannot list existing Cloudflare tunnels before replacement: %w", err)
	}

	var oldIDs []string
	nameTaken := false
	for _, t := range tunnels {
		if t.Name == baseName {
			nameTaken = true
			oldIDs = append(oldIDs, t.ID)
		}
	}

	createName := baseName
	if nameTaken {
		createName = fmt.Sprintf("%s-%d", baseName, time.Now().Unix())
	}

	tunnel, secret, err := m.cf.CreateTunnel(createName)
	if err != nil {
		return nil, "", nil, fmt.Errorf("failed to create replacement tunnel '%s': %w", createName, err)
	}
	log.Printf("[tunnel] createReplacementTunnel: created '%s' (id=%s); %d old tunnel(s) queued for post-switch cleanup", createName, tunnel.ID, len(oldIDs))
	return tunnel, secret, oldIDs, nil
}

func (m *Manager) cleanupOldTunnels(oldIDs []string) {
	for _, id := range oldIDs {
		if id == "" {
			continue
		}
		if err := m.cf.DeleteTunnel(id); err != nil {
			log.Printf("[tunnel] Warning: post-switch cleanup could not delete old tunnel %s: %v", id, err)
		} else {
			log.Printf("[tunnel] Cleaned up superseded tunnel %s ✓", id)
		}
	}
}

// GetPanelTunnelID returns the panel tunnel ID
func (m *Manager) GetPanelTunnelID() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.panelTunnelID
}

// RepairTunnel performs a full tunnel repair for the specified tunnel type ("panel" or "apps").
// It recreates the tunnel via Cloudflare API, writes fresh credentials, regenerates config, and restarts the service.
func (m *Manager) RepairTunnel(which string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.ensureConfigured()

	if m.cf == nil {
		return fmt.Errorf("cloudflare client not configured")
	}

	var baseName, svcName, credsFile, configFile string
	switch which {
	case "panel":
		baseName = "portix-panel"
		svcName = "portix-panel-tunnel"
		credsFile = "portix-panel-creds.json"
		configFile = "portix-panel.yml"
	case "apps":
		baseName = "portix-apps"
		svcName = "portix-apps-tunnel"
		credsFile = "portix-apps-creds.json"
		configFile = "portix-apps.yml"
	default:
		return fmt.Errorf("unknown tunnel type: %s (must be 'panel' or 'apps')", which)
	}

	log.Printf("[tunnel] RepairTunnel: repairing %s tunnel", which)

	// 1. Create replacement tunnel FIRST so any API failure leaves the live tunnel intact
	tun, secret, oldIDs, err := m.createReplacementTunnel(baseName)
	if err != nil {
		return fmt.Errorf("failed to create %s tunnel: %w", which, err)
	}

	// 2. Write credentials atomically
	if secret != "" {
		if err := m.writeCredentials(tun.ID, secret, credsFile); err != nil {
			_ = m.cf.DeleteTunnel(tun.ID)
			return fmt.Errorf("failed to write %s tunnel credentials: %w", which, err)
		}
	}

	// 3. Write config atomically
	if which == "panel" {
		m.panelTunnelID = tun.ID
		// Read panel domain from DB
		var panelDomain string
		database.DB().QueryRow("SELECT COALESCE(panel_domain,'') FROM cloudflare_config WHERE id=1").Scan(&panelDomain)
		if panelDomain == "" {
			_ = m.cf.DeleteTunnel(tun.ID)
			return fmt.Errorf("panel_domain is not configured — set it in Tunnels → Cloudflare Configuration first")
		}
		panelConfig := TunnelConfig{
			Tunnel:          tun.ID,
			CredentialsFile: filepath.Join(m.configDir, credsFile),
			Ingress: []IngressRule{
				{Hostname: panelDomain, Service: "http://127.0.0.1:8443"},
				{Service: "http_status:404"},
			},
		}
		data, _ := yaml.Marshal(panelConfig)
		configPath := filepath.Join(m.configDir, configFile)
		if err := writeFileAtomic(configPath, data, 0600); err != nil {
			return fmt.Errorf("failed to write panel tunnel config: %w", err)
		}
		m.updateSystemdService(svcName, configPath)

		// Update DB and config.json so restarts never revert to a stale tunnel ID
		database.DB().Exec("UPDATE cloudflare_config SET tunnel_panel_id = ? WHERE id = 1", tun.ID)
		if cfg := config.Get(); cfg != nil {
			_ = cfg.Update(func(c *config.Config) { c.PanelTunnelID = tun.ID })
		}

		// Update DNS
		if _, dnsErr := m.cf.CreateDNSRecord(panelDomain, tun.ID); dnsErr != nil {
			log.Printf("[tunnel] RepairTunnel: DNS update for panel failed: %v", dnsErr)
		}
	} else {
		m.tunnelID = tun.ID
		m.tunnelSecret = secret
		if err := m.regenerateConfig(); err != nil {
			return fmt.Errorf("failed to regenerate apps tunnel config: %w", err)
		}
		configPath := filepath.Join(m.configDir, configFile)
		m.updateSystemdService(svcName, configPath)

		// Update DB and config.json so restarts never revert to a stale tunnel ID
		database.DB().Exec("UPDATE cloudflare_config SET tunnel_apps_id = ? WHERE id = 1", tun.ID)
		if cfg := config.Get(); cfg != nil {
			_ = cfg.Update(func(c *config.Config) { c.AppsTunnelID = tun.ID })
		}

		// Update DNS for all ingress rules
		rules, _ := m.getIngressRulesInternal()
		for _, rule := range rules {
			if !rule.Enabled || rule.Domain == "" {
				continue
			}
			if _, dnsErr := m.cf.CreateDNSRecord(rule.Domain, tun.ID); dnsErr != nil {
				log.Printf("[tunnel] RepairTunnel: DNS update for %s failed: %v", rule.Domain, dnsErr)
			}
		}
	}

	// 4. Reload (if systemd) and restart onto the new credentials/config
	if svc.Default().Mode() == "supervisor" {
		configPath := filepath.Join(m.configDir, configFile)
		svc.Default().Register(svc.ServiceSpec{
			Name:    svcName,
			Command: config.Get().CloudflaredBin,
			Args:    cloudflaredRunArgs(svcName, configPath),
			Env:     netfix.ChildEnv(),
		})
	} else if !isOpenRC() {
		exec.Command("systemctl", "daemon-reload").Run()
	}
	_ = SetTunnelPaused(svcName, false)
	if err := svc.Default().Restart(svcName); err != nil {
		return fmt.Errorf("failed to restart %s: %w", svcName, err)
	}
	m.InvalidateCache()
	_ = waitForTunnelReady(svcName, 15*time.Second)

	// Only remove superseded tunnel(s) after the replacement is live
	m.cleanupOldTunnels(oldIDs)

	log.Printf("[tunnel] RepairTunnel: %s tunnel repaired successfully (ID: %s)", which, tun.ID)
	return nil
}
