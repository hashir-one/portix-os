package handlers

import (
	"net/http"

	"github.com/Muhammedhashirm009/portix/internal/alerts"
	"github.com/Muhammedhashirm009/portix/internal/httputil"
	"github.com/gin-gonic/gin"
)

// AlertsHandler manages Gmail SMTP alert configuration and live status.
type AlertsHandler struct{}

func NewAlertsHandler() *AlertsHandler {
	return &AlertsHandler{}
}

func (h *AlertsHandler) GetConfig(c *gin.Context) {
	mgr := alerts.Get()
	if mgr == nil {
		httputil.Error(c, http.StatusServiceUnavailable, "Alert manager unavailable")
		return
	}
	httputil.Success(c, gin.H{
		"config": mgr.GetConfigView(),
		"status": mgr.GetStatus(),
	})
}

func (h *AlertsHandler) UpdateConfig(c *gin.Context) {
	mgr := alerts.Get()
	if mgr == nil {
		httputil.Error(c, http.StatusServiceUnavailable, "Alert manager unavailable")
		return
	}
	var req alerts.UpdateRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		httputil.Error(c, http.StatusBadRequest, "Invalid alerts payload")
		return
	}
	view, err := mgr.UpdateConfig(req)
	if err != nil {
		httputil.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	httputil.Success(c, gin.H{
		"message": "Email alert settings saved",
		"config":  view,
		"status":  mgr.GetStatus(),
	})
}

func (h *AlertsHandler) SendTest(c *gin.Context) {
	mgr := alerts.Get()
	if mgr == nil {
		httputil.Error(c, http.StatusServiceUnavailable, "Alert manager unavailable")
		return
	}
	if err := mgr.SendTest(); err != nil {
		httputil.Error(c, http.StatusBadGateway, "Test email failed: "+err.Error())
		return
	}
	httputil.Success(c, gin.H{
		"message": "Test email sent — check your inbox",
		"status":  mgr.GetStatus(),
	})
}
