package handlers

import (
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/Muhammedhashirm009/portix/internal/config"
	"github.com/Muhammedhashirm009/portix/internal/database"
	"github.com/Muhammedhashirm009/portix/internal/httputil"
	"github.com/gin-gonic/gin"
)

// SupervisorApp represents a lightweight OpenRC supervise-daemon background worker.
type SupervisorApp struct {
	ID        int    `json:"id"`
	Name      string `json:"name"`
	Preset    string `json:"preset"`
	Command   string `json:"command"`
	WorkDir   string `json:"work_dir"`
	RunUser   string `json:"run_user"`
	Autostart bool   `json:"autostart"`
	Status    string `json:"status"`
	LogSize   int64  `json:"log_size"`
	CreatedAt string `json:"created_at"`
}

// SupervisorHandler manages custom background daemons via Alpine OpenRC supervise-daemon (zero Python bloat).
type SupervisorHandler struct {
	initDir   string
	workerDir string
	logDir    string
	runCmd    func(name string, args ...string) (string, error)
}

var (
	supSlugRe      = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)
	supAllowedUser = map[string]bool{"root": true, "nobody": true, "www-data": true, "nginx": true}
)

// NewSupervisorHandler creates a SupervisorHandler using standard Alpine OpenRC paths.
func NewSupervisorHandler() *SupervisorHandler {
	return &SupervisorHandler{
		initDir:   "/etc/init.d",
		workerDir: "/etc/portix/workers",
		logDir:    "/var/log/portix",
		runCmd: func(name string, args ...string) (string, error) {
			out, err := exec.Command(name, args...).CombinedOutput()
			return strings.TrimSpace(string(out)), err
		},
	}
}

func requireSupervisorLinux(c *gin.Context) bool {
	if config.Get().Mode == config.ModeAndroid {
		httputil.Error(c, http.StatusBadRequest, "Process Supervisor is only available in Linux/PortixOS mode")
		return false
	}
	return true
}

func validateSupervisorApp(app *SupervisorApp) error {
	app.Name = strings.ToLower(strings.TrimSpace(app.Name))
	if !supSlugRe.MatchString(app.Name) {
		return fmt.Errorf("worker name must be lowercase alphanumeric/hyphens/underscores (1-32 chars)")
	}
	app.Command = strings.TrimSpace(app.Command)
	if app.Command == "" {
		return fmt.Errorf("command is required")
	}
	if len(app.Command) > 512 || strings.ContainsAny(app.Command, "\r\n") {
		return fmt.Errorf("command must be a single line under 512 characters")
	}
	app.WorkDir = strings.TrimSpace(app.WorkDir)
	if app.WorkDir == "" {
		app.WorkDir = "/var/www"
	}
	app.WorkDir = path.Clean(app.WorkDir)
	if !strings.HasPrefix(app.WorkDir, "/") || strings.ContainsAny(app.WorkDir, "\r\n\"'`$;|&\\") {
		return fmt.Errorf("invalid working directory")
	}
	app.RunUser = strings.TrimSpace(app.RunUser)
	if app.RunUser == "" {
		app.RunUser = "root"
	}
	if !supAllowedUser[app.RunUser] {
		return fmt.Errorf("run_user must be one of: root, www-data, nginx, nobody")
	}
	app.Preset = strings.ToLower(strings.TrimSpace(app.Preset))
	if app.Preset == "" {
		app.Preset = "custom"
	}
	return nil
}

func (h *SupervisorHandler) serviceName(name string) string {
	return "portix-app-" + name
}

func (h *SupervisorHandler) initPath(name string) string {
	return filepath.Join(h.initDir, h.serviceName(name))
}

func (h *SupervisorHandler) launcherPath(name string) string {
	return filepath.Join(h.workerDir, name+".sh")
}

func (h *SupervisorHandler) logPath(name string) string {
	return filepath.Join(h.logDir, "app-"+name+".log")
}

func renderWorkerLauncher(workDir, command string) string {
	return fmt.Sprintf("#!/bin/sh\ncd \"%s\" || exit 1\nexec %s\n", workDir, command)
}

func renderOpenRCWorkerScript(svcName, launcherPath, workDir, runUser, logPath string) string {
	return fmt.Sprintf(`#!/sbin/openrc-run
name="%s"
description="Portix managed worker: %s"
supervisor="supervise-daemon"
command="%s"
directory="%s"
command_user="%s"
output_log="%s"
error_log="%s"
respawn_delay=5
respawn_max=0

depend() {
    need net
    after localmount mariadb nginx
}
`, svcName, svcName, launcherPath, workDir, runUser, logPath, logPath)
}

func (h *SupervisorHandler) writeScripts(app SupervisorApp) error {
	if err := os.MkdirAll(h.workerDir, 0755); err != nil {
		return err
	}
	if err := os.MkdirAll(h.logDir, 0755); err != nil {
		return err
	}
	if err := os.MkdirAll(h.initDir, 0755); err != nil {
		return err
	}
	lp := h.launcherPath(app.Name)
	if err := os.WriteFile(lp, []byte(renderWorkerLauncher(app.WorkDir, app.Command)), 0755); err != nil {
		return err
	}
	logP := h.logPath(app.Name)
	if f, err := os.OpenFile(logP, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644); err == nil {
		_ = f.Close()
	}
	ip := h.initPath(app.Name)
	script := renderOpenRCWorkerScript(h.serviceName(app.Name), lp, app.WorkDir, app.RunUser, logP)
	return os.WriteFile(ip, []byte(script), 0755)
}

func (h *SupervisorHandler) queryStatus(name string) string {
	out, err := h.runCmd("rc-service", h.serviceName(name), "status")
	low := strings.ToLower(out)
	if err == nil && strings.Contains(low, "started") {
		return "started"
	}
	if strings.Contains(low, "crashed") {
		return "crashed"
	}
	return "stopped"
}

func (h *SupervisorHandler) getAppByName(name string) (SupervisorApp, error) {
	var a SupervisorApp
	var auto int
	err := database.DB().QueryRow(
		"SELECT id, name, COALESCE(preset,'custom'), command, COALESCE(work_dir,'/var/www'), COALESCE(run_user,'root'), COALESCE(autostart,1), COALESCE(created_at,'') FROM supervisor_apps WHERE name = ?",
		name,
	).Scan(&a.ID, &a.Name, &a.Preset, &a.Command, &a.WorkDir, &a.RunUser, &auto, &a.CreatedAt)
	a.Autostart = auto != 0
	return a, err
}

// List handles GET /api/supervisor.
func (h *SupervisorHandler) List(c *gin.Context) {
	if !requireSupervisorLinux(c) {
		return
	}
	rows, err := database.DB().Query(
		"SELECT id, name, COALESCE(preset,'custom'), command, COALESCE(work_dir,'/var/www'), COALESCE(run_user,'root'), COALESCE(autostart,1), COALESCE(created_at,'') FROM supervisor_apps ORDER BY name ASC",
	)
	if err != nil {
		httputil.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()
	var list []SupervisorApp
	for rows.Next() {
		var a SupervisorApp
		var auto int
		if err := rows.Scan(&a.ID, &a.Name, &a.Preset, &a.Command, &a.WorkDir, &a.RunUser, &auto, &a.CreatedAt); err != nil {
			continue
		}
		a.Autostart = auto != 0
		a.Status = h.queryStatus(a.Name)
		if st, err := os.Stat(h.logPath(a.Name)); err == nil {
			a.LogSize = st.Size()
		}
		list = append(list, a)
	}
	if list == nil {
		list = []SupervisorApp{}
	}
	httputil.Success(c, gin.H{"apps": list})
}

// Create handles POST /api/supervisor.
func (h *SupervisorHandler) Create(c *gin.Context) {
	if !requireSupervisorLinux(c) {
		return
	}
	var req struct {
		Name      string `json:"name"`
		Preset    string `json:"preset"`
		Command   string `json:"command"`
		WorkDir   string `json:"work_dir"`
		RunUser   string `json:"run_user"`
		Autostart *bool  `json:"autostart"`
		StartNow  *bool  `json:"start_now"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		httputil.Error(c, http.StatusBadRequest, "invalid worker payload")
		return
	}
	app := SupervisorApp{
		Name:      req.Name,
		Preset:    req.Preset,
		Command:   req.Command,
		WorkDir:   req.WorkDir,
		RunUser:   req.RunUser,
		Autostart: req.Autostart == nil || *req.Autostart,
	}
	if err := validateSupervisorApp(&app); err != nil {
		httputil.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	if err := h.writeScripts(app); err != nil {
		httputil.Error(c, http.StatusInternalServerError, "failed to write OpenRC worker scripts: "+err.Error())
		return
	}
	autoInt := 0
	if app.Autostart {
		autoInt = 1
	}
	res, err := database.DB().Exec(
		"INSERT INTO supervisor_apps (name, preset, command, work_dir, run_user, autostart) VALUES (?, ?, ?, ?, ?, ?)",
		app.Name, app.Preset, app.Command, app.WorkDir, app.RunUser, autoInt,
	)
	if err != nil {
		_ = os.Remove(h.initPath(app.Name))
		_ = os.Remove(h.launcherPath(app.Name))
		httputil.Error(c, http.StatusConflict, "worker name already exists or DB error: "+err.Error())
		return
	}
	id, _ := res.LastInsertId()
	app.ID = int(id)

	if app.Autostart {
		_, _ = h.runCmd("rc-update", "add", h.serviceName(app.Name), "default")
	}
	if req.StartNow != nil && *req.StartNow {
		if out, err := h.runCmd("rc-service", h.serviceName(app.Name), "start"); err != nil {
			app.Status = "stopped"
			httputil.Created(c, gin.H{"app": app, "warning": "created, but start failed: " + out})
			return
		}
	}
	app.Status = h.queryStatus(app.Name)
	httputil.Created(c, app)
}

// Update handles PUT /api/supervisor/:name.
func (h *SupervisorHandler) Update(c *gin.Context) {
	if !requireSupervisorLinux(c) {
		return
	}
	name := strings.ToLower(strings.TrimSpace(c.Param("name")))
	if !supSlugRe.MatchString(name) {
		httputil.Error(c, http.StatusBadRequest, "invalid worker name")
		return
	}
	existing, err := h.getAppByName(name)
	if err != nil {
		httputil.Error(c, http.StatusNotFound, "worker not found")
		return
	}
	var req struct {
		Preset    *string `json:"preset"`
		Command   *string `json:"command"`
		WorkDir   *string `json:"work_dir"`
		RunUser   *string `json:"run_user"`
		Autostart *bool   `json:"autostart"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		httputil.Error(c, http.StatusBadRequest, "invalid payload")
		return
	}
	if req.Preset != nil {
		existing.Preset = *req.Preset
	}
	if req.Command != nil {
		existing.Command = *req.Command
	}
	if req.WorkDir != nil {
		existing.WorkDir = *req.WorkDir
	}
	if req.RunUser != nil {
		existing.RunUser = *req.RunUser
	}
	if req.Autostart != nil {
		existing.Autostart = *req.Autostart
	}
	if err := validateSupervisorApp(&existing); err != nil {
		httputil.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	if err := h.writeScripts(existing); err != nil {
		httputil.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	autoInt := 0
	if existing.Autostart {
		autoInt = 1
		_, _ = h.runCmd("rc-update", "add", h.serviceName(name), "default")
	} else {
		_, _ = h.runCmd("rc-update", "del", h.serviceName(name), "default")
	}
	_, _ = database.DB().Exec(
		"UPDATE supervisor_apps SET preset=?, command=?, work_dir=?, run_user=?, autostart=?, updated_at=CURRENT_TIMESTAMP WHERE name=?",
		existing.Preset, existing.Command, existing.WorkDir, existing.RunUser, autoInt, name,
	)
	if h.queryStatus(name) == "started" {
		_, _ = h.runCmd("rc-service", h.serviceName(name), "restart")
	}
	existing.Status = h.queryStatus(name)
	httputil.Success(c, existing)
}

// Action handles POST /api/supervisor/:name/:action (start|stop|restart).
func (h *SupervisorHandler) Action(c *gin.Context) {
	if !requireSupervisorLinux(c) {
		return
	}
	name := strings.ToLower(strings.TrimSpace(c.Param("name")))
	action := strings.ToLower(strings.TrimSpace(c.Param("action")))
	if !supSlugRe.MatchString(name) {
		httputil.Error(c, http.StatusBadRequest, "invalid worker name")
		return
	}
	if action != "start" && action != "stop" && action != "restart" {
		httputil.Error(c, http.StatusBadRequest, "action must be start, stop, or restart")
		return
	}
	if _, err := h.getAppByName(name); err != nil {
		httputil.Error(c, http.StatusNotFound, "worker not found")
		return
	}
	out, err := h.runCmd("rc-service", h.serviceName(name), action)
	if err != nil {
		httputil.Error(c, http.StatusInternalServerError, "service "+action+" failed: "+out)
		return
	}
	httputil.Success(c, gin.H{"name": name, "action": action, "status": h.queryStatus(name), "output": out})
}

// Logs handles GET /api/supervisor/:name/logs.
func (h *SupervisorHandler) Logs(c *gin.Context) {
	if !requireSupervisorLinux(c) {
		return
	}
	name := strings.ToLower(strings.TrimSpace(c.Param("name")))
	if !supSlugRe.MatchString(name) {
		httputil.Error(c, http.StatusBadRequest, "invalid worker name")
		return
	}
	raw, sz, err := readFileTail(h.logPath(name), 32*1024)
	if err != nil {
		httputil.Success(c, gin.H{"name": name, "size": 0, "content": ""})
		return
	}
	httputil.Success(c, gin.H{"name": name, "size": sz, "content": raw})
}

// Delete handles DELETE /api/supervisor/:name.
func (h *SupervisorHandler) Delete(c *gin.Context) {
	if !requireSupervisorLinux(c) {
		return
	}
	name := strings.ToLower(strings.TrimSpace(c.Param("name")))
	if !supSlugRe.MatchString(name) {
		httputil.Error(c, http.StatusBadRequest, "invalid worker name")
		return
	}
	if _, err := h.getAppByName(name); err != nil {
		httputil.Error(c, http.StatusNotFound, "worker not found")
		return
	}
	_, _ = h.runCmd("rc-service", h.serviceName(name), "stop")
	_, _ = h.runCmd("rc-update", "del", h.serviceName(name), "default")
	_ = os.Remove(h.initPath(name))
	_ = os.Remove(h.launcherPath(name))
	if _, err := database.DB().Exec("DELETE FROM supervisor_apps WHERE name = ?", name); err != nil {
		httputil.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	httputil.Success(c, gin.H{"deleted": name})
}
