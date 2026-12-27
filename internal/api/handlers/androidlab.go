package handlers

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Muhammedhashirm009/portix/internal/androidlab"
	"github.com/Muhammedhashirm009/portix/internal/config"
	"github.com/Muhammedhashirm009/portix/internal/httputil"
	"github.com/Muhammedhashirm009/portix/internal/svc"
	"github.com/gin-gonic/gin"
)

// AndroidLabHandler exposes device health, keep-alive diagnostics, and localhost-ADB app testing.
type AndroidLabHandler struct {
	cfg *config.Config
	adb *androidlab.ADBClient
}

func NewAndroidLabHandler(cfg *config.Config) *AndroidLabHandler {
	return &AndroidLabHandler{
		cfg: cfg,
		adb: androidlab.NewADBClientWithKeys(cfg.ADBAddr, filepath.Join(cfg.DataDir, "adb")),
	}
}

func (h *AndroidLabHandler) GetStatus(c *gin.Context) {
	t, err := androidlab.GetTelemetry()
	if err != nil {
		httputil.Error(c, http.StatusInternalServerError, "telemetry error: "+err.Error())
		return
	}
	state := h.adb.State()
	httputil.Success(c, gin.H{
		"telemetry":          t,
		"adb_available":      state == "connected",
		"adb_state":          state,
		"adb_port_open":      h.adb.PortOpen(),
		"adb_binary_present": h.adb.BinaryPresent(),
		"adb_native_ready":   true,
		"adb_addr":           h.adb.Addr,
		"svc_mode":           svc.Default().Mode(),
	})
}

func (h *AndroidLabHandler) ConnectADB(c *gin.Context) {
	if err := h.adb.Authorize(); err != nil {
		httputil.Error(c, http.StatusServiceUnavailable, err.Error())
		return
	}
	httputil.Success(c, gin.H{"message": "Local ADB authorized and connected", "adb_state": "connected"})
}

func (h *AndroidLabHandler) ListApps(c *gin.Context) {
	pkgs, err := h.adb.ListUserApps()
	if err != nil {
		httputil.Error(c, http.StatusServiceUnavailable, "Local ADB unavailable ("+h.adb.Addr+"): "+err.Error())
		return
	}
	httputil.Success(c, gin.H{"packages": pkgs})
}

func (h *AndroidLabHandler) InstallAPK(c *gin.Context) {
	file, err := c.FormFile("apk")
	if err != nil {
		httputil.Error(c, http.StatusBadRequest, "missing apk file field")
		return
	}
	if !strings.HasSuffix(strings.ToLower(file.Filename), ".apk") {
		httputil.Error(c, http.StatusBadRequest, "only .apk files are accepted")
		return
	}
	if file.Size > 500*1024*1024 {
		httputil.Error(c, http.StatusBadRequest, "apk exceeds 500 MB limit")
		return
	}

	tmpDir := filepath.Join(h.cfg.DataDir, "tmp")
	_ = os.MkdirAll(tmpDir, 0700)
	dst := filepath.Join(tmpDir, fmt.Sprintf("upload-%d.apk", time.Now().UnixNano()))
	if err := c.SaveUploadedFile(file, dst); err != nil {
		httputil.Error(c, http.StatusInternalServerError, "save apk failed: "+err.Error())
		return
	}
	defer os.Remove(dst)

	out, err := h.adb.InstallAPK(dst)
	if err != nil {
		httputil.Error(c, http.StatusInternalServerError, "install failed: "+out)
		return
	}
	httputil.Success(c, gin.H{"message": "APK installed", "output": out})
}

func (h *AndroidLabHandler) LaunchApp(c *gin.Context) {
	pkg := c.Param("pkg")
	if err := h.adb.LaunchApp(pkg); err != nil {
		httputil.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	httputil.Success(c, gin.H{"message": "Launched " + pkg})
}

func (h *AndroidLabHandler) StopApp(c *gin.Context) {
	pkg := c.Param("pkg")
	if err := h.adb.StopApp(pkg); err != nil {
		httputil.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	httputil.Success(c, gin.H{"message": "Stopped " + pkg})
}

func (h *AndroidLabHandler) UninstallApp(c *gin.Context) {
	pkg := c.Param("pkg")
	if err := h.adb.UninstallApp(pkg); err != nil {
		httputil.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	httputil.Success(c, gin.H{"message": "Uninstalled " + pkg})
}

func (h *AndroidLabHandler) Screenshot(c *gin.Context) {
	data, err := h.adb.ScreenshotPNG()
	if err != nil {
		httputil.Error(c, http.StatusServiceUnavailable, "screenshot failed: "+err.Error())
		return
	}
	c.Data(http.StatusOK, "image/png", data)
}

func (h *AndroidLabHandler) ServiceLogs(c *gin.Context) {
	name := c.Param("name")
	switch name {
	case "portix-server", "docker-vm":
		path := filepath.Join(h.cfg.LogDir, name+".log")
		data, err := os.ReadFile(path)
		if err != nil {
			httputil.Success(c, gin.H{"name": name, "logs": "(no logs yet)"})
			return
		}
		lines := strings.Split(string(data), "\n")
		if len(lines) > 120 {
			lines = lines[len(lines)-120:]
		}
		httputil.Success(c, gin.H{"name": name, "logs": strings.TrimSpace(strings.Join(lines, "\n"))})
		return
	}
	allowed := map[string]bool{
		"portix-panel-tunnel": true,
		"portix-apps-tunnel":  true,
		"nginx":               true,
	}
	if !allowed[name] {
		httputil.Error(c, http.StatusBadRequest, "log not allowed: "+name)
		return
	}
	out, err := svc.Default().TailLogs(name, 100)
	if err != nil {
		httputil.Success(c, gin.H{"name": name, "logs": "(no logs yet)"})
		return
	}
	httputil.Success(c, gin.H{"name": name, "logs": out})
}
