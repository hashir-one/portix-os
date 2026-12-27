package handlers

import (
	"fmt"

	"github.com/Muhammedhashirm009/portix/internal/config"
	"github.com/Muhammedhashirm009/portix/internal/database"
	"github.com/Muhammedhashirm009/portix/internal/docker"
	"github.com/Muhammedhashirm009/portix/internal/httputil"
	"github.com/Muhammedhashirm009/portix/internal/system"
	"github.com/gin-gonic/gin"
)

// DashboardHandler handles dashboard endpoints
type DashboardHandler struct{}

// NewDashboardHandler creates a new dashboard handler
func NewDashboardHandler() *DashboardHandler {
	return &DashboardHandler{}
}

// GetStats handles GET /api/dashboard/stats
func (h *DashboardHandler) GetStats(c *gin.Context) {
	stats, err := system.GetSystemStats()
	if err != nil {
		httputil.Error(c, 500, "failed to get system stats: "+err.Error())
		return
	}

	httputil.Success(c, stats)
}

// GetServices handles GET /api/dashboard/services
func (h *DashboardHandler) GetServices(c *gin.Context) {
	services := system.GetAllServicesStatus()
	if config.Get().Mode == config.ModeAndroid {
		vmState := docker.GetVMManager().Status().State
		if vmState == "" {
			vmState = "stopped"
		}
		services = append(services, system.ServiceInfo{
			Name:    "docker-vm",
			Status:  vmState,
			Running: vmState == "ready",
			Enabled: true,
		})
		siteCount := 0
		if database.DB() != nil {
			_ = database.DB().QueryRow("SELECT COUNT(*) FROM sites").Scan(&siteCount)
		}
		services = append(services, system.ServiceInfo{
			Name:    "static-sites",
			Status:  fmt.Sprintf("%d hosted", siteCount),
			Running: siteCount > 0,
			Enabled: true,
		})
		services = append(services, system.ServiceInfo{
			Name:    "sqlite-db",
			Status:  "active",
			Running: database.DB() != nil,
			Enabled: true,
		})
	}
	httputil.Success(c, services)
}

// ControlService handles POST /api/services/:name/:action
func (h *DashboardHandler) ControlService(c *gin.Context) {
	name := c.Param("name")
	action := c.Param("action")

	// Whitelist allowed services
	allowed := map[string]bool{
		"nginx": true, "mysql": true, "mariadb": true,
		"docker": true, "redis-server": true,
		"portix": true, "portix-panel-tunnel": true,
		"portix-apps-tunnel": true,
		"php7.4-fpm": true, "php8.0-fpm": true,
		"php8.1-fpm": true, "php8.2-fpm": true, "php8.3-fpm": true,
	}

	if !allowed[name] {
		httputil.Error(c, 400, "service not allowed: "+name)
		return
	}

	if err := system.ControlService(name, action); err != nil {
		httputil.Error(c, 500, err.Error())
		return
	}

	httputil.Success(c, gin.H{"message": name + " " + action + " successful"})
}
