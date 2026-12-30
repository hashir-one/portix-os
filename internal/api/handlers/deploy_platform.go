package handlers

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/Muhammedhashirm009/portix/internal/config"
	"github.com/Muhammedhashirm009/portix/internal/database"
	"github.com/Muhammedhashirm009/portix/internal/docker"
	"github.com/Muhammedhashirm009/portix/internal/httputil"
	"github.com/Muhammedhashirm009/portix/internal/portmanager"
	"github.com/Muhammedhashirm009/portix/internal/validate"
	"github.com/gin-gonic/gin"
)

const minDeployFreeBytes uint64 = 512 << 20 // 512 MiB

// DeployApp represents a persistent PaaS service definition stored in SQLite (Heroku/Koyeb style).
type DeployApp struct {
	ID                int                  `json:"id"`
	Name              string               `json:"name"`
	SourceType        string               `json:"source_type"` // "git" | "image"
	RepoURL           string               `json:"repo_url"`
	Branch            string               `json:"branch"`
	DockerfilePath    string               `json:"dockerfile_path"`
	BuildContext      string               `json:"build_context"`
	ImageTag          string               `json:"image_tag"`
	HostPort          int                  `json:"host_port"`
	InternalPort      int                  `json:"internal_port"`
	TunnelDomain      string               `json:"tunnel_domain"`
	EnvVars           []docker.EnvVar      `json:"env_vars"`
	BuildArgs         []docker.EnvVar      `json:"build_args"`
	Volumes           []docker.VolumeMount `json:"volumes"`
	HealthPath        string               `json:"health_path"`
	RestartPolicy     string               `json:"restart_policy"`
	ActiveContainerID string               `json:"active_container_id"`
	Status            string               `json:"status"`
	LiveState         string               `json:"live_state,omitempty"`
	LastDeployID      string               `json:"last_deploy_id"`
	CreatedAt         string               `json:"created_at"`
	UpdatedAt         string               `json:"updated_at"`
}

func validateRelPath(label, raw string) error {
	s := strings.TrimSpace(raw)
	if s == "" || s == "." {
		return nil
	}
	if strings.ContainsAny(s, "\x00\r\n") {
		return fmt.Errorf("invalid %s: control character", label)
	}
	clean := filepath.Clean(filepath.FromSlash(s))
	if filepath.IsAbs(clean) || strings.HasPrefix(clean, "..") {
		return fmt.Errorf("invalid %s %q: must be relative inside the repository", label, raw)
	}
	return nil
}

func recoverStaleDeploys() {
	db := database.DB()
	if db == nil {
		return
	}
	_, _ = db.Exec(`
		UPDATE deploy_history
		SET status='failed', step='Interrupted by server restart', error='Interrupted by server restart', complete=1
		WHERE complete = 0
	`)
	_, _ = db.Exec(`
		UPDATE deploy_apps
		SET status='failed', updated_at=CURRENT_TIMESTAMP
		WHERE status = 'deploying'
	`)
}

func upsertDockerAppRow(containerID, name, domain string, hostPort, internalPort int, image, status string, volumes []docker.VolumeMount) error {
	db := database.DB()
	if db == nil {
		return nil
	}
	volsJSON, _ := json.Marshal(volumes)
	if len(volumes) == 0 {
		volsJSON = []byte("[]")
	}
	_, err := db.Exec(`
		INSERT INTO docker_apps (container_id, name, domain, mapped_port, internal_port, image, status, volumes, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, CURRENT_TIMESTAMP)
		ON CONFLICT(name) DO UPDATE SET
			container_id=excluded.container_id,
			domain=excluded.domain,
			mapped_port=excluded.mapped_port,
			internal_port=excluded.internal_port,
			image=excluded.image,
			status=excluded.status,
			volumes=excluded.volumes,
			updated_at=CURRENT_TIMESTAMP`,
		containerID, name, domain, hostPort, internalPort, image, status, string(volsJSON),
	)
	return err
}

func saveDeployHistory(s *DeployStatus, appName, trigger, ref, imageTag string) {
	snap := snapshotFromStatus(s)
	stepsBytes, _ := json.Marshal(snap.Steps)
	completeInt := 0
	if snap.Complete {
		completeInt = 1
	}
	_, _ = database.DB().Exec(`
		INSERT OR REPLACE INTO deploy_history
		(id, app_name, trigger, ref, status, step, steps_json, log, error, image_tag, container_id, port, internal_port, tunnel_domain, tunnel_status, started_at, elapsed_sec, complete)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		snap.ID, appName, trigger, ref, snap.Status, snap.Step, string(stepsBytes),
		snap.Log, snap.Error, imageTag, snap.ContainerID, snap.Port, snap.InternalPort,
		snap.TunnelDomain, snap.TunnelStatus, snap.StartedAt, snap.ElapsedSec, completeInt,
	)
}

func loadDeployHistoryByID(id string) (DeployStatusSnapshot, bool) {
	var snap DeployStatusSnapshot
	var stepsJSON string
	var completeInt int
	err := database.DB().QueryRow(`
		SELECT id, app_name, status, step, steps_json, log, error, container_id, port, internal_port, tunnel_domain, tunnel_status, started_at, elapsed_sec, complete
		FROM deploy_history WHERE id = ?`, id).Scan(
		&snap.ID, &snap.Name, &snap.Status, &snap.Step, &stepsJSON, &snap.Log, &snap.Error,
		&snap.ContainerID, &snap.Port, &snap.InternalPort, &snap.TunnelDomain, &snap.TunnelStatus,
		&snap.StartedAt, &snap.ElapsedSec, &completeInt,
	)
	if err != nil {
		return DeployStatusSnapshot{}, false
	}
	snap.Complete = completeInt == 1
	_ = json.Unmarshal([]byte(stepsJSON), &snap.Steps)
	return snap, true
}

func listDeployHistoryForApp(appName string, limit int) []map[string]any {
	rows, err := database.DB().Query(`
		SELECT id, app_name, trigger, ref, status, step, steps_json, log, error, image_tag, container_id, port, internal_port, tunnel_domain, tunnel_status, started_at, elapsed_sec, complete
		FROM deploy_history WHERE app_name = ? ORDER BY started_at DESC LIMIT ?`, appName, limit)
	if err != nil {
		return []map[string]any{}
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, name, trigger, ref, status, step, stepsJSON, logStr, errStr, img, cid, dom, tstat string
		var port, iport, completeInt int
		var started, elapsed int64
		if err := rows.Scan(&id, &name, &trigger, &ref, &status, &step, &stepsJSON, &logStr, &errStr, &img, &cid, &port, &iport, &dom, &tstat, &started, &elapsed, &completeInt); err != nil {
			continue
		}
		steps := map[string]string{}
		_ = json.Unmarshal([]byte(stepsJSON), &steps)
		out = append(out, map[string]any{
			"id": id, "app_name": name, "trigger": trigger, "ref": ref,
			"status": status, "step": step, "steps": steps, "log": logStr,
			"error": errStr, "image_tag": img, "container_id": cid,
			"port": port, "internal_port": iport, "tunnel_domain": dom,
			"tunnel_status": tstat, "started_at": started, "elapsed_sec": elapsed,
			"complete": completeInt == 1,
		})
	}
	return out
}

func upsertDeployApp(app *DeployApp) error {
	envBytes, _ := json.Marshal(app.EnvVars)
	baBytes, _ := json.Marshal(app.BuildArgs)
	volBytes, _ := json.Marshal(app.Volumes)
	if len(app.Volumes) == 0 {
		volBytes = []byte("[]")
	}
	if app.DockerfilePath == "" {
		app.DockerfilePath = "Dockerfile"
	}
	if app.BuildContext == "" {
		app.BuildContext = "."
	}
	if app.HealthPath == "" {
		app.HealthPath = "/"
	}
	if app.RestartPolicy == "" {
		app.RestartPolicy = "unless-stopped"
	}
	_, err := database.DB().Exec(`
		INSERT INTO deploy_apps
		(name, source_type, repo_url, branch, dockerfile_path, build_context, image_tag, host_port, internal_port, tunnel_domain, env_json, build_args_json, volumes_json, health_path, restart_policy, active_container_id, status, last_deploy_id, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, CURRENT_TIMESTAMP)
		ON CONFLICT(name) DO UPDATE SET
			source_type=excluded.source_type,
			repo_url=excluded.repo_url,
			branch=excluded.branch,
			dockerfile_path=excluded.dockerfile_path,
			build_context=excluded.build_context,
			image_tag=excluded.image_tag,
			host_port=excluded.host_port,
			internal_port=excluded.internal_port,
			tunnel_domain=excluded.tunnel_domain,
			env_json=excluded.env_json,
			build_args_json=excluded.build_args_json,
			volumes_json=excluded.volumes_json,
			health_path=excluded.health_path,
			restart_policy=excluded.restart_policy,
			active_container_id=excluded.active_container_id,
			status=excluded.status,
			last_deploy_id=excluded.last_deploy_id,
			updated_at=CURRENT_TIMESTAMP`,
		app.Name, app.SourceType, app.RepoURL, app.Branch, app.DockerfilePath, app.BuildContext,
		app.ImageTag, app.HostPort, app.InternalPort, app.TunnelDomain, string(envBytes), string(baBytes),
		string(volBytes), app.HealthPath, app.RestartPolicy, app.ActiveContainerID, app.Status, app.LastDeployID,
	)
	return err
}

func getDeployApp(name string) (*DeployApp, error) {
	var app DeployApp
	var envJSON, baJSON, volJSON string
	err := database.DB().QueryRow(`
		SELECT id, name, source_type, repo_url, branch, dockerfile_path, build_context, image_tag, host_port, internal_port, tunnel_domain, env_json, build_args_json, COALESCE(volumes_json, '[]'), health_path, restart_policy, active_container_id, status, last_deploy_id, created_at, updated_at
		FROM deploy_apps WHERE name = ?`, name).Scan(
		&app.ID, &app.Name, &app.SourceType, &app.RepoURL, &app.Branch, &app.DockerfilePath, &app.BuildContext,
		&app.ImageTag, &app.HostPort, &app.InternalPort, &app.TunnelDomain, &envJSON, &baJSON, &volJSON,
		&app.HealthPath, &app.RestartPolicy, &app.ActiveContainerID, &app.Status, &app.LastDeployID,
		&app.CreatedAt, &app.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(envJSON), &app.EnvVars)
	_ = json.Unmarshal([]byte(baJSON), &app.BuildArgs)
	_ = json.Unmarshal([]byte(volJSON), &app.Volumes)
	if app.EnvVars == nil {
		app.EnvVars = []docker.EnvVar{}
	}
	if app.BuildArgs == nil {
		app.BuildArgs = []docker.EnvVar{}
	}
	if app.Volumes == nil {
		app.Volumes = []docker.VolumeMount{}
	}
	return &app, nil
}

// ParseEnv parses pasted or uploaded .env content and returns structured vars + warnings.
func (h *DockerHandler) ParseEnv(c *gin.Context) {
	var req struct {
		Raw string `json:"raw"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		httputil.Error(c, http.StatusBadRequest, "Invalid request body")
		return
	}
	vars, warnings := docker.ParseEnvFile(req.Raw)
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"vars":     vars,
			"warnings": warnings,
			"count":    len(vars),
		},
	})
}

// ListApps returns all managed PaaS apps merged with live Docker container state.
func (h *DockerHandler) ListApps(c *gin.Context) {
	rows, err := database.DB().Query(`
		SELECT id, name, source_type, repo_url, branch, dockerfile_path, build_context, image_tag, host_port, internal_port, tunnel_domain, env_json, build_args_json, COALESCE(volumes_json, '[]'), health_path, restart_policy, active_container_id, status, last_deploy_id, created_at, updated_at
		FROM deploy_apps ORDER BY updated_at DESC`)
	if err != nil {
		httputil.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()

	apps := []DeployApp{}
	for rows.Next() {
		var app DeployApp
		var envJSON, baJSON, volJSON string
		if err := rows.Scan(
			&app.ID, &app.Name, &app.SourceType, &app.RepoURL, &app.Branch, &app.DockerfilePath, &app.BuildContext,
			&app.ImageTag, &app.HostPort, &app.InternalPort, &app.TunnelDomain, &envJSON, &baJSON, &volJSON,
			&app.HealthPath, &app.RestartPolicy, &app.ActiveContainerID, &app.Status, &app.LastDeployID,
			&app.CreatedAt, &app.UpdatedAt,
		); err != nil {
			continue
		}
		_ = json.Unmarshal([]byte(envJSON), &app.EnvVars)
		_ = json.Unmarshal([]byte(baJSON), &app.BuildArgs)
		_ = json.Unmarshal([]byte(volJSON), &app.Volumes)
		if app.Volumes == nil {
			app.Volumes = []docker.VolumeMount{}
		}
		apps = append(apps, app)
	}

	// Merge live state from Docker & in-memory active deploys
	activeDeploysMu.Lock()
	for i := range apps {
		if _, busy := activeAppDeploys[apps[i].Name]; busy {
			apps[i].Status = "deploying"
		}
	}
	activeDeploysMu.Unlock()
	if off, _ := h.dockerUnavailableReason(); !off {
		if cts, err := h.client.ListContainers(true); err == nil {
			stateByName := map[string]string{}
			idByName := map[string]string{}
			for _, ct := range cts {
				stateByName[ct.Name] = ct.State
				idByName[ct.Name] = ct.ID
			}
			for i := range apps {
				if st, ok := stateByName[apps[i].Name]; ok {
					apps[i].LiveState = st
					apps[i].ActiveContainerID = idByName[apps[i].Name]
				}
			}
		}
	}

	c.JSON(http.StatusOK, gin.H{"success": true, "data": apps})
}

// GetApp returns a managed app config, live state, and persistent deployment history.
func (h *DockerHandler) GetApp(c *gin.Context) {
	name := c.Param("name")
	app, err := getDeployApp(name)
	if err != nil {
		if err == sql.ErrNoRows {
			// Fall back to unmanaged running container so /docker/apps/<name> still works for any container!
			if off, _ := h.dockerUnavailableReason(); !off {
				if cts, lerr := h.client.ListContainers(true); lerr == nil {
					for _, ct := range cts {
						if ct.Name == name || ct.ID == name {
							hp, ip := 0, 0
							for _, p := range ct.Ports {
								if p.PublicPort > 0 {
									hp, ip = p.PublicPort, p.PrivatePort
									break
								}
							}
							var dom string
							_ = database.DB().QueryRow("SELECT domain FROM docker_apps WHERE container_id = ? OR name = ?", ct.ID, ct.Name).Scan(&dom)
							synth := &DeployApp{
								Name: ct.Name, SourceType: "image", ImageTag: ct.Image,
								HostPort: hp, InternalPort: ip, TunnelDomain: dom,
								ActiveContainerID: ct.ID, Status: ct.State, LiveState: ct.State,
								EnvVars: []docker.EnvVar{}, BuildArgs: []docker.EnvVar{},
								HealthPath: "/", RestartPolicy: "unless-stopped",
							}
							c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{"app": synth, "history": []map[string]any{}, "managed": false}})
							return
						}
					}
				}
			}
			httputil.Error(c, http.StatusNotFound, "App not found")
			return
		}
		httputil.Error(c, http.StatusInternalServerError, err.Error())
		return
	}

	if off, _ := h.dockerUnavailableReason(); !off {
		if cts, lerr := h.client.ListContainers(true); lerr == nil {
			for _, ct := range cts {
				if ct.Name == app.Name {
					app.LiveState = ct.State
					app.ActiveContainerID = ct.ID
					break
				}
			}
		}
	}

	history := listDeployHistoryForApp(app.Name, 25)
	// Merge live in-memory snapshot so page refreshes show instant logs & clock with zero flush lag.
	deploysMu.RLock()
	for i := range history {
		idStr, _ := history[i]["id"].(string)
		if liveS, ok := deploys[idStr]; ok {
			snap := snapshotFromStatus(liveS)
			history[i]["status"] = snap.Status
			history[i]["step"] = snap.Step
			history[i]["steps"] = snap.Steps
			history[i]["log"] = snap.Log
			history[i]["error"] = snap.Error
			history[i]["container_id"] = snap.ContainerID
			history[i]["tunnel_status"] = snap.TunnelStatus
			history[i]["elapsed_sec"] = snap.ElapsedSec
			history[i]["server_now"] = snap.ServerNow
			history[i]["complete"] = snap.Complete
			if !snap.Complete {
				app.Status = "deploying"
			}
		}
	}
	deploysMu.RUnlock()

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"app":     app,
			"history": history,
			"managed": true,
		},
	})
}

// UpdateApp updates an app's settings, env vars, or build args without forcing rebuild immediately.
func (h *DockerHandler) UpdateApp(c *gin.Context) {
	name := c.Param("name")
	app, err := getDeployApp(name)
	if err != nil {
		httputil.Error(c, http.StatusNotFound, "Managed app not found")
		return
	}
	var req struct {
		RepoURL        *string              `json:"repo_url"`
		Branch         *string              `json:"branch"`
		DockerfilePath *string              `json:"dockerfile_path"`
		BuildContext   *string              `json:"build_context"`
		ImageTag       *string              `json:"image_tag"`
		HostPort       *int                 `json:"host_port"`
		InternalPort   *int                 `json:"internal_port"`
		TunnelDomain   *string              `json:"tunnel_domain"`
		HealthPath     *string              `json:"health_path"`
		RestartPolicy  *string              `json:"restart_policy"`
		EnvVars        []docker.EnvVar      `json:"env_vars"`
		BuildArgs      []docker.EnvVar      `json:"build_args"`
		Volumes        []docker.VolumeMount `json:"volumes"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		httputil.Error(c, http.StatusBadRequest, "Invalid request body")
		return
	}
	if req.RepoURL != nil {
		u := strings.TrimSpace(*req.RepoURL)
		if u != "" {
			if err := validate.RepoURL(u); err != nil {
				httputil.Error(c, http.StatusBadRequest, err.Error())
				return
			}
		}
		app.RepoURL = u
	}
	if req.Branch != nil {
		app.Branch = strings.TrimSpace(*req.Branch)
	}
	if req.DockerfilePath != nil {
		df := strings.TrimSpace(*req.DockerfilePath)
		if err := validateRelPath("dockerfile_path", df); err != nil {
			httputil.Error(c, http.StatusBadRequest, err.Error())
			return
		}
		app.DockerfilePath = df
	}
	if req.BuildContext != nil {
		bc := strings.TrimSpace(*req.BuildContext)
		if err := validateRelPath("build_context", bc); err != nil {
			httputil.Error(c, http.StatusBadRequest, err.Error())
			return
		}
		app.BuildContext = bc
	}
	if req.ImageTag != nil {
		img := strings.TrimSpace(*req.ImageTag)
		if img != "" {
			if err := docker.ValidateImageRef(img); err != nil {
				httputil.Error(c, http.StatusBadRequest, err.Error())
				return
			}
		}
		app.ImageTag = img
	}
	oldPort := app.HostPort
	if req.HostPort != nil && *req.HostPort > 0 && *req.HostPort != app.HostPort {
		if err := validate.PortNumber(*req.HostPort); err != nil {
			httputil.Error(c, http.StatusBadRequest, err.Error())
			return
		}
		if err := portmanager.Get().CheckHostPortConflict(*req.HostPort, app.Name, true); err != nil {
			httputil.Error(c, http.StatusBadRequest, err.Error())
			return
		}
		if h.isUsingLocalVM() {
			if err := docker.ValidateHostPort(*req.HostPort); err != nil {
				httputil.Error(c, http.StatusBadRequest, err.Error())
				return
			}
		}
		app.HostPort = *req.HostPort
	}
	if req.InternalPort != nil && *req.InternalPort > 0 {
		if err := validate.PortNumber(*req.InternalPort); err != nil {
			httputil.Error(c, http.StatusBadRequest, err.Error())
			return
		}
		app.InternalPort = *req.InternalPort
	}
	if req.TunnelDomain != nil {
		dom := strings.TrimSpace(*req.TunnelDomain)
		if dom != "" {
			fqdn, derr := EnforceDomainAvailability(nil, dom, app.TunnelDomain, false)
			if derr != nil {
				var dce *DomainCheckError
				if errors.As(derr, &dce) {
					c.JSON(dce.StatusCode, gin.H{"success": false, "error": dce.Error(), "check": dce.Result})
					return
				}
				httputil.Error(c, http.StatusBadRequest, "Invalid domain: "+derr.Error())
				return
			}
			dom = fqdn
		}
		app.TunnelDomain = dom
	}
	if req.HealthPath != nil {
		hp := strings.TrimSpace(*req.HealthPath)
		if hp == "" {
			hp = "/"
		}
		if !strings.HasPrefix(hp, "/") {
			hp = "/" + hp
		}
		app.HealthPath = hp
	}
	if req.RestartPolicy != nil {
		rp := strings.TrimSpace(*req.RestartPolicy)
		if err := docker.ValidateRestartPolicy(rp); err != nil {
			httputil.Error(c, http.StatusBadRequest, err.Error())
			return
		}
		app.RestartPolicy = rp
	}
	if req.EnvVars != nil {
		app.EnvVars = req.EnvVars
	}
	if req.BuildArgs != nil {
		app.BuildArgs = req.BuildArgs
	}
	if req.Volumes != nil {
		if err := docker.ValidateVolumeMounts(req.Volumes); err != nil {
			httputil.Error(c, http.StatusBadRequest, err.Error())
			return
		}
		app.Volumes = req.Volumes
	}
	if err := upsertDeployApp(app); err != nil {
		httputil.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	if oldPort != app.HostPort {
		if oldPort > 0 && !portmanager.IsReservedPort(oldPort) {
			_ = portmanager.Get().Release(oldPort)
		}
		if app.HostPort > 0 {
			_ = portmanager.Get().ReserveSpecific(app.HostPort, "docker", 0)
		}
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "App settings saved", "data": app})
}

// RedeployApp triggers a safe swap redeploy of a managed app (keeps old container live during build!).
func (h *DockerHandler) RedeployApp(c *gin.Context) {
	if off, reason := h.dockerUnavailableReason(); off {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "error": reason})
		return
	}
	name := c.Param("name")
	app, err := getDeployApp(name)
	if err != nil {
		httputil.Error(c, http.StatusNotFound, "Managed app not found")
		return
	}
	var req struct {
		Trigger    string `json:"trigger"`
		SkipBuild  bool   `json:"skip_build"`
		PullLatest bool   `json:"pull_latest"`
	}
	_ = c.ShouldBindJSON(&req)
	trigger := strings.TrimSpace(req.Trigger)
	if trigger == "" {
		trigger = "redeploy"
	}

	deployID, err := h.launchDeployJob(app, trigger, req.SkipBuild, req.PullLatest)
	if err != nil {
		httputil.Error(c, http.StatusConflict, err.Error())
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"deploy_id":     deployID,
			"name":          app.Name,
			"port":          app.HostPort,
			"internal_port": app.InternalPort,
		},
	})
}

// CancelDeploy cancels an active asynchronous deployment cleanly.
func (h *DockerHandler) CancelDeploy(c *gin.Context) {
	id := c.Param("id")
	activeDeploysMu.Lock()
	cancelFn, ok := activeDeployCancels[id]
	activeDeploysMu.Unlock()
	if !ok {
		httputil.Error(c, http.StatusNotFound, "Active deployment not found or already finished")
		return
	}
	cancelFn()
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "Cancellation requested"})
}

// DeleteApp tears down container, port forward, Cloudflare tunnel rule, cloned repo files, and SQLite rows.
// Persistent host volume directories are preserved unless ?purge_data=true is supplied.
func (h *DockerHandler) DeleteApp(c *gin.Context) {
	name := c.Param("name")
	purgeData := c.Query("purge_data") == "true"
	app, _ := getDeployApp(name)
	var domain string
	var cid string
	var port int
	if app != nil {
		domain, cid, port = app.TunnelDomain, app.ActiveContainerID, app.HostPort
	}
	if domain == "" {
		_ = database.DB().QueryRow("SELECT domain FROM docker_apps WHERE name = ?", name).Scan(&domain)
	}
	if domain != "" && h.tunnelMgr != nil {
		if err := h.tunnelMgr.RemoveIngressRule(domain); err != nil {
			log.Printf("[docker] RemoveIngressRule warning for %s: %v", domain, err)
		}
	}
	if off, _ := h.dockerUnavailableReason(); !off {
		target := cid
		if target == "" {
			target = name
		}
		_ = h.client.RemoveContainer(target, true)
		_ = h.client.RemoveContainer(name, true)
		if h.isUsingLocalVM() && port > 0 {
			_ = docker.GetVMManager().RemoveHostFwd(port)
		}
	}
	if port > 0 && !portmanager.IsReservedPort(port) {
		_ = portmanager.Get().Release(port)
	}
	_, _ = database.DB().Exec("DELETE FROM docker_apps WHERE name = ?", name)
	_, _ = database.DB().Exec("DELETE FROM deploy_apps WHERE name = ?", name)
	_, _ = database.DB().Exec("DELETE FROM deploy_history WHERE app_name = ?", name)
	// Preserve persistent bind-mount data for image apps (e.g. NPM /data & /letsencrypt) unless purge_data=true.
	if purgeData || (app != nil && app.SourceType == "git" && len(app.Volumes) == 0) {
		_ = os.RemoveAll(filepath.Join(config.Get().AppsDir, name))
	}

	c.JSON(http.StatusOK, gin.H{"success": true, "message": "App deleted: " + name})
}

func (h *DockerHandler) launchDeployJob(app *DeployApp, trigger string, skipBuild, pullLatest bool) (string, error) {
	activeDeploysMu.Lock()
	if existingID, busy := activeAppDeploys[app.Name]; busy {
		activeDeploysMu.Unlock()
		return "", fmt.Errorf("a deployment is already running for %q (%s)", app.Name, existingID)
	}

	deployID := fmt.Sprintf("deploy-%s-%d", app.Name, time.Now().Unix())
	ctx, cancel := context.WithCancel(context.Background())
	activeAppDeploys[app.Name] = deployID
	activeDeployCancels[deployID] = cancel
	activeDeploysMu.Unlock()

	tunnelStep := "skipped"
	if app.TunnelDomain != "" {
		tunnelStep = "pending"
	}
	cloneStep := "pending"
	buildStep := "pending"
	if app.SourceType == "image" {
		cloneStep = "skipped"
		if pullLatest {
			buildStep = "pending"
		} else {
			buildStep = "skipped"
		}
	} else if skipBuild {
		cloneStep = "skipped"
		buildStep = "skipped"
	}
	ref := app.Branch
	if app.SourceType == "image" {
		ref = app.ImageTag
	}

	status := &DeployStatus{
		ID:           deployID,
		Name:         app.Name,
		RepoURL:      app.RepoURL,
		Branch:       app.Branch,
		Status:       "cloning",
		Step:         "Preparing deployment...",
		Steps:        map[string]string{"clone": cloneStep, "build": buildStep, "start": "pending", "health": "pending", "tunnel": tunnelStep},
		Port:         app.HostPort,
		InternalPort: app.InternalPort,
		TunnelDomain: app.TunnelDomain,
		StartedAt:    time.Now().Unix(),
	}
	setDeployStatus(deployID, status)

	appCopy := *app
	appCopy.LastDeployID = deployID
	appCopy.Status = "deploying"
	_ = upsertDeployApp(&appCopy)
	saveDeployHistory(status, appCopy.Name, trigger, ref, appCopy.ImageTag)

	go h.runPaaSDeploy(ctx, deployID, &appCopy, trigger, ref, skipBuild, pullLatest)
	return deployID, nil
}

func checkDeployDiskSpace(onLine func(string)) error {
	checked := map[string]bool{}
	paths := []string{config.Get().AppsDir, "/var/lib/docker", "/var/lib/containerd-fuse-overlayfs"}
	for _, p := range paths {
		if p == "" || checked[p] {
			continue
		}
		if _, err := os.Stat(p); err != nil {
			continue
		}
		checked[p] = true
		total, _, free, err := getDiskUsage(p)
		if err != nil || total == 0 {
			continue
		}
		if free < minDeployFreeBytes {
			return fmt.Errorf("insufficient disk space on %s: %.0f MiB free (need at least %d MiB). Clean unused images/logs in Storage/Cleanup first",
				p, float64(free)/(1024*1024), minDeployFreeBytes>>20)
		}
		if onLine != nil {
			onLine(fmt.Sprintf("→ Disk check %s: %.1f GiB free", p, float64(free)/(1024*1024*1024)))
		}
	}
	return nil
}

func (h *DockerHandler) pruneOldAppTags(appName, keepTag string, onLine func(string)) {
	prefix := "tp-" + appName + ":"
	imgs, err := h.client.ListImages()
	if err != nil {
		return
	}
	type taggedImg struct {
		tag     string
		created int64
	}
	var matches []taggedImg
	for _, img := range imgs {
		for _, t := range img.Tags {
			if strings.HasPrefix(t, prefix) && t != keepTag {
				matches = append(matches, taggedImg{tag: t, created: img.Created})
			}
		}
	}
	sort.Slice(matches, func(i, j int) bool { return matches[i].created > matches[j].created })
	// Keep keepTag + 1 most recent prior tag for fast rollback; remove older ones.
	for i := 1; i < len(matches); i++ {
		if err := h.client.RemoveImage(matches[i].tag); err == nil && onLine != nil {
			onLine("→ Pruned old image tag: " + matches[i].tag)
		}
	}
}

func waitHTTPHealthcheckWithState(ctx context.Context, client *docker.Client, containerID string, port int, healthPath string, timeout time.Duration, onLine func(string)) (healthy bool, crashed bool, exitCode int, crashLogs string) {
	if port <= 0 {
		return true, false, 0, ""
	}
	if healthPath == "" {
		healthPath = "/"
	}
	if !strings.HasPrefix(healthPath, "/") {
		healthPath = "/" + healthPath
	}
	url := fmt.Sprintf("http://127.0.0.1:%d%s", port, healthPath)
	httpc := &http.Client{Timeout: 3 * time.Second}
	deadline := time.Now().Add(timeout)
	attempt := 0
	for time.Now().Before(deadline) {
		if ctx.Err() != nil {
			return false, false, 0, ""
		}
		attempt++
		// Verify container is still alive before / while probing HTTP.
		if client != nil && containerID != "" {
			if running, st, ec, _, ierr := client.InspectContainerState(containerID); ierr == nil && !running {
				logs, _ := client.GetContainerLogs(containerID, 40)
				if onLine != nil {
					onLine(fmt.Sprintf("✗ Container exited during startup (state=%s, exit=%d)", st, ec))
				}
				return false, true, ec, logs
			}
		}
		req, _ := http.NewRequestWithContext(ctx, "GET", url, nil)
		resp, err := httpc.Do(req)
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode >= 200 && resp.StatusCode < 400 {
				if onLine != nil {
					onLine(fmt.Sprintf("✓ Healthcheck passed: %s → HTTP %d (attempt %d)", healthPath, resp.StatusCode, attempt))
				}
				return true, false, 0, ""
			}
			// App is listening and returned 404/401/403 (e.g. API server with no root route)
			if resp.StatusCode == 401 || resp.StatusCode == 403 || resp.StatusCode == 404 {
				if onLine != nil {
					onLine(fmt.Sprintf("✓ App listening on port %d (%s → HTTP %d)", port, healthPath, resp.StatusCode))
				}
				return true, false, 0, ""
			}
		}
		select {
		case <-ctx.Done():
			return false, false, 0, ""
		case <-time.After(2 * time.Second):
		}
	}
	// Final liveness check at timeout boundary.
	if client != nil && containerID != "" {
		if running, st, ec, _, ierr := client.InspectContainerState(containerID); ierr == nil && !running {
			logs, _ := client.GetContainerLogs(containerID, 40)
			if onLine != nil {
				onLine(fmt.Sprintf("✗ Container exited before becoming healthy (state=%s, exit=%d)", st, ec))
			}
			return false, true, ec, logs
		}
	}
	if onLine != nil {
		onLine(fmt.Sprintf("⚠ Healthcheck timed out after %s on %s (container still running)", timeout, url))
	}
	return false, false, 0, ""
}

func (h *DockerHandler) isTargetARM64() bool {
	if h.isUsingLocalVM() || runtime.GOARCH == "arm64" {
		return true
	}
	if arch, err := h.client.DaemonArch(); err == nil {
		low := strings.ToLower(arch)
		if strings.Contains(low, "arm64") || strings.Contains(low, "aarch64") {
			return true
		}
	}
	return false
}

func (h *DockerHandler) runPaaSDeploy(ctx context.Context, deployID string, app *DeployApp, trigger, ref string, skipBuild, pullLatest bool) {
	defer func() {
		activeDeploysMu.Lock()
		if activeAppDeploys[app.Name] == deployID {
			delete(activeAppDeploys, app.Name)
		}
		if cancelFn, ok := activeDeployCancels[deployID]; ok {
			cancelFn()
			delete(activeDeployCancels, deployID)
		}
		activeDeploysMu.Unlock()
	}()

	deploysMu.RLock()
	status := deploys[deployID]
	deploysMu.RUnlock()

	imageTag := app.ImageTag
	appendLog := func(msg string) {
		status.mu.Lock()
		status.Log += msg + "\n"
		if len(status.Log) > maxDeployLogBytes {
			status.Log = "...(older output truncated)...\n" + status.Log[len(status.Log)-maxDeployLogBytes:]
		}
		status.mu.Unlock()
	}
	// Periodically flush live logs to SQLite so browser refresh / server restart keeps recent build logs.
	stopFlush := make(chan struct{})
	defer close(stopFlush)
	go func() {
		tk := time.NewTicker(3 * time.Second)
		defer tk.Stop()
		for {
			select {
			case <-stopFlush:
				return
			case <-tk.C:
				saveDeployHistory(status, app.Name, trigger, ref, imageTag)
			}
		}
	}()

	updateStatus := func(s, step, key, val string) {
		status.mu.Lock()
		status.Status = s
		status.Step = step
		if key != "" {
			status.Steps[key] = val
		}
		status.mu.Unlock()
		saveDeployHistory(status, app.Name, trigger, ref, imageTag)
	}
	finishTerminal := func(termStatus, step, key string, err error) {
		status.mu.Lock()
		status.Status = termStatus
		status.Step = step
		if key != "" {
			status.Steps[key] = "failed"
		}
		if err != nil {
			status.Error = err.Error()
		}
		status.ElapsedSec = time.Now().Unix() - status.StartedAt
		status.Complete = true
		status.mu.Unlock()
		if err != nil {
			appendLog("✗ " + step + ": " + err.Error())
		} else {
			appendLog("✗ " + step)
		}
		saveDeployHistory(status, app.Name, trigger, ref, imageTag)
		app.Status = termStatus
		_ = upsertDeployApp(app)
	}
	fail := func(step, key string, err error) {
		if errors.Is(err, context.Canceled) || ctx.Err() != nil {
			finishTerminal("cancelled", "Cancelled by user", key, fmt.Errorf("deployment cancelled"))
			return
		}
		finishTerminal("failed", step, key, err)
	}

	// Pre-flight disk check before pulling/building.
	if err := checkDeployDiskSpace(appendLog); err != nil {
		fail("Insufficient disk space", "build", err)
		return
	}

	if app.SourceType == "git" && !skipBuild {
		// Step 1: Fetch repo
		updateStatus("cloning", "Fetching repository...", "clone", "active")
		appendLog(fmt.Sprintf("→ [%s] Fetching %s (branch: %s)", trigger, app.RepoURL, app.Branch))
		_, err := h.client.CloneRepoWithDockerfileStreamContext(ctx, app.RepoURL, app.Branch, app.Name, app.DockerfilePath, appendLog)
		if err != nil {
			fail("Fetch failed", "clone", err)
			return
		}
		updateStatus("cloning", "Repository ready", "clone", "done")
		appendLog("✓ Repository fetched & Dockerfile verified (" + app.DockerfilePath + ")")

		// Step 2: Build timestamped image tag while old container stays LIVE!
		imageTag = fmt.Sprintf("tp-%s:%d", app.Name, time.Now().Unix())
		updateStatus("building", "Building image "+imageTag+"...", "build", "active")
		appendLog("\n→ Building image: " + imageTag)
		if h.isUsingLocalVM() {
			appendLog("→ Building inside Alpine QEMU VM (TCG emulation — first builds may take 1–5 min).")
		}
		appDir := filepath.Join(config.Get().AppsDir, app.Name)
		buildArgs := docker.EnvVarsToMap(app.BuildArgs)
		if buildArgs == nil {
			buildArgs = map[string]string{}
		}
		if h.isTargetARM64() {
			if _, hasArch := buildArgs["TARGETARCH"]; !hasArch && dockerfileDeclaresBuildArg(appDir, app.BuildContext, app.DockerfilePath, "TARGETARCH") {
				buildArgs["TARGETARCH"] = "arm64"
				appendLog("→ Auto-set build arg TARGETARCH=arm64 (host/daemon is ARM64)")
			}
			if _, hasOS := buildArgs["TARGETOS"]; !hasOS && dockerfileDeclaresBuildArg(appDir, app.BuildContext, app.DockerfilePath, "TARGETOS") {
				buildArgs["TARGETOS"] = "linux"
				appendLog("→ Auto-set build arg TARGETOS=linux")
			}
		}
		lowRAM := docker.HostIsLowRAM()
		if lowRAM {
			appendLog("→ Low-RAM Build Mode active (host ≤ 2.5 GiB RAM — capping compiler memory & parallelism)")
		}
		opts := docker.BuildOptions{
			DockerfilePath: app.DockerfilePath,
			ContextSubdir:  app.BuildContext,
			BuildArgs:      buildArgs,
			LowRAM:         lowRAM,
		}
		buildOut, err := h.client.BuildImageWithOptionsStreamContext(ctx, appDir, imageTag, opts, appendLog)
		status.mu.Lock()
		status.BuildOutput = buildOut
		status.mu.Unlock()
		if err != nil {
			fail("Build failed (previous container kept running)", "build", err)
			return
		}
		app.ImageTag = imageTag
		updateStatus("building", "Image built", "build", "done")
		appendLog("✓ Built " + imageTag)
	} else if app.SourceType == "image" {
		if len(app.Volumes) == 0 {
			if preset := docker.DefaultVolumesForImage(config.Get().AppsDir, app.Name, imageTag); len(preset) > 0 {
				app.Volumes = preset
				appendLog(fmt.Sprintf("→ Auto-configured %d persistent volume(s) for %s", len(preset), imageTag))
			}
		}
		exists, _ := h.client.ImageExists(imageTag)
		if !exists || pullLatest {
			updateStatus("building", "Pulling image "+imageTag+"...", "build", "active")
			appendLog(fmt.Sprintf("→ [%s] Pulling image %s...", trigger, imageTag))
			if err := h.client.PullImageStream(ctx, imageTag, appendLog); err != nil {
				fail("Image pull failed", "build", err)
				return
			}
			updateStatus("building", "Image ready", "build", "done")
			appendLog("✓ Pulled " + imageTag)
		} else {
			appendLog(fmt.Sprintf("→ [%s] Using cached image %s", trigger, imageTag))
		}
	} else {
		appendLog(fmt.Sprintf("→ [%s] Using image %s", trigger, imageTag))
	}

	if ctx.Err() != nil {
		fail("Cancelled", "start", ctx.Err())
		return
	}

	// Prepare persistent host volume directories before stopping the old container.
	if err := docker.ValidateVolumeMounts(app.Volumes); err != nil {
		fail("Invalid volume configuration", "start", err)
		return
	}
	for _, vm := range app.Volumes {
		if err := os.MkdirAll(vm.HostPath, 0755); err != nil {
			fail("Failed to create volume directory "+vm.HostPath, "start", err)
			return
		}
	}

	// Step 3: Safe Swap — rename old container aside so rollback works if new container fails or crashes!
	updateStatus("starting", "Swapping container...", "start", "active")
	var oldBackupName string
	if cts, err := h.client.ListContainers(true); err == nil {
		for _, ct := range cts {
			if ct.Name == app.Name {
				oldBackupName = fmt.Sprintf("%s-prev-%d", app.Name, time.Now().Unix())
				appendLog(fmt.Sprintf("→ Stopping previous container %s (keeping rollback backup %s)...", ct.ID, oldBackupName))
				_ = h.client.StopContainer(ct.ID)
				if rErr := h.client.RenameContainer(ct.ID, oldBackupName); rErr != nil {
					appendLog("⚠ Rename backup failed (" + rErr.Error() + "), removing old container...")
					_ = h.client.RemoveContainer(ct.ID, true)
					oldBackupName = ""
				}
				break
			}
		}
	}

	rollback := func() {
		if oldBackupName != "" {
			appendLog("→ Rolling back to previous container " + oldBackupName + "...")
			if err := h.client.RenameContainer(oldBackupName, app.Name); err == nil {
				if serr := h.client.StartContainer(app.Name); serr != nil {
					appendLog("⚠ Rollback start error: " + serr.Error())
				} else {
					appendLog("✓ Previous container restored")
				}
			} else {
				appendLog("⚠ Rollback rename error: " + err.Error())
			}
		}
	}

	hostPortStr := fmt.Sprintf("%d", app.HostPort)
	internalPortStr := fmt.Sprintf("%d", app.InternalPort)
	createReq := docker.CreateContainerRequest{
		Name:          app.Name,
		Image:         imageTag,
		Ports:         map[string]string{internalPortStr + "/tcp": hostPortStr},
		Env:           docker.EnvVarsToDockerSlice(app.EnvVars),
		VolumeMounts:  app.Volumes,
		RestartPolicy: app.RestartPolicy,
	}

	appendLog(fmt.Sprintf("→ Starting %s (%d env vars, %d volumes, host:%d → container:%d)", app.Name, len(createReq.Env), len(app.Volumes), app.HostPort, app.InternalPort))
	containerID, err := h.client.CreateContainerContext(ctx, createReq)
	if err != nil {
		rollback()
		fail("Container start failed (rolled back if previous existed)", "start", err)
		return
	}
	status.mu.Lock()
	status.ContainerID = containerID
	status.mu.Unlock()
	app.ActiveContainerID = containerID
	updateStatus("starting", "Container running", "start", "done")
	appendLog("✓ Container started: " + containerID)

	// QMP hostfwd on Android QEMU VM
	if h.isUsingLocalVM() && app.HostPort > 0 {
		if err := docker.GetVMManager().AddHostFwd(app.HostPort, app.HostPort); err != nil {
			appendLog("⚠ Port forward warning: " + err.Error())
		} else {
			appendLog("✓ Localhost forwarded: 127.0.0.1:" + hostPortStr + " → VM:" + hostPortStr)
		}
	}

	// Step 4: HTTP Healthcheck probe + crash detection
	updateStatus("healthcheck", "Running healthcheck "+app.HealthPath+"...", "health", "active")
	healthy, crashed, exitCode, crashLogs := waitHTTPHealthcheckWithState(ctx, h.client, containerID, app.HostPort, app.HealthPath, 30*time.Second, appendLog)
	if ctx.Err() != nil {
		_ = h.client.RemoveContainer(containerID, true)
		rollback()
		fail("Cancelled during healthcheck", "health", ctx.Err())
		return
	}
	if crashed {
		if strings.TrimSpace(crashLogs) != "" {
			appendLog("--- Crashed container logs ---")
			appendLog(strings.TrimSpace(crashLogs))
			appendLog("------------------------------")
		}
		_ = h.client.RemoveContainer(containerID, true)
		app.ActiveContainerID = ""
		rollback()
		fail(fmt.Sprintf("Container crashed on startup (exit %d) — rolled back", exitCode), "health",
			fmt.Errorf("container exited unexpectedly with code %d", exitCode))
		return
	}
	finalStep := "Deployment complete!"
	if healthy {
		updateStatus("healthcheck", "App is healthy", "health", "done")
	} else {
		updateStatus("healthcheck", "Container running (healthcheck timeout)", "health", "warn")
		finalStep = "Container running (healthcheck timeout)"
	}

	// Clean up backup container & obsolete build tags only after new container is verified alive!
	if oldBackupName != "" {
		_ = h.client.RemoveContainer(oldBackupName, true)
		appendLog("✓ Removed previous container backup")
	}
	if app.SourceType == "git" {
		h.pruneOldAppTags(app.Name, imageTag, appendLog)
	}

	// Step 5: Auto-tunnel
	if app.TunnelDomain != "" && h.tunnelMgr != nil {
		updateStatus("tunneling", "Configuring tunnel for "+app.TunnelDomain+"...", "tunnel", "active")
		appendLog("\n→ Setting up Cloudflare tunnel: https://" + app.TunnelDomain + " → localhost:" + hostPortStr)
		_ = upsertDockerAppRow(containerID, app.Name, app.TunnelDomain, app.HostPort, app.InternalPort, imageTag, "running", app.Volumes)
		if err := h.tunnelMgr.AddIngressRule(app.TunnelDomain, app.HostPort, "docker", 0); err != nil {
			status.mu.Lock()
			status.TunnelStatus = "Tunnel failed: " + err.Error()
			status.Steps["tunnel"] = "warn"
			status.mu.Unlock()
			finalStep = "Container running (tunnel warning)"
			appendLog("⚠ Tunnel setup failed: " + err.Error())
		} else {
			status.mu.Lock()
			status.TunnelStatus = "Live at https://" + app.TunnelDomain
			status.Steps["tunnel"] = "done"
			status.mu.Unlock()
			if healthy {
				finalStep = "Live at https://" + app.TunnelDomain
			} else {
				finalStep = "Running (healthcheck timeout) at https://" + app.TunnelDomain
			}
			appendLog("✓ Tunnel active: https://" + app.TunnelDomain)
		}
	}

	app.Status = "running"
	_ = upsertDeployApp(app)

	status.mu.Lock()
	status.Status = "done"
	status.Step = finalStep
	status.ElapsedSec = time.Now().Unix() - status.StartedAt
	status.Complete = true
	status.mu.Unlock()
	appendLog("\n✓ " + finalStep)
	saveDeployHistory(status, app.Name, trigger, ref, imageTag)
}

func dockerfileDeclaresBuildArg(appDir, ctxSubdir, dfRel, argName string) bool {
	if strings.TrimSpace(dfRel) == "" {
		dfRel = "Dockerfile"
	}
	candidates := []string{
		filepath.Join(appDir, filepath.FromSlash(dfRel)),
	}
	if sub := strings.TrimSpace(ctxSubdir); sub != "" && sub != "." {
		candidates = append(candidates, filepath.Join(appDir, filepath.FromSlash(sub), filepath.FromSlash(dfRel)))
	}
	for _, p := range candidates {
		if b, err := os.ReadFile(p); err == nil {
			for _, ln := range strings.Split(string(b), "\n") {
				t := strings.TrimSpace(ln)
				if strings.HasPrefix(strings.ToUpper(t), "ARG ") && strings.Contains(t, argName) {
					return true
				}
			}
			return false
		}
	}
	return false
}
