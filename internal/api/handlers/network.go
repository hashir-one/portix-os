package handlers

import (
	"net/http"

	"github.com/Muhammedhashirm009/portix/internal/config"
	"github.com/Muhammedhashirm009/portix/internal/httputil"
	"github.com/Muhammedhashirm009/portix/internal/ipv6"
	"github.com/Muhammedhashirm009/portix/internal/tunnel"
	"github.com/Muhammedhashirm009/portix/internal/wan"
	"github.com/gin-gonic/gin"
)

// NetworkHandler exposes optional Direct IPv6 (Cloudflare Proxied) and future Cellular/SIM WAN endpoints.
type NetworkHandler struct {
	ipv6Mgr *ipv6.Manager
}

// NewNetworkHandler constructs a NetworkHandler bound to the singleton IPv6 manager.
func NewNetworkHandler(tm *tunnel.Manager) *NetworkHandler {
	return &NetworkHandler{ipv6Mgr: ipv6.Get(tm)}
}

func requireNetworkLinux(c *gin.Context) bool {
	if config.Get().Mode == config.ModeAndroid {
		httputil.Error(c, http.StatusBadRequest, "Direct IPv6 / Linux firewall controls are only available on PortixOS Linux")
		return false
	}
	return true
}

// GetIPv6Status handles GET /api/network/ipv6/status.
func (h *NetworkHandler) GetIPv6Status(c *gin.Context) {
	if !requireNetworkLinux(c) {
		return
	}
	httputil.Success(c, h.ipv6Mgr.GetStatus())
}

// ProbeIPv6 handles POST /api/network/ipv6/probe.
func (h *NetworkHandler) ProbeIPv6(c *gin.Context) {
	if !requireNetworkLinux(c) {
		return
	}
	st, err := h.ipv6Mgr.ProbeInbound()
	if err != nil {
		c.JSON(http.StatusOK, gin.H{"success": false, "error": err.Error(), "data": st})
		return
	}
	httputil.Success(c, st)
}

// ConfigureIPv6 handles PUT /api/network/ipv6/config.
func (h *NetworkHandler) ConfigureIPv6(c *gin.Context) {
	if !requireNetworkLinux(c) {
		return
	}
	var req struct {
		Enabled bool     `json:"enabled"`
		Domains []string `json:"domains"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		httputil.Error(c, http.StatusBadRequest, "invalid IPv6 config payload")
		return
	}
	st, err := h.ipv6Mgr.Configure(req.Enabled, req.Domains)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": err.Error(), "data": st})
		return
	}
	httputil.Success(c, st)
}

// RevertIPv6 handles POST /api/network/ipv6/revert.
func (h *NetworkHandler) RevertIPv6(c *gin.Context) {
	if !requireNetworkLinux(c) {
		return
	}
	st, err := h.ipv6Mgr.RevertAll("Reverted to Cloudflare Tunnel by user")
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error(), "data": st})
		return
	}
	httputil.Success(c, st)
}

// SaveOriginCert handles POST /api/network/ipv6/cert.
func (h *NetworkHandler) SaveOriginCert(c *gin.Context) {
	if !requireNetworkLinux(c) {
		return
	}
	var req struct {
		CertPEM string `json:"cert_pem" binding:"required"`
		KeyPEM  string `json:"key_pem" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		httputil.Error(c, http.StatusBadRequest, "cert_pem and key_pem are required")
		return
	}
	if err := h.ipv6Mgr.SaveOriginCert(req.CertPEM, req.KeyPEM); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": err.Error(), "data": h.ipv6Mgr.GetStatus()})
		return
	}
	httputil.Success(c, h.ipv6Mgr.GetStatus())
}

// DeleteOriginCert handles DELETE /api/network/ipv6/cert.
func (h *NetworkHandler) DeleteOriginCert(c *gin.Context) {
	if !requireNetworkLinux(c) {
		return
	}
	if err := h.ipv6Mgr.RemoveOriginCert(); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error(), "data": h.ipv6Mgr.GetStatus()})
		return
	}
	httputil.Success(c, h.ipv6Mgr.GetStatus())
}

// GetWANStatus handles GET /api/network/wan/status (read-only Cellular/SIM scaffolding).
func (h *NetworkHandler) GetWANStatus(c *gin.Context) {
	httputil.Success(c, wan.ProbeCellular())
}

// UpdateWANConfig handles PUT /api/network/wan/config (stores future SIM/APN preferences).
func (h *NetworkHandler) UpdateWANConfig(c *gin.Context) {
	var cfg wan.Config
	if err := c.ShouldBindJSON(&cfg); err != nil {
		httputil.Error(c, http.StatusBadRequest, "invalid WAN config payload")
		return
	}
	if err := wan.SaveConfig(cfg); err != nil {
		httputil.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	httputil.Success(c, wan.ProbeCellular())
}
