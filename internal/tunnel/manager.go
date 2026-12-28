package tunnel

import (
	"encoding/json"
	"fmt"
	"log"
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

// Manager orchestrates the App Tunnel (Tunnel #2) lifecycle
type Manager struct {
	mu             sync.RWMutex
	cf             *CloudflareClient
	configDir      string
	tunnelID       string
	tunnelSecret   string
	panelTunnelID  string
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
		cf:            cf,
		configDir:     configDir,
		tunnelID:      tunnelID,
		tunnelSecret:  tunnelSecret,
	}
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
	return m.addIngressRuleTarget(domain, fmt.Sprintf("http://localhost:%d", port), appType, appID)
}

// AddRawIngressRule registers a non-HTTP ingress rule (used exclusively by the SSH Tunnel manager).
func (m *Manager) AddRawIngressRule(domain, serviceURL, appType string, appID int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !strings.HasPrefix(serviceURL, "ssh://") && !strings.HasPrefix(serviceURL, "http://") && !strings.HasPrefix(serviceURL, "https://") {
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
	if err := os.WriteFile(configPath, []byte(yamlStr), 0600); err != nil {
		return fmt.Errorf("failed to write tunnel config: %w", err)
	}

	log.Printf("[tunnel] Regenerated %s: tunnel=%s, %d ingress rules, creds=%s", configPath, m.tunnelID, enabledCount, credsFile)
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

func cloudflaredRunArgs(svcName, cfgPath string) []string {
	return []string{
		"tunnel",
		"--metrics", metricsAddrForTunnel(svcName),
		"--config", cfgPath,
		"--protocol", "http2",
		"--no-autoupdate",
		"run",
	}
}

// checkTunnelReadyHTTP probes cloudflared's official /ready endpoint (returns 200 when connected).
func checkTunnelReadyHTTP(svcName string) bool {
	url := "http://" + metricsAddrForTunnel(svcName) + "/ready"
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Get(url)
	if err != nil {
		return false
	}
	_ = resp.Body.Close()
	return resp.StatusCode == http.StatusOK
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

// reloadTunnel gracefully restarts the cloudflared service for app tunnel
func (m *Manager) reloadTunnel() error {
	if err := svc.Default().Restart("portix-apps-tunnel"); err != nil {
		return fmt.Errorf("failed to restart apps tunnel: %w", err)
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

// GetTunnelStatus returns the status of both tunnels including health diagnostics
func (m *Manager) GetTunnelStatus() (*TunnelStatus, error) {
	m.mu.Lock()
	m.ensureConfigured()
	m.mu.Unlock()

	// Use RLock for reads
	m.mu.RLock()
	defer m.mu.RUnlock()

	_, panelStatus := svc.Default().IsActive("portix-panel-tunnel")
	_, appsStatus := svc.Default().IsActive("portix-apps-tunnel")

	// Check journal for connection errors (last 30 lines is enough)
	panelErr := checkTunnelServiceHealth("portix-panel-tunnel")
	appsErr := checkTunnelServiceHealth("portix-apps-tunnel")

	// Try to get CF tunnel info to verify IDs actually exist
	var panelInfo, appsInfo *Tunnel
	if m.cf != nil {
		var panelTunnelID string
		database.DB().QueryRow("SELECT COALESCE(tunnel_panel_id,'') FROM cloudflare_config WHERE id=1").Scan(&panelTunnelID)
		if panelTunnelID != "" {
			if t, err := m.cf.GetTunnel(panelTunnelID); err != nil {
				// CF returns an error — the tunnel ID doesn't exist
				if panelErr == "" {
					panelErr = "Tunnel ID not found in Cloudflare — click Repair to recreate"
				}
			} else {
				panelInfo = t
			}
		}
		if m.tunnelID != "" {
			if t, err := m.cf.GetTunnel(m.tunnelID); err != nil {
				if appsErr == "" {
					appsErr = "Tunnel ID not found in Cloudflare — click Repair to recreate"
				}
			} else {
				appsInfo = t
			}
		}
	}

	return &TunnelStatus{
		PanelTunnel: TunnelInfo{
			ServiceStatus:  panelStatus,
			Running:        panelStatus == "active",
			Healthy:        panelStatus == "active" && panelErr == "" && panelInfo != nil,
			LastError:       panelErr,
			CloudflareInfo: panelInfo,
		},
		AppsTunnel: TunnelInfo{
			ServiceStatus:  appsStatus,
			Running:        appsStatus == "active",
			Healthy:        appsStatus == "active" && appsErr == "" && appsInfo != nil,
			LastError:       appsErr,
			CloudflareInfo: appsInfo,
		},
	}, nil
}

// checkTunnelServiceHealth reads the journal for this service and returns the last error message,
// or empty string if everything looks healthy.
func checkTunnelServiceHealth(serviceName string) string {
	// In supervisor mode, prefer cloudflared's official /ready probe and only fail on fatal auth/config errors.
	if svc.Default().Mode() == "supervisor" {
		if active, _ := svc.Default().IsActive(serviceName); active && checkTunnelReadyHTTP(serviceName) {
			return ""
		}
	}
	out, err := svc.Default().TailLogs(serviceName, 20)
	if err != nil {
		return ""
	}
	return parseFatalTunnelError(out)
}

func parseFatalTunnelError(logOutput string) string {
	lines := strings.Split(logOutput, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := lines[i]
		switch {
		case strings.Contains(line, "Tunnel not found"):
			return "Tunnel not found — credentials are stale. Click Repair Tunnels."
		case strings.Contains(line, "Unauthorized"):
			return "Unauthorized — API token or tunnel secret is invalid. Click Repair Tunnels."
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
	ServiceStatus  string  `json:"service_status"`
	Running        bool    `json:"running"`
	Healthy        bool    `json:"healthy"` // true = running AND no connection errors
	LastError      string  `json:"last_error,omitempty"` // last cloudflared error if any
	CloudflareInfo *Tunnel `json:"cloudflare_info,omitempty"`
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

	// 2. Find or create Panel Tunnel (#1)
	panelTunnel, panelSecret, err := m.findOrCreateTunnel("portix-panel")
	if err != nil {
		return nil, fmt.Errorf("failed to provision panel tunnel: %w", err)
	}
	log.Printf("[tunnel] Panel tunnel ready: %s (ID: %s)", panelTunnel.Name, panelTunnel.ID)

	// 3. Find or create Apps Tunnel (#2)
	appsTunnel, appsSecret, err := m.findOrCreateTunnel("portix-apps")
	if err != nil {
		return nil, fmt.Errorf("failed to provision apps tunnel: %w", err)
	}
	log.Printf("[tunnel] Apps tunnel ready: %s (ID: %s)", appsTunnel.Name, appsTunnel.ID)

	// 4. Write credential files (only for newly created tunnels — secret is empty for reused ones)
	if panelSecret != "" {
		if err := m.writeCredentials(panelTunnel.ID, panelSecret, "portix-panel-creds.json"); err != nil {
			return nil, fmt.Errorf("failed to write panel tunnel credentials: %w", err)
		}
	} else {
		log.Println("[tunnel] Reusing existing panel tunnel — skipping credential overwrite")
	}
	if appsSecret != "" {
		if err := m.writeCredentials(appsTunnel.ID, appsSecret, "portix-apps-creds.json"); err != nil {
			return nil, fmt.Errorf("failed to write apps tunnel credentials: %w", err)
		}
	} else {
		log.Println("[tunnel] Reusing existing apps tunnel — skipping credential overwrite")
	}
	log.Println("[tunnel] Credentials handled ✓")

	// 5. Write cloudflared config for panel tunnel
	panelConfig := TunnelConfig{
		Tunnel:          panelTunnel.ID,
		CredentialsFile: filepath.Join(m.configDir, "portix-panel-creds.json"),
		Ingress: []IngressRule{
			{Hostname: panelDomain, Service: "http://localhost:8443"},
			{Service: "http_status:404"},
		},
	}
	panelConfigData, _ := yaml.Marshal(panelConfig)
	panelConfigPath := filepath.Join(m.configDir, "portix-panel.yml")
	if err := os.WriteFile(panelConfigPath, panelConfigData, 0600); err != nil {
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
		if werr := os.WriteFile(appsConfigPath, appsConfigData, 0600); werr != nil {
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

	// 10. Reload systemd (Linux only) and start tunnels
	if svc.Default().Mode() != "supervisor" {
		if err := exec.Command("systemctl", "daemon-reload").Run(); err != nil {
			log.Printf("[tunnel] Warning: systemctl daemon-reload failed: %v", err)
		}
		if err := exec.Command("systemctl", "enable", "portix-panel-tunnel").Run(); err != nil {
			log.Printf("[tunnel] Warning: systemctl enable portix-panel-tunnel failed: %v", err)
		}
		if err := exec.Command("systemctl", "enable", "portix-apps-tunnel").Run(); err != nil {
			log.Printf("[tunnel] Warning: systemctl enable portix-apps-tunnel failed: %v", err)
		}
	}
	if err := svc.Default().Start("portix-panel-tunnel"); err != nil {
		log.Printf("[tunnel] Warning: start portix-panel-tunnel failed: %v", err)
	}
	if err := svc.Default().Start("portix-apps-tunnel"); err != nil {
		log.Printf("[tunnel] Warning: start portix-apps-tunnel failed: %v", err)
	}
	log.Println("[tunnel] Tunnels started ✓")

	return &SetupResult{
		PanelTunnelID: panelTunnel.ID,
		AppsTunnelID:  appsTunnel.ID,
		PanelDomain:   panelDomain,
	}, nil
}

// writeCredentials writes a cloudflared tunnel credentials JSON file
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

	return os.WriteFile(filepath.Join(m.configDir, filename), data, 0600)
}

// updateSystemdService updates a systemd service file to use the correct cloudflared config
func (m *Manager) updateSystemdService(serviceName, configPath string) {
	serviceContent := fmt.Sprintf("[Unit]\nDescription=Cloudflare Tunnel - %s\nAfter=network-online.target\nWants=network-online.target\n\n[Service]\nType=simple\nExecStart=/usr/bin/cloudflared tunnel --config %s run\nRestart=always\nRestartSec=5\nKillMode=process\n\n[Install]\nWantedBy=multi-user.target\n", serviceName, configPath)

	// Ensure Unix line endings (important when code is compiled from Windows)
	serviceContent = strings.ReplaceAll(serviceContent, "\r\n", "\n")
	serviceContent = strings.ReplaceAll(serviceContent, "\r", "\n")

	servicePath := fmt.Sprintf("/etc/systemd/system/%s.service", serviceName)
	os.WriteFile(servicePath, []byte(serviceContent), 0644)
}

// findOrCreateTunnel deletes any existing Cloudflare tunnel with baseName and creates a fresh one.
// This guarantees that the credential file on disk always matches what Cloudflare expects —
// avoiding "Tunnel not found" errors caused by stale/rotated secrets.
func (m *Manager) findOrCreateTunnel(baseName string) (*Tunnel, string, error) {
	// Stop any running tunnel service first so cloudflared releases the tunnel connection
	svcName := map[string]string{
		"portix-panel": "portix-panel-tunnel",
		"portix-apps":  "portix-apps-tunnel",
	}[baseName]
	if svcName != "" {
		_ = svc.Default().Stop(svcName)
		log.Printf("[tunnel] findOrCreateTunnel: stopped %s", svcName)
	}

	// List all active tunnels and delete any with the same base name
	tunnels, err := m.cf.ListTunnels()
	if err != nil {
		log.Printf("[tunnel] findOrCreateTunnel: could not list tunnels (%v) — proceeding with creation", err)
	} else {
		for _, t := range tunnels {
			if t.Name == baseName {
				log.Printf("[tunnel] findOrCreateTunnel: deleting stale tunnel '%s' (id=%s)", baseName, t.ID)
				if delErr := m.cf.DeleteTunnel(t.ID); delErr != nil {
					// If delete fails (e.g. tunnel has active connections), log and proceed anyway
					log.Printf("[tunnel] findOrCreateTunnel: delete failed for %s (%v) — will try timestamp-name instead", t.ID, delErr)
					// Fall through to suffix creation
					suffixedName := fmt.Sprintf("%s-%d", baseName, time.Now().Unix())
					tunnel, secret, err := m.cf.CreateTunnel(suffixedName)
					if err != nil {
						return nil, "", fmt.Errorf("failed to create tunnel '%s': %w", suffixedName, err)
					}
					log.Printf("[tunnel] findOrCreateTunnel: created '%s' (id=%s)", suffixedName, tunnel.ID)
					return tunnel, secret, nil
				}
				log.Printf("[tunnel] findOrCreateTunnel: deleted stale '%s' ✓", baseName)
				break
			}
		}
	}

	// Create a fresh tunnel with the base name
	tunnel, secret, err := m.cf.CreateTunnel(baseName)
	if err != nil {
		// Name collision from a recently-deleted tunnel (Cloudflare may cache names briefly)
		suffixedName := fmt.Sprintf("%s-%d", baseName, time.Now().Unix())
		log.Printf("[tunnel] findOrCreateTunnel: '%s' failed (%v) — retrying as '%s'", baseName, err, suffixedName)
		tunnel, secret, err = m.cf.CreateTunnel(suffixedName)
		if err != nil {
			return nil, "", fmt.Errorf("failed to create tunnel (tried '%s' and '%s'): %w", baseName, suffixedName, err)
		}
	}

	log.Printf("[tunnel] findOrCreateTunnel: created fresh tunnel '%s' (id=%s)", tunnel.Name, tunnel.ID)
	return tunnel, secret, nil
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

	// 1. Find or create tunnel
	tun, secret, err := m.findOrCreateTunnel(baseName)
	if err != nil {
		return fmt.Errorf("failed to create %s tunnel: %w", which, err)
	}

	// 2. Write credentials
	if secret != "" {
		if err := m.writeCredentials(tun.ID, secret, credsFile); err != nil {
			return fmt.Errorf("failed to write %s tunnel credentials: %w", which, err)
		}
	}

	// 3. Write config
	if which == "panel" {
		m.panelTunnelID = tun.ID
		// Read panel domain from DB
		var panelDomain string
		database.DB().QueryRow("SELECT COALESCE(panel_domain,'') FROM cloudflare_config WHERE id=1").Scan(&panelDomain)
		if panelDomain == "" {
			return fmt.Errorf("panel_domain is not configured — set it in Tunnels → Cloudflare Configuration first")
		}
		panelConfig := TunnelConfig{
			Tunnel:          tun.ID,
			CredentialsFile: filepath.Join(m.configDir, credsFile),
			Ingress: []IngressRule{
				{Hostname: panelDomain, Service: "http://localhost:8443"},
				{Service: "http_status:404"},
			},
		}
		data, _ := yaml.Marshal(panelConfig)
		configPath := filepath.Join(m.configDir, configFile)
		if err := os.WriteFile(configPath, data, 0600); err != nil {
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

	// 4. Reload and restart
	if svc.Default().Mode() == "supervisor" {
		configPath := filepath.Join(m.configDir, configFile)
		svc.Default().Register(svc.ServiceSpec{
			Name:    svcName,
			Command: config.Get().CloudflaredBin,
			Args:    cloudflaredRunArgs(svcName, configPath),
			Env:     netfix.ChildEnv(),
		})
	} else {
		exec.Command("systemctl", "daemon-reload").Run()
	}
	if err := svc.Default().Restart(svcName); err != nil {
		return fmt.Errorf("failed to restart %s: %w", svcName, err)
	}

	log.Printf("[tunnel] RepairTunnel: %s tunnel repaired successfully (ID: %s)", which, tun.ID)
	return nil
}
