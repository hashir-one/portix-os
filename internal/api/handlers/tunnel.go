package handlers

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/Muhammedhashirm009/portix/internal/config"
	"github.com/Muhammedhashirm009/portix/internal/database"
	"github.com/Muhammedhashirm009/portix/internal/httputil"
	"github.com/Muhammedhashirm009/portix/internal/svc"
	"github.com/Muhammedhashirm009/portix/internal/tunnel"
	"github.com/Muhammedhashirm009/portix/internal/validate"
	"github.com/gin-gonic/gin"
)

// TunnelHandler handles tunnel management endpoints
type TunnelHandler struct {
	cfg      *config.Config
	manager  *tunnel.Manager
	watchdog *tunnel.Watchdog
}

// NewTunnelHandler creates a new tunnel handler
func NewTunnelHandler(cfg *config.Config, mgr *tunnel.Manager) *TunnelHandler {
	return &TunnelHandler{cfg: cfg, manager: mgr}
}

// SetWatchdog sets the watchdog reference after creation
func (h *TunnelHandler) SetWatchdog(w *tunnel.Watchdog) {
	h.watchdog = w
}

// GetStatus handles GET /api/tunnels/status
func (h *TunnelHandler) GetStatus(c *gin.Context) {
	status, err := h.manager.GetTunnelStatus()
	if err != nil {
		httputil.Error(c, 500, "failed to get tunnel status: "+err.Error())
		return
	}
	httputil.Success(c, status)
}

// GetHealth handles GET /api/tunnels/health — returns watchdog status
func (h *TunnelHandler) GetHealth(c *gin.Context) {
	if h.watchdog == nil {
		httputil.Error(c, http.StatusServiceUnavailable, "watchdog not initialized")
		return
	}
	httputil.Success(c, h.watchdog.GetStatus())
}

// Repair handles POST /api/tunnels/repair/:tunnel — triggers tunnel repair
func (h *TunnelHandler) Repair(c *gin.Context) {
	which := c.Param("tunnel")
	if which != "panel" && which != "apps" {
		httputil.Error(c, http.StatusBadRequest, "tunnel must be 'panel' or 'apps'")
		return
	}
	if err := h.manager.RepairTunnel(which); err != nil {
		httputil.Error(c, http.StatusInternalServerError, "repair failed: "+err.Error())
		return
	}
	httputil.Success(c, gin.H{"message": fmt.Sprintf("%s tunnel repaired", which)})
}

// GetIngressRules handles GET /api/tunnels/ingress
func (h *TunnelHandler) GetIngressRules(c *gin.Context) {
	rules, err := h.manager.GetIngressRules()
	if err != nil {
		httputil.Error(c, 500, "failed to get ingress rules: "+err.Error())
		return
	}
	httputil.Success(c, rules)
}

// AddIngressRuleRequest represents a new ingress rule
type AddIngressRuleRequest struct {
	Domain  string `json:"domain" binding:"required"`
	Port    int    `json:"port" binding:"required"`
	AppType string `json:"app_type" binding:"required"`
	AppID   int    `json:"app_id"`
}

// AddIngressRule handles POST /api/tunnels/ingress
func (h *TunnelHandler) AddIngressRule(c *gin.Context) {
	var req AddIngressRuleRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		httputil.Error(c, http.StatusBadRequest, "domain, port, and app_type are required")
		return
	}

	fqdn, err := EnforceDomainAvailability(nil, req.Domain, "", false)
	if err != nil {
		var dce *DomainCheckError
		if errors.As(err, &dce) {
			c.JSON(dce.StatusCode, gin.H{"success": false, "error": dce.Error(), "check": dce.Result})
			return
		}
		httputil.Error(c, http.StatusBadRequest, err.Error())
		return
	}

	if err := h.manager.AddIngressRule(fqdn, req.Port, req.AppType, req.AppID); err != nil {
		httputil.Error(c, 500, "failed to add ingress rule: "+err.Error())
		return
	}

	httputil.Created(c, gin.H{"message": "ingress rule added", "domain": fqdn})
}

// RemoveIngressRule handles DELETE /api/tunnels/ingress/:domain
func (h *TunnelHandler) RemoveIngressRule(c *gin.Context) {
	domain := c.Param("domain")
	if domain == "" {
		httputil.Error(c, http.StatusBadRequest, "domain is required")
		return
	}

	if err := h.manager.RemoveIngressRule(domain); err != nil {
		httputil.Error(c, 500, "failed to remove ingress rule: "+err.Error())
		return
	}

	if strings.EqualFold(getCurrentSSHDomain(), domain) {
		_ = setSetting("ssh_enabled", "false")
		_ = setSetting("ssh_domain", "")
	}

	httputil.Success(c, gin.H{"message": "ingress rule removed", "domain": domain})
}

// GetTunnelLogs handles GET /api/tunnels/logs/:which (panel | apps)
func (h *TunnelHandler) GetTunnelLogs(c *gin.Context) {
	which := c.Param("which")
	var svcName string
	switch which {
	case "panel":
		svcName = "portix-panel-tunnel"
	case "apps":
		svcName = "portix-apps-tunnel"
	default:
		httputil.Error(c, http.StatusBadRequest, "tunnel must be 'panel' or 'apps'")
		return
	}

	if out, err := svc.Default().TailLogs(svcName, 120); err == nil && strings.TrimSpace(out) != "" {
		httputil.Success(c, gin.H{"name": svcName, "logs": strings.TrimSpace(out)})
		return
	}

	candidates := []string{
		filepath.Join(h.cfg.LogDir, svcName+".log"),
		filepath.Join("/var/log/portix", svcName+".log"),
		filepath.Join("/var/log", svcName+".log"),
	}
	for _, p := range candidates {
		if data, err := os.ReadFile(p); err == nil && strings.TrimSpace(string(data)) != "" {
			lines := strings.Split(strings.TrimSpace(string(data)), "\n")
			if len(lines) > 120 {
				lines = lines[len(lines)-120:]
			}
			httputil.Success(c, gin.H{"name": svcName, "logs": strings.Join(lines, "\n")})
			return
		}
	}

	if data, err := os.ReadFile("/var/log/messages"); err == nil {
		matched := []string{}
		for _, ln := range strings.Split(string(data), "\n") {
			low := strings.ToLower(ln)
			if strings.Contains(low, strings.ToLower(svcName)) || strings.Contains(low, "cloudflared") {
				matched = append(matched, ln)
			}
		}
		if len(matched) > 120 {
			matched = matched[len(matched)-120:]
		}
		if len(matched) > 0 {
			httputil.Success(c, gin.H{"name": svcName, "logs": strings.Join(matched, "\n")})
			return
		}
	}

	httputil.Success(c, gin.H{"name": svcName, "logs": "(no logs captured yet)"})
}

// CloudflareConfigRequest holds Cloudflare settings.
// APIToken may be left blank (or masked with "****") to keep the stored token intact.
type CloudflareConfigRequest struct {
	APIToken    string `json:"api_token"`
	AccountID   string `json:"account_id" binding:"required"`
	ZoneID      string `json:"zone_id"`
	ZoneName    string `json:"zone_name"`
	PanelDomain string `json:"panel_domain"`
}

// UpdateCloudflareConfig handles PUT /api/tunnels/cloudflare
func (h *TunnelHandler) UpdateCloudflareConfig(c *gin.Context) {
	var req CloudflareConfigRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		httputil.Error(c, http.StatusBadRequest, "account_id is required")
		return
	}

	token := strings.TrimSpace(req.APIToken)
	accountID := strings.TrimSpace(req.AccountID)
	zoneID := strings.TrimSpace(req.ZoneID)
	zoneName := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(req.ZoneName), "."))
	panelDomain := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(req.PanelDomain), "."))

	// Fix L9: preserve stored token when incoming field is blank or masked ("abcd****wxyz").
	tokenUnchanged := false
	if token == "" || strings.Contains(token, "****") {
		var existing string
		_ = database.DB().QueryRow("SELECT COALESCE(api_token,'') FROM cloudflare_config WHERE id = 1").Scan(&existing)
		if existing == "" {
			httputil.Error(c, http.StatusBadRequest, "api_token is required")
			return
		}
		token = existing
		tokenUnchanged = true
	}

	if panelDomain != "" {
		norm, err := validate.NormalizeAndCheckZone(panelDomain, zoneName, false)
		if err != nil {
			httputil.Error(c, http.StatusBadRequest, "invalid panel_domain: "+err.Error())
			return
		}
		panelDomain = norm
	}

	// Verify token with Cloudflare when a new token is supplied (skip blocking offline saves if unchanged).
	if !tokenUnchanged {
		client := tunnel.NewCloudflareClient(token, accountID, zoneID, zoneName)
		if err := client.VerifyToken(); err != nil {
			httputil.Error(c, http.StatusBadRequest, "invalid Cloudflare API token: "+err.Error())
			return
		}
	}

	// Save to DB
	_, err := database.DB().Exec(
		`UPDATE cloudflare_config SET api_token = ?, account_id = ?, zone_id = ?, zone_name = ?, panel_domain = ?, updated_at = CURRENT_TIMESTAMP WHERE id = 1`,
		token, accountID, zoneID, zoneName, panelDomain,
	)
	if err != nil {
		httputil.Error(c, 500, "failed to save config: "+err.Error())
		return
	}

	// Update app config and live tunnel manager client so token/zone rotations take effect immediately.
	h.cfg.Update(func(cfg *config.Config) {
		cfg.CloudflareAPIToken = token
		cfg.CloudflareAccountID = accountID
		cfg.CloudflareZoneID = zoneID
		cfg.CloudflareZoneName = zoneName
		cfg.PanelDomain = panelDomain
	})
	if h.manager != nil {
		h.manager.SyncFromSetup(tunnel.NewCloudflareClient(token, accountID, zoneID, zoneName), "", "")
	}

	httputil.Success(c, gin.H{"message": "cloudflare config updated", "token_preserved": tokenUnchanged})
}

// GetCloudflareConfig handles GET /api/tunnels/cloudflare
func (h *TunnelHandler) GetCloudflareConfig(c *gin.Context) {
	var token, accountID, zoneID, zoneName, panelDomain string
	database.DB().QueryRow(
		"SELECT api_token, account_id, zone_id, zone_name, panel_domain FROM cloudflare_config WHERE id = 1",
	).Scan(&token, &accountID, &zoneID, &zoneName, &panelDomain)

	// Mask API token — safe for any length
	maskedToken := "****"
	if len(token) > 8 {
		maskedToken = token[:4] + "****" + token[len(token)-4:]
	}

	httputil.Success(c, gin.H{
		"api_token":    maskedToken,
		"account_id":   accountID,
		"zone_id":      zoneID,
		"zone_name":    zoneName,
		"panel_domain": panelDomain,
		"configured":   token != "",
	})
}

// ListZones handles GET /api/tunnels/zones
func (h *TunnelHandler) ListZones(c *gin.Context) {
	client := tunnel.NewCloudflareClient(
		h.cfg.CloudflareAPIToken,
		h.cfg.CloudflareAccountID,
		h.cfg.CloudflareZoneID,
		h.cfg.CloudflareZoneName,
	)

	zones, err := client.ListZones()
	if err != nil {
		httputil.Error(c, 500, "failed to list zones: "+err.Error())
		return
	}

	httputil.Success(c, zones)
}

// SetupTunnels handles POST /api/tunnels/setup — creates both tunnels via Cloudflare API
func (h *TunnelHandler) SetupTunnels(c *gin.Context) {
	// Read Cloudflare config from DB
	var apiToken, accountID, zoneID, zoneName, panelDomain string
	err := database.DB().QueryRow(
		"SELECT COALESCE(api_token,''), COALESCE(account_id,''), COALESCE(zone_id,''), COALESCE(zone_name,''), COALESCE(panel_domain,'') FROM cloudflare_config WHERE id = 1",
	).Scan(&apiToken, &accountID, &zoneID, &zoneName, &panelDomain)

	if err != nil || apiToken == "" {
		httputil.Error(c, http.StatusBadRequest, "Cloudflare credentials not configured. Please set them first.")
		return
	}
	if panelDomain == "" {
		httputil.Error(c, http.StatusBadRequest, "Panel domain not configured. Please set it in Cloudflare config.")
		return
	}

	// Create a fresh Cloudflare client
	cf := tunnel.NewCloudflareClient(apiToken, accountID, zoneID, zoneName)

	// Use the live singleton manager when available so mutexes and cached state stay consistent.
	mgr := h.manager
	if mgr == nil {
		dataDir := h.cfg.DataDir
		if dataDir == "" {
			dataDir = config.Get().DataDir
		}
		mgr = tunnel.NewManager(cf, dataDir, "", "")
	} else {
		mgr.SyncFromSetup(cf, "", "")
	}

	log.Printf("[tunnel] Setting up tunnels for domain: %s", panelDomain)
	result, setupErr := mgr.SetupTunnels(panelDomain)
	if setupErr != nil {
		log.Printf("[tunnel] Tunnel setup failed: %v", setupErr)
		httputil.Error(c, http.StatusInternalServerError, "Tunnel setup failed: "+setupErr.Error())
		return
	}
	if h.manager != nil {
		h.manager.SyncFromSetup(cf, result.PanelTunnelID, result.AppsTunnelID)
	}

	// Update config with tunnel IDs
	h.cfg.Update(func(cfg *config.Config) {
		cfg.PanelTunnelID = result.PanelTunnelID
		cfg.AppsTunnelID = result.AppsTunnelID
	})

	log.Printf("[tunnel] Tunnels created successfully: panel=%s, apps=%s", result.PanelTunnelID, result.AppsTunnelID)
	httputil.Success(c, result)
}
