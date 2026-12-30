package handlers

import (
	"context"
	"errors"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Muhammedhashirm009/portix/internal/config"
	"github.com/Muhammedhashirm009/portix/internal/database"
	"github.com/Muhammedhashirm009/portix/internal/docker"
	"github.com/Muhammedhashirm009/portix/internal/httputil"
	"github.com/Muhammedhashirm009/portix/internal/portmanager"
	"github.com/Muhammedhashirm009/portix/internal/tunnel"
	"github.com/Muhammedhashirm009/portix/internal/validate"
	"github.com/gin-gonic/gin"
)

// DockerHandler handles Docker container management API
type DockerHandler struct {
	client    *docker.Client
	tunnelMgr *tunnel.Manager
}

// NewDockerHandler creates a new Docker handler and recovers any stale deploys from prior crashes/restarts.
func NewDockerHandler(tunnelMgr *tunnel.Manager) *DockerHandler {
	recoverStaleDeploys()
	return &DockerHandler{
		client:    docker.NewClient(),
		tunnelMgr: tunnelMgr,
	}
}

// --- Async deploy tracking ---

const maxDeployLogBytes = 200 << 10 // keep latest 200 KB of deploy log

type DeployStatus struct {
	mu           sync.Mutex `json:"-"`
	ID           string            `json:"id"`
	Name         string            `json:"name"`
	RepoURL      string            `json:"repo_url,omitempty"`
	Branch       string            `json:"branch,omitempty"`
	Status       string            `json:"status"` // "cloning", "building", "starting", "tunneling", "done", "failed"
	Step         string            `json:"step"`
	Steps        map[string]string `json:"steps"` // clone, build, start, tunnel -> pending|active|done|warn|failed|skipped
	Log          string            `json:"log"`
	Error        string            `json:"error,omitempty"`
	BuildOutput  string            `json:"build_output,omitempty"`
	ContainerID  string            `json:"container_id,omitempty"`
	Port         int               `json:"port,omitempty"`
	InternalPort int               `json:"internal_port,omitempty"`
	TunnelDomain string            `json:"tunnel_domain,omitempty"`
	TunnelStatus string            `json:"tunnel_status,omitempty"`
	StartedAt    int64             `json:"started_at"`
	ElapsedSec   int64             `json:"elapsed_sec"`
	ServerNow    int64             `json:"server_now,omitempty"`
	Complete     bool              `json:"complete"`
}

// DeployStatusSnapshot is a mutex-free copy of DeployStatus for safe API responses.
type DeployStatusSnapshot struct {
	ID           string            `json:"id"`
	Name         string            `json:"name"`
	RepoURL      string            `json:"repo_url,omitempty"`
	Branch       string            `json:"branch,omitempty"`
	Status       string            `json:"status"`
	Step         string            `json:"step"`
	Steps        map[string]string `json:"steps"`
	Log          string            `json:"log"`
	Error        string            `json:"error,omitempty"`
	BuildOutput  string            `json:"build_output,omitempty"`
	ContainerID  string            `json:"container_id,omitempty"`
	Port         int               `json:"port,omitempty"`
	InternalPort int               `json:"internal_port,omitempty"`
	TunnelDomain string            `json:"tunnel_domain,omitempty"`
	TunnelStatus string            `json:"tunnel_status,omitempty"`
	StartedAt    int64             `json:"started_at"`
	ElapsedSec   int64             `json:"elapsed_sec"`
	ServerNow    int64             `json:"server_now,omitempty"`
	Complete     bool              `json:"complete"`
}

func cloneSteps(src map[string]string) map[string]string {
	out := make(map[string]string, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

func snapshotFromStatus(s *DeployStatus) DeployStatusSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	elapsed := s.ElapsedSec
	if !s.Complete && s.StartedAt > 0 {
		elapsed = time.Now().Unix() - s.StartedAt
	}
	return DeployStatusSnapshot{
		ID:           s.ID,
		Name:         s.Name,
		RepoURL:      s.RepoURL,
		Branch:       s.Branch,
		Status:       s.Status,
		Step:         s.Step,
		Steps:        cloneSteps(s.Steps),
		Log:          s.Log,
		Error:        s.Error,
		BuildOutput:  s.BuildOutput,
		ContainerID:  s.ContainerID,
		Port:         s.Port,
		InternalPort: s.InternalPort,
		TunnelDomain: s.TunnelDomain,
		TunnelStatus: s.TunnelStatus,
		StartedAt:    s.StartedAt,
		ElapsedSec:   elapsed,
		ServerNow:    time.Now().Unix(),
		Complete:     s.Complete,
	}
}

var (
	deploys             = map[string]*DeployStatus{}
	deploysMu           sync.RWMutex
	activeAppDeploys    = map[string]string{}
	activeDeployCancels = map[string]context.CancelFunc{}
	activeDeploysMu     sync.Mutex
)

func init() {
	// Cleanup goroutine — remove completed deploys periodically
	go func() {
		for {
			time.Sleep(15 * time.Minute)
			deploysMu.Lock()
			for id, s := range deploys {
				s.mu.Lock()
				if s.Complete {
					delete(deploys, id)
				}
				s.mu.Unlock()
			}
			deploysMu.Unlock()
		}
	}()
}

func setDeployStatus(id string, s *DeployStatus) {
	deploysMu.Lock()
	deploys[id] = s
	deploysMu.Unlock()
}

func getDeployStatus(id string) DeployStatusSnapshot {
	deploysMu.RLock()
	s, ok := deploys[id]
	deploysMu.RUnlock()
	if ok {
		return snapshotFromStatus(s)
	}
	if snap, found := loadDeployHistoryByID(id); found {
		return snap
	}
	return DeployStatusSnapshot{Status: "not_found"}
}

// ListDeploys returns active and recent async Git deployments so the UI can resume after refresh.
func (h *DockerHandler) ListDeploys(c *gin.Context) {
	deploysMu.RLock()
	list := make([]DeployStatusSnapshot, 0, len(deploys))
	for _, s := range deploys {
		list = append(list, snapshotFromStatus(s))
	}
	deploysMu.RUnlock()
	c.JSON(http.StatusOK, gin.H{"success": true, "data": list})
}

func (h *DockerHandler) dockerUnavailableReason() (bool, string) {
	cfg := config.Get()
	if cfg.EffectiveDockerHost() == "" {
		return true, "Docker is disabled. Enable the built-in QEMU VM or configure a Remote Docker Host above."
	}
	if cfg.Mode == config.ModeAndroid && cfg.EffectiveDockerHost() == "tcp://127.0.0.1:2375" {
		if vm := docker.GetVMManager(); vm != nil && !vm.IsReady() {
			st := vm.Status()
			switch st.State {
			case docker.VMStateMissingAssets:
				return true, "Built-in Alpine Docker VM bundle is not installed yet. Download it or push to " + st.VMDir
			case docker.VMStateStarting:
				return true, "Built-in Docker VM is booting (usually 30–90s on first start)..."
			case docker.VMStatePausedThermal:
				return true, "Docker VM paused by Thermal Guard (battery ≥ 45°C). Let the phone cool down before restarting."
			case docker.VMStateError:
				return true, "Docker VM error: " + st.LastError
			default:
				return true, "Built-in Docker VM is stopped. Click Start VM above to launch real dockerd on Android."
			}
		}
	}
	return false, ""
}

func (h *DockerHandler) isUsingLocalVM() bool {
	cfg := config.Get()
	return cfg.Mode == config.ModeAndroid && cfg.EffectiveDockerHost() == "tcp://127.0.0.1:2375" && docker.GetVMManager() != nil
}

// GetVMStatus returns embedded QEMU VM status and effective Docker configuration.
func (h *DockerHandler) GetVMStatus(c *gin.Context) {
	cfg := config.Get()
	var vmStatus docker.VMStatus
	if vm := docker.GetVMManager(); vm != nil {
		vmStatus = vm.Status()
	} else {
		vmStatus = docker.VMStatus{State: docker.VMStateStopped}
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"mode":           cfg.Mode,
			"docker_mode":    cfg.DockerMode,
			"docker_host":    cfg.DockerHost,
			"effective_host": cfg.EffectiveDockerHost(),
			"vm":             vmStatus,
		},
	})
}

// StartVM boots the embedded Alpine Docker VM.
func (h *DockerHandler) StartVM(c *gin.Context) {
	vm := docker.GetVMManager()
	if vm == nil {
		httputil.Error(c, http.StatusBadRequest, "Embedded QEMU VM is only available in Android mode")
		return
	}
	if err := vm.Start(); err != nil {
		httputil.Error(c, http.StatusConflict, err.Error())
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "Docker VM starting...", "data": vm.Status()})
}

// StopVM gracefully powers down the embedded Alpine Docker VM.
func (h *DockerHandler) StopVM(c *gin.Context) {
	vm := docker.GetVMManager()
	if vm == nil {
		httputil.Error(c, http.StatusBadRequest, "Embedded QEMU VM is only available in Android mode")
		return
	}
	if err := vm.Stop(); err != nil {
		httputil.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "Docker VM stopped", "data": vm.Status()})
}

// DownloadVMBundle fetches the Alpine Docker VM bundle from a manifest.json URL with SHA-256 verification.
func (h *DockerHandler) DownloadVMBundle(c *gin.Context) {
	vm := docker.GetVMManager()
	if vm == nil {
		httputil.Error(c, http.StatusBadRequest, "Embedded QEMU VM is only available in Android mode")
		return
	}
	var req struct {
		ManifestURL string `json:"manifest_url"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || strings.TrimSpace(req.ManifestURL) == "" {
		httputil.Error(c, http.StatusBadRequest, "manifest_url is required")
		return
	}
	if err := vm.StartBundleDownload(req.ManifestURL); err != nil {
		httputil.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "VM bundle download started", "data": vm.Status()})
}

// UpdateConfig updates Docker engine mode, remote host, and VM resource settings.
func (h *DockerHandler) UpdateConfig(c *gin.Context) {
	var req struct {
		DockerMode        string `json:"docker_mode"`
		DockerHost        string `json:"docker_host"`
		DockerVMRamMB     int    `json:"docker_vm_ram_mb"`
		DockerVMCPUs      int    `json:"docker_vm_cpus"`
		DockerVMAutoStart *bool  `json:"docker_vm_autostart"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		httputil.Error(c, http.StatusBadRequest, "Invalid request body")
		return
	}
	if req.DockerMode != "" && req.DockerMode != "auto" && req.DockerMode != "vm" && req.DockerMode != "remote" && req.DockerMode != "disabled" {
		httputil.Error(c, http.StatusBadRequest, "docker_mode must be auto, vm, remote, or disabled")
		return
	}
	host := strings.TrimSpace(req.DockerHost)
	if host != "" && !strings.HasPrefix(host, "tcp://") && !strings.HasPrefix(host, "unix://") {
		httputil.Error(c, http.StatusBadRequest, "docker_host must start with tcp:// or unix://")
		return
	}
	if req.DockerVMRamMB != 0 && (req.DockerVMRamMB < 512 || req.DockerVMRamMB > 2048) {
		httputil.Error(c, http.StatusBadRequest, "docker_vm_ram_mb must be between 512 and 2048")
		return
	}
	if req.DockerVMCPUs != 0 && (req.DockerVMCPUs < 1 || req.DockerVMCPUs > 6) {
		httputil.Error(c, http.StatusBadRequest, "docker_vm_cpus must be between 1 and 6")
		return
	}

	cfg := config.Get()
	if err := cfg.Update(func(c *config.Config) {
		if req.DockerMode != "" {
			c.DockerMode = req.DockerMode
		}
		if req.DockerMode == "remote" || host != "" {
			c.DockerHost = host
		} else if req.DockerMode == "vm" {
			c.DockerHost = ""
		}
		if req.DockerVMRamMB != 0 {
			c.DockerVMRamMB = req.DockerVMRamMB
		}
		if req.DockerVMCPUs != 0 {
			c.DockerVMCPUs = req.DockerVMCPUs
		}
		if req.DockerVMAutoStart != nil {
			c.DockerVMAutoStart = *req.DockerVMAutoStart
		}
	}); err != nil {
		httputil.Error(c, http.StatusInternalServerError, "Failed to save config: "+err.Error())
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "Docker configuration saved",
		"data": gin.H{
			"docker_mode":         cfg.DockerMode,
			"docker_host":         cfg.DockerHost,
			"effective_host":      cfg.EffectiveDockerHost(),
			"docker_vm_ram_mb":    cfg.DockerVMRamMB,
			"docker_vm_cpus":      cfg.DockerVMCPUs,
			"docker_vm_autostart": cfg.DockerVMAutoStart,
		},
	})
}

// ListContainers returns all containers
func (h *DockerHandler) ListContainers(c *gin.Context) {
	if off, reason := h.dockerUnavailableReason(); off {
		c.JSON(http.StatusOK, gin.H{"success": true, "available": false, "reason": reason, "data": []docker.Container{}})
		return
	}
	all := c.DefaultQuery("all", "true") == "true"
	containers, err := h.client.ListContainers(all)
	if err != nil {
		httputil.Error(c, http.StatusInternalServerError, "Docker not available: "+err.Error())
		return
	}
	// Enrich containers with configured tunnel domains from SQLite so cards show clickable live links.
	domainByID := map[string]string{}
	domainByName := map[string]string{}
	if rows, qErr := database.DB().Query("SELECT container_id, name, domain FROM docker_apps WHERE domain != ''"); qErr == nil {
		defer rows.Close()
		for rows.Next() {
			var cid, name, dom string
			if err := rows.Scan(&cid, &name, &dom); err == nil {
				if cid != "" {
					domainByID[cid] = dom
				}
				if name != "" {
					domainByName[name] = dom
				}
			}
		}
	}
	for i := range containers {
		if d, ok := domainByID[containers[i].ID]; ok {
			containers[i].TunnelDomain = d
		} else if d, ok := domainByName[containers[i].Name]; ok {
			containers[i].TunnelDomain = d
		}
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "available": true, "data": containers})
}

// CreateContainer creates and starts a new container
func (h *DockerHandler) CreateContainer(c *gin.Context) {
	if off, reason := h.dockerUnavailableReason(); off {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "error": reason})
		return
	}
	var req struct {
		Name          string            `json:"name"`
		Image         string            `json:"image"`
		Ports         map[string]string `json:"ports"`
		Env           []string          `json:"env"`
		Volumes       map[string]string `json:"volumes"`
		RestartPolicy string            `json:"restart_policy"`
		Command       []string          `json:"command"`
		TunnelDomain  string            `json:"tunnel_domain"`
	}

	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "Invalid request"})
		return
	}

	if req.Image == "" {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "Image is required"})
		return
	}
	if err := docker.ValidateImageRef(req.Image); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": err.Error()})
		return
	}
	if err := docker.ValidateRestartPolicy(req.RestartPolicy); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": err.Error()})
		return
	}

	if req.Name == "" {
		req.Name = "tp-container"
	}
	if err := validate.ContainerName(req.Name); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": err.Error()})
		return
	}

	var volMounts []docker.VolumeMount
	for hp, cp := range req.Volumes {
		volMounts = append(volMounts, docker.VolumeMount{HostPath: hp, ContainerPath: cp})
	}
	if err := docker.ValidateVolumeMounts(volMounts); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": err.Error()})
		return
	}

	var hostPorts []int
	for _, hp := range req.Ports {
		p, err := strconv.Atoi(strings.TrimSpace(hp))
		if err != nil || p <= 0 {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "Invalid host port: " + hp})
			return
		}
		if err := portmanager.Get().CheckHostPortConflict(p, req.Name, true); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": err.Error()})
			return
		}
		if h.isUsingLocalVM() {
			if err := docker.ValidateHostPort(p); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": err.Error()})
				return
			}
		}
		hostPorts = append(hostPorts, p)
	}

	if req.TunnelDomain != "" {
		fqdn, derr := EnforceDomainAvailability(nil, req.TunnelDomain, "", false)
		if derr != nil {
			var dce *DomainCheckError
			if errors.As(derr, &dce) {
				c.JSON(dce.StatusCode, gin.H{"success": false, "error": dce.Error(), "check": dce.Result})
				return
			}
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": derr.Error()})
			return
		}
		req.TunnelDomain = fqdn
	}

	log.Printf("[docker] Creating container: %s (image: %s)", req.Name, req.Image)

	createReq := docker.CreateContainerRequest{
		Name:          req.Name,
		Image:         req.Image,
		Ports:         req.Ports,
		Env:           req.Env,
		Volumes:       req.Volumes,
		RestartPolicy: req.RestartPolicy,
		Command:       req.Command,
	}

	containerID, err := h.client.CreateContainer(createReq)
	if err != nil {
		httputil.Error(c, http.StatusInternalServerError, err.Error())
		return
	}

	// Forward published TCP ports dynamically through QEMU QMP on Android VM
	if h.isUsingLocalVM() {
		vm := docker.GetVMManager()
		for _, hp := range hostPorts {
			if err := vm.AddHostFwd(hp, hp); err != nil {
				log.Printf("[docker] Warning: QMP hostfwd failed for port %d: %v", hp, err)
			}
		}
	}

	// Auto-tunnel if domain specified
	var tunnelWarning string
	if req.TunnelDomain != "" && h.tunnelMgr != nil && len(hostPorts) > 0 {
		hostPort := hostPorts[0]
		_ = upsertDockerAppRow(containerID, req.Name, req.TunnelDomain, hostPort, 0, req.Image, "running", volMounts)

		if err := h.tunnelMgr.AddIngressRule(req.TunnelDomain, hostPort, "docker", 0); err != nil {
			log.Printf("[docker] Tunnel ingress failed for %s: %v", req.TunnelDomain, err)
			tunnelWarning = err.Error()
		} else {
			log.Printf("[docker] Tunnel ingress added: %s → 127.0.0.1:%d", req.TunnelDomain, hostPort)
		}
	}

	respData := gin.H{
		"id":   containerID,
		"name": req.Name,
	}
	if tunnelWarning != "" {
		respData["tunnel_warning"] = tunnelWarning
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data":    respData,
	})
}

// ContainerAction handles start/stop/restart/remove
func (h *DockerHandler) ContainerAction(c *gin.Context) {
	if off, reason := h.dockerUnavailableReason(); off {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "error": reason})
		return
	}
	id := c.Param("id")
	action := c.Param("action")

	var fwdPorts []int
	if h.isUsingLocalVM() {
		fwdPorts, _ = h.client.InspectContainerHostPorts(id)
	}

	var err error
	switch action {
	case "start":
		err = h.client.StartContainer(id)
		if err == nil && h.isUsingLocalVM() {
			vm := docker.GetVMManager()
			for _, hp := range fwdPorts {
				_ = vm.AddHostFwd(hp, hp)
			}
		}
	case "stop":
		err = h.client.StopContainer(id)
		if err == nil && h.isUsingLocalVM() {
			vm := docker.GetVMManager()
			for _, hp := range fwdPorts {
				_ = vm.RemoveHostFwd(hp)
			}
		}
	case "restart":
		err = h.client.RestartContainer(id)
		if err == nil && h.isUsingLocalVM() {
			vm := docker.GetVMManager()
			for _, hp := range fwdPorts {
				_ = vm.AddHostFwd(hp, hp)
			}
		}
	case "remove":
		removeVolumes := c.Query("volumes") == "true"
		_, _, _, ctName, _ := h.client.InspectContainerState(id)
		if ctName == "" {
			ctName = id
		}
		err = h.client.RemoveContainerWithVolumes(id, true, removeVolumes)
		// Treat already-gone container as cleaned so stale DB entries can be removed cleanly.
		if err != nil {
			low := strings.ToLower(err.Error())
			if strings.Contains(low, "(404)") || strings.Contains(low, "no such container") {
				err = nil
			}
		}
		if err == nil {
			var domain string
			var mappedPort int
			_ = database.DB().QueryRow("SELECT domain, mapped_port FROM docker_apps WHERE container_id = ? OR name = ?", id, ctName).Scan(&domain, &mappedPort)
			if domain != "" && h.tunnelMgr != nil {
				if terr := h.tunnelMgr.RemoveIngressRule(domain); terr != nil {
					log.Printf("[docker] Warning: failed to remove tunnel for %s: %v", domain, terr)
				} else {
					log.Printf("[docker] Removed tunnel + DNS for container %s (domain: %s)", id, domain)
				}
			}
			_, _ = database.DB().Exec("DELETE FROM docker_apps WHERE container_id = ? OR name = ?", id, ctName)
			// Mark managed app stopped rather than leaving a dangling container ID; keep its reserved port for redeploy.
			var managedCount int
			_ = database.DB().QueryRow("SELECT COUNT(*) FROM deploy_apps WHERE active_container_id = ? OR name = ?", id, ctName).Scan(&managedCount)
			_, _ = database.DB().Exec("UPDATE deploy_apps SET active_container_id = '', status = 'stopped', updated_at = CURRENT_TIMESTAMP WHERE active_container_id = ? OR name = ?", id, ctName)
			if managedCount == 0 && mappedPort > 0 {
				_ = portmanager.Get().Release(mappedPort)
			}
			if h.isUsingLocalVM() {
				vm := docker.GetVMManager()
				for _, hp := range fwdPorts {
					_ = vm.RemoveHostFwd(hp)
				}
			}
		}
	default:
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "Invalid action: " + action})
		return
	}

	if err != nil {
		httputil.Error(c, http.StatusInternalServerError, err.Error())
		return
	}

	c.JSON(http.StatusOK, gin.H{"success": true, "message": action + " successful"})
}

// GetContainerLogs returns container logs
func (h *DockerHandler) GetContainerLogs(c *gin.Context) {
	if off, reason := h.dockerUnavailableReason(); off {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "error": reason})
		return
	}
	id := c.Param("id")
	tail := 100
	if t := c.Query("tail"); t != "" {
		if n, err := strconv.Atoi(t); err == nil && n > 0 {
			if n > 10000 {
				n = 10000
			}
			tail = n
		}
	}

	logs, err := h.client.GetContainerLogs(id, tail)
	if err != nil {
		low := strings.ToLower(err.Error())
		if strings.Contains(low, "(404)") || strings.Contains(low, "no such container") {
			httputil.Error(c, http.StatusNotFound, "Container not created yet — inspect build output in Deployments tab")
			return
		}
		httputil.Error(c, http.StatusInternalServerError, err.Error())
		return
	}

	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{"logs": logs}})
}

// ListImages returns Docker images enriched with in-use status from existing containers.
func (h *DockerHandler) ListImages(c *gin.Context) {
	if off, reason := h.dockerUnavailableReason(); off {
		c.JSON(http.StatusOK, gin.H{"success": true, "available": false, "reason": reason, "data": []docker.Image{}})
		return
	}
	images, err := h.client.ListImages()
	if err != nil {
		httputil.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	if containers, cerr := h.client.ListContainers(true); cerr == nil {
		usedIDs := map[string]bool{}
		usedRefs := map[string]bool{}
		for _, ct := range containers {
			if ct.ImageID != "" {
				usedIDs[ct.ImageID] = true
			}
			if ct.Image != "" {
				usedRefs[ct.Image] = true
				if strings.HasPrefix(ct.Image, "sha256:") {
					s := strings.TrimPrefix(ct.Image, "sha256:")
					if len(s) > 12 {
						s = s[:12]
					}
					usedIDs[s] = true
				}
			}
		}
		for i := range images {
			if usedIDs[images[i].ID] {
				images[i].InUse = true
				continue
			}
			for _, tag := range images[i].Tags {
				if usedRefs[tag] {
					images[i].InUse = true
					break
				}
			}
		}
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "available": true, "data": images})
}

// DeleteImage removes a local Docker image by tag or ID (?ref=...&force=true|false).
func (h *DockerHandler) DeleteImage(c *gin.Context) {
	if off, reason := h.dockerUnavailableReason(); off {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "error": reason})
		return
	}
	ref := strings.TrimSpace(c.Query("ref"))
	if ref == "" || strings.ContainsAny(ref, " \t\r\n") || strings.Contains(ref, "..") {
		httputil.Error(c, http.StatusBadRequest, "Valid image ref or ID is required")
		return
	}
	force := c.Query("force") == "true" || c.Query("force") == "1"
	if err := h.client.RemoveImageForce(ref, force); err != nil {
		if strings.Contains(err.Error(), "(409)") {
			httputil.Error(c, http.StatusConflict, "Image is in use by a container — stop/remove that container first, or force delete.")
			return
		}
		httputil.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "Image deleted: " + ref})
}

// PruneImages deletes dangling images (or all unused images when {"all": true}).
func (h *DockerHandler) PruneImages(c *gin.Context) {
	if off, reason := h.dockerUnavailableReason(); off {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "error": reason})
		return
	}
	var req struct {
		All bool `json:"all"`
	}
	_ = c.ShouldBindJSON(&req)
	deleted, reclaimed, err := h.client.PruneImages(req.All)
	if err != nil {
		httputil.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"deleted_count":   deleted,
			"space_reclaimed": reclaimed,
		},
	})
}

// PruneContainers removes all stopped/exited containers (e.g. old failed build leftovers).
func (h *DockerHandler) PruneContainers(c *gin.Context) {
	if off, reason := h.dockerUnavailableReason(); off {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "error": reason})
		return
	}
	deleted, reclaimed, err := h.client.PruneContainers()
	if err != nil {
		httputil.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"deleted_count":   deleted,
			"space_reclaimed": reclaimed,
		},
	})
}

// PullImage pulls a Docker image
func (h *DockerHandler) PullImage(c *gin.Context) {
	if off, reason := h.dockerUnavailableReason(); off {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "error": reason})
		return
	}
	var req struct {
		Image string `json:"image"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || strings.TrimSpace(req.Image) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "Image name is required"})
		return
	}
	req.Image = strings.TrimSpace(req.Image)
	if err := docker.ValidateImageRef(req.Image); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": err.Error()})
		return
	}

	log.Printf("[docker] Pulling image: %s", req.Image)
	if err := h.client.PullImage(req.Image); err != nil {
		httputil.Error(c, http.StatusInternalServerError, err.Error())
		return
	}

	c.JSON(http.StatusOK, gin.H{"success": true, "message": "Image pulled: " + req.Image})
}

// DeployFromRepo starts a persistent Heroku/Koyeb-style async deploy from a Git repo or Docker image.
func (h *DockerHandler) DeployFromRepo(c *gin.Context) {
	if off, reason := h.dockerUnavailableReason(); off {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "error": reason})
		return
	}
	var req struct {
		SourceType     string          `json:"source_type"` // "git" (default) or "image"
		RepoURL        string          `json:"repo_url"`
		Branch         string          `json:"branch"`
		DockerfilePath string          `json:"dockerfile_path"`
		BuildContext   string          `json:"build_context"`
		Image          string          `json:"image"`
		Name           string          `json:"name"`
		Port           int             `json:"port"`
		InternalPort   int             `json:"internal_port"`
		HealthPath     string          `json:"health_path"`
		RestartPolicy  string          `json:"restart_policy"`
		Env            []string        `json:"env"`
		EnvVars        []docker.EnvVar `json:"env_vars"`
		EnvRaw         string               `json:"env_raw"`
		BuildArgs      []docker.EnvVar      `json:"build_args"`
		Volumes        []docker.VolumeMount `json:"volumes"`
		TunnelDomain   string               `json:"tunnel_domain"`
	}

	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "Invalid request"})
		return
	}

	sourceType := strings.ToLower(strings.TrimSpace(req.SourceType))
	if sourceType == "" {
		if req.Image != "" && req.RepoURL == "" {
			sourceType = "image"
		} else {
			sourceType = "git"
		}
	}

	req.RepoURL = strings.TrimSpace(req.RepoURL)
	req.Image = strings.TrimSpace(req.Image)
	req.Name = strings.TrimSpace(req.Name)
	req.Branch = strings.TrimSpace(req.Branch)
	req.TunnelDomain = strings.TrimSpace(req.TunnelDomain)

	if req.Name == "" {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "Service name is required"})
		return
	}
	if err := validate.ContainerName(req.Name); err != nil {
		httputil.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	if sourceType == "git" {
		if req.RepoURL == "" {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "Repository URL is required"})
			return
		}
		if err := validate.RepoURL(req.RepoURL); err != nil {
			httputil.Error(c, http.StatusBadRequest, err.Error())
			return
		}
		if err := validateRelPath("dockerfile_path", req.DockerfilePath); err != nil {
			httputil.Error(c, http.StatusBadRequest, err.Error())
			return
		}
		if err := validateRelPath("build_context", req.BuildContext); err != nil {
			httputil.Error(c, http.StatusBadRequest, err.Error())
			return
		}
	} else if sourceType == "image" {
		if err := docker.ValidateImageRef(req.Image); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": err.Error()})
			return
		}
	} else {
		httputil.Error(c, http.StatusBadRequest, "source_type must be git or image")
		return
	}
	if err := docker.ValidateRestartPolicy(req.RestartPolicy); err != nil {
		httputil.Error(c, http.StatusBadRequest, err.Error())
		return
	}

	volumes := req.Volumes
	if sourceType == "image" && len(volumes) == 0 {
		volumes = docker.DefaultVolumesForImage(config.Get().AppsDir, req.Name, req.Image)
	}
	if err := docker.ValidateVolumeMounts(volumes); err != nil {
		httputil.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	if volumes == nil {
		volumes = []docker.VolumeMount{}
	}

	prevApp, _ := getDeployApp(req.Name)
	if req.TunnelDomain != "" {
		var existingDomain string
		if prevApp != nil {
			existingDomain = prevApp.TunnelDomain
		}
		fqdn, derr := EnforceDomainAvailability(nil, req.TunnelDomain, existingDomain, false)
		if derr != nil {
			var dce *DomainCheckError
			if errors.As(derr, &dce) {
				c.JSON(dce.StatusCode, gin.H{"success": false, "error": dce.Error(), "check": dce.Result})
				return
			}
			httputil.Error(c, http.StatusBadRequest, "Invalid tunnel domain: "+derr.Error())
			return
		}
		req.TunnelDomain = fqdn
	}

	if req.Port > 0 {
		if err := validate.PortNumber(req.Port); err != nil {
			httputil.Error(c, http.StatusBadRequest, err.Error())
			return
		}
		checkListen := prevApp == nil || prevApp.HostPort != req.Port
		if err := portmanager.Get().CheckHostPortConflict(req.Port, req.Name, checkListen); err != nil {
			httputil.Error(c, http.StatusBadRequest, err.Error())
			return
		}
		if h.isUsingLocalVM() {
			if err := docker.ValidateHostPort(req.Port); err != nil {
				httputil.Error(c, http.StatusBadRequest, err.Error())
				return
			}
		}
	}
	if req.InternalPort > 0 {
		if err := validate.PortNumber(req.InternalPort); err != nil {
			httputil.Error(c, http.StatusBadRequest, "Internal port: "+err.Error())
			return
		}
	}

	if req.Port == 0 {
		if prevApp != nil && prevApp.HostPort > 0 {
			req.Port = prevApp.HostPort
		} else {
			pm := portmanager.Get()
			port, err := pm.Allocate("docker", 0, req.Name)
			if err != nil {
				httputil.Error(c, http.StatusInternalServerError, "Port allocation failed: "+err.Error())
				return
			}
			req.Port = port
		}
	} else {
		_ = portmanager.Get().ReserveSpecific(req.Port, "docker", 0)
	}
	if req.Branch == "" {
		req.Branch = "main"
	}
	effInternal := req.InternalPort
	if effInternal == 0 {
		effInternal = req.Port
	}
	if req.HealthPath == "" {
		req.HealthPath = "/"
	}
	if !strings.HasPrefix(req.HealthPath, "/") {
		req.HealthPath = "/" + req.HealthPath
	}
	if req.RestartPolicy == "" {
		req.RestartPolicy = "unless-stopped"
	}

	// Merge structured EnvVars, raw .env text, or legacy ["KEY=VAL"] array
	envVars := req.EnvVars
	if len(envVars) == 0 && strings.TrimSpace(req.EnvRaw) != "" {
		envVars, _ = docker.ParseEnvFile(req.EnvRaw)
	}
	if len(envVars) == 0 && len(req.Env) > 0 {
		envVars, _ = docker.ParseEnvFile(strings.Join(req.Env, "\n"))
	}
	if envVars == nil {
		envVars = []docker.EnvVar{}
	}
	if req.BuildArgs == nil {
		req.BuildArgs = []docker.EnvVar{}
	}

	app := &DeployApp{
		Name:           req.Name,
		SourceType:     sourceType,
		RepoURL:        req.RepoURL,
		Branch:         req.Branch,
		DockerfilePath: req.DockerfilePath,
		BuildContext:   req.BuildContext,
		ImageTag:       req.Image,
		HostPort:       req.Port,
		InternalPort:   effInternal,
		TunnelDomain:   req.TunnelDomain,
		EnvVars:        envVars,
		BuildArgs:      req.BuildArgs,
		Volumes:        volumes,
		HealthPath:     req.HealthPath,
		RestartPolicy:  req.RestartPolicy,
	}
	deployID, err := h.launchDeployJob(app, "initial", false, false)
	if err != nil {
		httputil.Error(c, http.StatusConflict, err.Error())
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"deploy_id":     deployID,
			"name":          req.Name,
			"port":          req.Port,
			"internal_port": effInternal,
			"volumes":       volumes,
		},
	})
}

// GetDeployStatus returns the current status of an async deploy
func (h *DockerHandler) GetDeployStatus(c *gin.Context) {
	id := c.Param("id")
	status := getDeployStatus(id)
	if status.Status == "not_found" {
		c.JSON(http.StatusNotFound, gin.H{"success": false, "error": "Deploy not found"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": status})
}
