package handlers

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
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

// DeployApp represents a persistent PaaS service definition stored in SQLite (Heroku/Koyeb style).
type DeployApp struct {
	ID                int             `json:"id"`
	Name              string          `json:"name"`
	SourceType        string          `json:"source_type"` // "git" | "image"
	RepoURL           string          `json:"repo_url"`
	Branch            string          `json:"branch"`
	DockerfilePath    string          `json:"dockerfile_path"`
	BuildContext      string          `json:"build_context"`
	ImageTag          string          `json:"image_tag"`
	HostPort          int             `json:"host_port"`
	InternalPort      int             `json:"internal_port"`
	TunnelDomain      string          `json:"tunnel_domain"`
	EnvVars           []docker.EnvVar `json:"env_vars"`
	BuildArgs         []docker.EnvVar `json:"build_args"`
	HealthPath        string          `json:"health_path"`
	RestartPolicy     string          `json:"restart_policy"`
	ActiveContainerID string          `json:"active_container_id"`
	Status            string          `json:"status"`
	LiveState         string          `json:"live_state,omitempty"`
	LastDeployID      string          `json:"last_deploy_id"`
	CreatedAt         string          `json:"created_at"`
	UpdatedAt         string          `json:"updated_at"`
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
		(name, source_type, repo_url, branch, dockerfile_path, build_context, image_tag, host_port, internal_port, tunnel_domain, env_json, build_args_json, health_path, restart_policy, active_container_id, status, last_deploy_id, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, CURRENT_TIMESTAMP)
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
			health_path=excluded.health_path,
			restart_policy=excluded.restart_policy,
			active_container_id=excluded.active_container_id,
			status=excluded.status,
			last_deploy_id=excluded.last_deploy_id,
			updated_at=CURRENT_TIMESTAMP`,
		app.Name, app.SourceType, app.RepoURL, app.Branch, app.DockerfilePath, app.BuildContext,
		app.ImageTag, app.HostPort, app.InternalPort, app.TunnelDomain, string(envBytes), string(baBytes),
		app.HealthPath, app.RestartPolicy, app.ActiveContainerID, app.Status, app.LastDeployID,
	)
	return err
}

func getDeployApp(name string) (*DeployApp, error) {
	var app DeployApp
	var envJSON, baJSON string
	err := database.DB().QueryRow(`
		SELECT id, name, source_type, repo_url, branch, dockerfile_path, build_context, image_tag, host_port, internal_port, tunnel_domain, env_json, build_args_json, health_path, restart_policy, active_container_id, status, last_deploy_id, created_at, updated_at
		FROM deploy_apps WHERE name = ?`, name).Scan(
		&app.ID, &app.Name, &app.SourceType, &app.RepoURL, &app.Branch, &app.DockerfilePath, &app.BuildContext,
		&app.ImageTag, &app.HostPort, &app.InternalPort, &app.TunnelDomain, &envJSON, &baJSON,
		&app.HealthPath, &app.RestartPolicy, &app.ActiveContainerID, &app.Status, &app.LastDeployID,
		&app.CreatedAt, &app.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(envJSON), &app.EnvVars)
	_ = json.Unmarshal([]byte(baJSON), &app.BuildArgs)
	if app.EnvVars == nil {
		app.EnvVars = []docker.EnvVar{}
	}
	if app.BuildArgs == nil {
		app.BuildArgs = []docker.EnvVar{}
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
		SELECT id, name, source_type, repo_url, branch, dockerfile_path, build_context, image_tag, host_port, internal_port, tunnel_domain, env_json, build_args_json, health_path, restart_policy, active_container_id, status, last_deploy_id, created_at, updated_at
		FROM deploy_apps ORDER BY updated_at DESC`)
	if err != nil {
		httputil.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()

	apps := []DeployApp{}
	for rows.Next() {
		var app DeployApp
		var envJSON, baJSON string
		if err := rows.Scan(
			&app.ID, &app.Name, &app.SourceType, &app.RepoURL, &app.Branch, &app.DockerfilePath, &app.BuildContext,
			&app.ImageTag, &app.HostPort, &app.InternalPort, &app.TunnelDomain, &envJSON, &baJSON,
			&app.HealthPath, &app.RestartPolicy, &app.ActiveContainerID, &app.Status, &app.LastDeployID,
			&app.CreatedAt, &app.UpdatedAt,
		); err != nil {
			continue
		}
		_ = json.Unmarshal([]byte(envJSON), &app.EnvVars)
		_ = json.Unmarshal([]byte(baJSON), &app.BuildArgs)
		apps = append(apps, app)
	}

	// Merge live state from Docker when reachable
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

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"app":     app,
			"history": listDeployHistoryForApp(app.Name, 25),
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
		RepoURL        *string         `json:"repo_url"`
		Branch         *string         `json:"branch"`
		DockerfilePath *string         `json:"dockerfile_path"`
		BuildContext   *string         `json:"build_context"`
		ImageTag       *string         `json:"image_tag"`
		HostPort       *int            `json:"host_port"`
		InternalPort   *int            `json:"internal_port"`
		TunnelDomain   *string         `json:"tunnel_domain"`
		HealthPath     *string         `json:"health_path"`
		RestartPolicy  *string         `json:"restart_policy"`
		EnvVars        []docker.EnvVar `json:"env_vars"`
		BuildArgs      []docker.EnvVar `json:"build_args"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		httputil.Error(c, http.StatusBadRequest, "Invalid request body")
		return
	}
	if req.RepoURL != nil {
		app.RepoURL = strings.TrimSpace(*req.RepoURL)
	}
	if req.Branch != nil {
		app.Branch = strings.TrimSpace(*req.Branch)
	}
	if req.DockerfilePath != nil {
		app.DockerfilePath = strings.TrimSpace(*req.DockerfilePath)
	}
	if req.BuildContext != nil {
		app.BuildContext = strings.TrimSpace(*req.BuildContext)
	}
	if req.ImageTag != nil {
		app.ImageTag = strings.TrimSpace(*req.ImageTag)
	}
	if req.HostPort != nil && *req.HostPort > 0 {
		if err := validate.PortNumber(*req.HostPort); err != nil {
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
		app.RestartPolicy = *req.RestartPolicy
	}
	if req.EnvVars != nil {
		app.EnvVars = req.EnvVars
	}
	if req.BuildArgs != nil {
		app.BuildArgs = req.BuildArgs
	}
	if err := upsertDeployApp(app); err != nil {
		httputil.Error(c, http.StatusInternalServerError, err.Error())
		return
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
		Trigger string `json:"trigger"`
		SkipBuild bool `json:"skip_build"`
	}
	_ = c.ShouldBindJSON(&req)
	trigger := strings.TrimSpace(req.Trigger)
	if trigger == "" {
		trigger = "redeploy"
	}

	deployID := h.launchDeployJob(app, trigger, req.SkipBuild)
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

// DeleteApp tears down container, port forward, Cloudflare tunnel rule, cloned repo files, and SQLite rows.
func (h *DockerHandler) DeleteApp(c *gin.Context) {
	name := c.Param("name")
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
	if port > 0 {
		_ = portmanager.Get().Release(port)
	}
	_, _ = database.DB().Exec("DELETE FROM docker_apps WHERE name = ?", name)
	_, _ = database.DB().Exec("DELETE FROM deploy_apps WHERE name = ?", name)
	_, _ = database.DB().Exec("DELETE FROM deploy_history WHERE app_name = ?", name)
	_ = os.RemoveAll(filepath.Join(config.Get().AppsDir, name))

	c.JSON(http.StatusOK, gin.H{"success": true, "message": "App deleted: " + name})
}

func (h *DockerHandler) launchDeployJob(app *DeployApp, trigger string, skipBuild bool) string {
	deployID := fmt.Sprintf("deploy-%s-%d", app.Name, time.Now().Unix())
	tunnelStep := "skipped"
	if app.TunnelDomain != "" {
		tunnelStep = "pending"
	}
	cloneStep := "pending"
	buildStep := "pending"
	if app.SourceType == "image" || skipBuild {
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

	app.LastDeployID = deployID
	app.Status = "deploying"
	_ = upsertDeployApp(app)
	saveDeployHistory(status, app.Name, trigger, ref, app.ImageTag)

	go h.runPaaSDeploy(deployID, app, trigger, ref, skipBuild)
	return deployID
}

func waitHTTPHealthcheck(port int, healthPath string, timeout time.Duration, onLine func(string)) bool {
	if port <= 0 {
		return true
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
		attempt++
		resp, err := httpc.Get(url)
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode >= 200 && resp.StatusCode < 400 {
				if onLine != nil {
					onLine(fmt.Sprintf("✓ Healthcheck passed: %s → HTTP %d (attempt %d)", healthPath, resp.StatusCode, attempt))
				}
				return true
			}
			// App is listening and returned 404/401/403 (e.g. API server with no root route)
			if resp.StatusCode == 401 || resp.StatusCode == 403 || resp.StatusCode == 404 {
				if onLine != nil {
					onLine(fmt.Sprintf("✓ App listening on port %d (%s → HTTP %d)", port, healthPath, resp.StatusCode))
				}
				return true
			}
		}
		time.Sleep(2 * time.Second)
	}
	if onLine != nil {
		onLine(fmt.Sprintf("⚠ Healthcheck timed out after %s on %s (container may still be initializing)", timeout, url))
	}
	return false
}

func (h *DockerHandler) runPaaSDeploy(deployID string, app *DeployApp, trigger, ref string, skipBuild bool) {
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
	fail := func(step, key string, err error) {
		status.mu.Lock()
		status.Status = "failed"
		status.Step = step
		status.Steps[key] = "failed"
		status.Error = err.Error()
		status.ElapsedSec = time.Now().Unix() - status.StartedAt
		status.Complete = true
		status.mu.Unlock()
		appendLog("✗ " + step + ": " + err.Error())
		saveDeployHistory(status, app.Name, trigger, ref, imageTag)
		app.Status = "failed"
		_ = upsertDeployApp(app)
	}

	if app.SourceType == "git" && !skipBuild {
		// Step 1: Fetch repo
		updateStatus("cloning", "Fetching repository...", "clone", "active")
		appendLog(fmt.Sprintf("→ [%s] Fetching %s (branch: %s)", trigger, app.RepoURL, app.Branch))
		_, err := h.client.CloneRepoWithDockerfileStream(app.RepoURL, app.Branch, app.Name, app.DockerfilePath, appendLog)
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
		if h.isUsingLocalVM() {
			if _, hasArch := buildArgs["TARGETARCH"]; !hasArch && dockerfileDeclaresTargetArch(appDir, app.BuildContext, app.DockerfilePath) {
				buildArgs["TARGETARCH"] = "arm64"
				appendLog("→ Auto-set build arg TARGETARCH=arm64 (Dockerfile declares TARGETARCH and VM is ARM64)")
			}
		}
		opts := docker.BuildOptions{
			DockerfilePath: app.DockerfilePath,
			ContextSubdir:  app.BuildContext,
			BuildArgs:      buildArgs,
		}
		buildOut, err := h.client.BuildImageWithOptionsStream(appDir, imageTag, opts, appendLog)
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
	} else {
		appendLog(fmt.Sprintf("→ [%s] Using image %s", trigger, imageTag))
	}

	// Step 3: Safe Swap — rename old container aside so rollback works if new container fails!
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

	hostPortStr := fmt.Sprintf("%d", app.HostPort)
	internalPortStr := fmt.Sprintf("%d", app.InternalPort)
	createReq := docker.CreateContainerRequest{
		Name:          app.Name,
		Image:         imageTag,
		Ports:         map[string]string{internalPortStr + "/tcp": hostPortStr},
		Env:           docker.EnvVarsToDockerSlice(app.EnvVars),
		RestartPolicy: app.RestartPolicy,
	}

	appendLog(fmt.Sprintf("→ Starting %s (%d env vars, host:%d → container:%d)", app.Name, len(createReq.Env), app.HostPort, app.InternalPort))
	containerID, err := h.client.CreateContainer(createReq)
	if err != nil {
		if oldBackupName != "" {
			appendLog("→ Rolling back to previous container...")
			_ = h.client.RenameContainer(oldBackupName, app.Name)
			_ = h.client.StartContainer(app.Name)
		}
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

	// Step 4: HTTP Healthcheck probe
	updateStatus("healthcheck", "Running healthcheck "+app.HealthPath+"...", "health", "active")
	healthy := waitHTTPHealthcheck(app.HostPort, app.HealthPath, 30*time.Second, appendLog)
	if healthy {
		updateStatus("healthcheck", "App is healthy", "health", "done")
	} else {
		updateStatus("healthcheck", "Healthcheck warning", "health", "warn")
	}

	// Clean up backup container once new container is up
	if oldBackupName != "" {
		_ = h.client.RemoveContainer(oldBackupName, true)
		appendLog("✓ Removed previous container backup")
	}

	// Step 5: Auto-tunnel
	finalStep := "Deployment complete!"
	if app.TunnelDomain != "" && h.tunnelMgr != nil {
		updateStatus("tunneling", "Configuring tunnel for "+app.TunnelDomain+"...", "tunnel", "active")
		appendLog("\n→ Setting up Cloudflare tunnel: https://" + app.TunnelDomain + " → localhost:" + hostPortStr)
		_, _ = database.DB().Exec(
			"INSERT OR REPLACE INTO docker_apps (container_id, name, domain, mapped_port, image, status) VALUES (?, ?, ?, ?, ?, 'running')",
			containerID, app.Name, app.TunnelDomain, app.HostPort, imageTag,
		)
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
			finalStep = "Live at https://" + app.TunnelDomain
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

func dockerfileDeclaresTargetArch(appDir, ctxSubdir, dfRel string) bool {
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
				if strings.HasPrefix(strings.ToUpper(t), "ARG ") && strings.Contains(t, "TARGETARCH") {
					return true
				}
			}
			return false
		}
	}
	return false
}
