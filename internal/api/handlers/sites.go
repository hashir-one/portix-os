package handlers

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/Muhammedhashirm009/portix/internal/config"
	"github.com/Muhammedhashirm009/portix/internal/httputil"
	"github.com/Muhammedhashirm009/portix/internal/sites"
	"github.com/gin-gonic/gin"
)

// SitesHandler handles site management endpoints.
type SitesHandler struct {
	manager *sites.Manager
}

// NewSitesHandler creates a new handler.
func NewSitesHandler(mgr *sites.Manager) *SitesHandler {
	return &SitesHandler{manager: mgr}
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
}

// Create handles POST /api/sites.
func (h *SitesHandler) Create(c *gin.Context) {
	var req CreateSiteRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		httputil.Error(c, http.StatusBadRequest, "name and domain are required")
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
	httputil.Created(c, site)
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
