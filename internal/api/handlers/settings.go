package handlers

import (
	"net/http"

	"github.com/Muhammedhashirm009/portix/internal/config"
	"github.com/Muhammedhashirm009/portix/internal/httputil"
	"github.com/gin-gonic/gin"
)

// SettingsHandler exposes persistent panel settings without requiring CLI edits.
type SettingsHandler struct{}

func NewSettingsHandler() *SettingsHandler {
	return &SettingsHandler{}
}

func (h *SettingsHandler) Get(c *gin.Context) {
	cfg := config.Get()
	httputil.Success(c, gin.H{
		"mode":                cfg.Mode,
		"port":                cfg.Port,
		"allow_direct_access": cfg.AllowDirectAccess,
		"session_expiry":      cfg.SessionExpiry,
		"docker_vm_ram_mb":    cfg.DockerVMRamMB,
		"docker_vm_cpus":      cfg.DockerVMCPUs,
		"thermal_docker_c":    45,
		"thermal_server_c":    46,
	})
}

func (h *SettingsHandler) Update(c *gin.Context) {
	var req struct {
		AllowDirectAccess *bool `json:"allow_direct_access"`
		SessionExpiry     *int  `json:"session_expiry"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		httputil.Error(c, http.StatusBadRequest, "Invalid settings payload")
		return
	}
	if req.SessionExpiry != nil && (*req.SessionExpiry < 1 || *req.SessionExpiry > 720) {
		httputil.Error(c, http.StatusBadRequest, "session_expiry must be between 1 and 720 hours")
		return
	}
	cfg := config.Get()
	if err := cfg.Update(func(cur *config.Config) {
		if req.AllowDirectAccess != nil {
			cur.AllowDirectAccess = *req.AllowDirectAccess
		}
		if req.SessionExpiry != nil {
			cur.SessionExpiry = *req.SessionExpiry
		}
	}); err != nil {
		httputil.Error(c, http.StatusInternalServerError, "Failed to save settings: "+err.Error())
		return
	}
	httputil.Success(c, gin.H{
		"message":             "Settings saved",
		"allow_direct_access": cfg.AllowDirectAccess,
		"session_expiry":      cfg.SessionExpiry,
	})
}
