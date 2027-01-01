package handlers

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/Muhammedhashirm009/portix/internal/config"
	"github.com/Muhammedhashirm009/portix/internal/httputil"
	"github.com/Muhammedhashirm009/portix/internal/ipv6"
	"github.com/Muhammedhashirm009/portix/internal/sites"
	"github.com/gin-gonic/gin"
)

// SitesHandler handles site management endpoints.
type SitesHandler struct {
	manager *sites.Manager
	ipv6Mgr *ipv6.Manager
}

// NewSitesHandler creates a new handler.
func NewSitesHandler(mgr *sites.Manager) *SitesHandler {
	return &SitesHandler{manager: mgr}
}

// SetIPv6Manager attaches the shared Direct IPv6 manager singleton for ingress switching & cleanup.
func (h *SitesHandler) SetIPv6Manager(m *ipv6.Manager) {
	h.ipv6Mgr = m
	if m != nil && h.manager != nil {
		h.manager.SetIPv6Hook(func(domain string, enable bool) error {
			_, err := m.SetDomainDirect(domain, enable)
			return err
		})
	}
}

// List handles GET /api/sites.
func (h *SitesHandler) List(c *gin.Context) {
	siteList, err := h.manager.ListSites()
	if err != nil {
		httputil.Error(c, 500, err.Error())
		return
	}
	httputil.Success(c, siteList)
}

// Get handles GET /api/sites/:id.
func (h *SitesHandler) Get(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		httputil.Error(c, 400, "invalid site ID")
		return
	}
	site, err := h.manager.GetSite(id)
	if err != nil {
		httputil.Error(c, 404, err.Error())
		return
	}
	httputil.Success(c, site)
}

// CreateSiteRequest represents the create site form.
type CreateSiteRequest struct {
	Name         string `json:"name" binding:"required"`
	Domain       string `json:"domain" binding:"required"`
	PHPVersion   string `json:"php_version"`
	Preset       string `json:"preset"`
	ProxyPort    int    `json:"proxy_port"`
	RedirectURL  string `json:"redirect_url"`
	RedirectCode int    `json:"redirect_code"`
	IngressMode  string `json:"ingress_mode"`
}

// Create handles POST /api/sites.
func (h *SitesHandler) Create(c *gin.Context) {
	var req CreateSiteRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		httputil.Error(c, http.StatusBadRequest, "name and domain are required")
		return
	}
	ingressMode := strings.ToLower(strings.TrimSpace(req.IngressMode))
	if ingressMode == "" {
		ingressMode = "tunnel"
	}
	if ingressMode != "tunnel" && ingressMode != "ipv6" {
		httputil.Error(c, http.StatusBadRequest, "ingress_mode must be 'tunnel' or 'ipv6'")
		return
	}
	if ingressMode == "ipv6" && config.Get().Mode == config.ModeAndroid {
		httputil.Error(c, http.StatusBadRequest, "Direct IPv6 ingress is only available in Linux/PortixOS mode")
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
	site, err := h.manager.CreateSiteWithOptions(req.Name, fqdn, req.PHPVersion, sites.CreateOptions{
		Preset:       req.Preset,
		ProxyPort:    req.ProxyPort,
		RedirectURL:  req.RedirectURL,
		RedirectCode: req.RedirectCode,
	})
	if err != nil {
		httputil.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	if ingressMode == "ipv6" {
		if h.ipv6Mgr == nil {
			site.IPv6Warning = "Direct IPv6 manager unavailable — site kept on Cloudflare Tunnel"
		} else if _, ipErr := h.ipv6Mgr.SetDomainDirect(site.Domain, true); ipErr != nil {
			site.IPv6Warning = "Kept on Cloudflare Tunnel: " + ipErr.Error()
		} else {
			site.IPv6Direct = true
		}
	}
	httputil.Created(c, site)
}

// UpdateIngress handles PUT /api/sites/:id/ingress (switches between Cloudflare Tunnel and Direct IPv6).
func (h *SitesHandler) UpdateIngress(c *gin.Context) {
	if config.Get().Mode == config.ModeAndroid {
		httputil.Error(c, http.StatusBadRequest, "Direct IPv6 ingress is only available in Linux/PortixOS mode")
		return
	}
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		httputil.Error(c, http.StatusBadRequest, "invalid site ID")
		return
	}
	var req struct {
		Mode string `json:"mode" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		httputil.Error(c, http.StatusBadRequest, "mode is required ('tunnel' or 'ipv6')")
		return
	}
	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	if mode != "tunnel" && mode != "ipv6" {
		httputil.Error(c, http.StatusBadRequest, "mode must be 'tunnel' or 'ipv6'")
		return
	}
	site, err := h.manager.GetSite(id)
	if err != nil {
		httputil.Error(c, http.StatusNotFound, err.Error())
		return
	}
	if h.ipv6Mgr == nil {
		httputil.Error(c, http.StatusServiceUnavailable, "Direct IPv6 manager unavailable")
		return
	}
	if _, err := h.ipv6Mgr.SetDomainDirect(site.Domain, mode == "ipv6"); err != nil {
		httputil.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	updated, err := h.manager.GetSite(id)
	if err != nil {
		httputil.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	httputil.Success(c, updated)
}

// Delete handles DELETE /api/sites/:id?delete_files=true|false (default false).
func (h *SitesHandler) Delete(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		httputil.Error(c, 400, "invalid site ID")
		return
	}
	deleteFiles := c.Query("delete_files") == "true" || c.Query("delete_files") == "1"
	if err := h.manager.DeleteSite(id, deleteFiles); err != nil {
		httputil.Error(c, 500, err.Error())
		return
	}
	msg := "site removed (website files preserved)"
	if deleteFiles {
		msg = "site and website files deleted"
	}
	httputil.Success(c, gin.H{"message": msg, "files_deleted": deleteFiles})
}

// UpdatePHP handles PUT /api/sites/:id/php.
func (h *SitesHandler) UpdatePHP(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		httputil.Error(c, 400, "invalid site ID")
		return
	}
	var req struct {
		Version string `json:"version" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		httputil.Error(c, 400, "version is required")
		return
	}
	if err := h.manager.UpdatePHPVersion(id, req.Version); err != nil {
		httputil.Error(c, 500, err.Error())
		return
	}
	httputil.Success(c, gin.H{"message": "PHP version updated"})
}

// GetNginxConfig handles GET /api/sites/:id/nginx.
func (h *SitesHandler) GetNginxConfig(c *gin.Context) {
	if config.Get().Mode == config.ModeAndroid {
		httputil.Error(c, http.StatusBadRequest, "Nginx config editor is only available in Linux/PortixOS mode")
		return
	}
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		httputil.Error(c, 400, "invalid site ID")
		return
	}
	site, conf, err := h.manager.GetNginxConfig(id)
	if err != nil {
		httputil.Error(c, 404, err.Error())
		return
	}
	httputil.Success(c, gin.H{"site": site, "config": conf})
}

// UpdateNginxConfig handles PUT /api/sites/:id/nginx (runs nginx -t with auto-rollback).
func (h *SitesHandler) UpdateNginxConfig(c *gin.Context) {
	if config.Get().Mode == config.ModeAndroid {
		httputil.Error(c, http.StatusBadRequest, "Nginx config editor is only available in Linux/PortixOS mode")
		return
	}
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		httputil.Error(c, 400, "invalid site ID")
		return
	}
	var req struct {
		Config string `json:"config"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		httputil.Error(c, 400, "config payload is required")
		return
	}
	if err := h.manager.SaveNginxConfig(id, req.Config); err != nil {
		httputil.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	httputil.Success(c, gin.H{"message": "Nginx config tested, saved, and reloaded"})
}

// ApplyPreset handles PUT /api/sites/:id/preset.
func (h *SitesHandler) ApplyPreset(c *gin.Context) {
	if config.Get().Mode == config.ModeAndroid {
		httputil.Error(c, http.StatusBadRequest, "Site presets are only available in Linux/PortixOS mode")
		return
	}
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		httputil.Error(c, 400, "invalid site ID")
		return
	}
	var req struct {
		Preset       string `json:"preset"`
		PHPVersion   string `json:"php_version"`
		ProxyPort    int    `json:"proxy_port"`
		RedirectURL  string `json:"redirect_url"`
		RedirectCode int    `json:"redirect_code"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		httputil.Error(c, 400, "invalid preset payload")
		return
	}
	site, err := h.manager.ApplySitePreset(id, req.PHPVersion, sites.CreateOptions{
		Preset:       req.Preset,
		ProxyPort:    req.ProxyPort,
		RedirectURL:  req.RedirectURL,
		RedirectCode: req.RedirectCode,
	})
	if err != nil {
		httputil.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	httputil.Success(c, site)
}

// GetPHPVersions handles GET /api/sites/php-versions.
func (h *SitesHandler) GetPHPVersions(c *gin.Context) {
	versions := sites.GetInstalledPHP()
	httputil.Success(c, versions)
}
