package docker

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Muhammedhashirm009/portix/internal/config"
	"github.com/Muhammedhashirm009/portix/internal/validate"
	"github.com/shirou/gopsutil/v3/mem"
)

// Container represents a Docker container
type Container struct {
	ID           string            `json:"id"`
	Name         string            `json:"name"`
	Image        string            `json:"image"`
	ImageID      string            `json:"image_id,omitempty"`
	Status       string            `json:"status"`
	State   string            `json:"state"`
	Ports   []PortMapping     `json:"ports"`
	Created      int64             `json:"created"`
	Labels       map[string]string `json:"labels,omitempty"`
	TunnelDomain string            `json:"tunnel_domain,omitempty"`
}

// PortMapping represents a port mapping
type PortMapping struct {
	PrivatePort int    `json:"private_port"`
	PublicPort  int    `json:"public_port"`
	Type        string `json:"type"`
}

// Image represents a Docker image
type Image struct {
	ID      string   `json:"id"`
	Tags    []string `json:"tags"`
	Size    int64    `json:"size"`
	Created int64    `json:"created"`
	InUse   bool     `json:"in_use"`
}

// CreateContainerRequest holds container creation params
type CreateContainerRequest struct {
	Name          string            `json:"name"`
	Image         string            `json:"image"`
	Ports         map[string]string `json:"ports"`           // "8080/tcp" -> "8080"
	Env           []string          `json:"env"`             // ["KEY=VALUE"]
	Volumes       map[string]string `json:"volumes"`         // "/host/path" -> "/container/path"
	VolumeMounts  []VolumeMount     `json:"volume_mounts"`   // ordered mounts with optional ReadOnly flag
	RestartPolicy string            `json:"restart_policy"`  // "always", "unless-stopped", "on-failure", "no", ""
	Command       []string          `json:"command"`
}

// Client communicates with Docker Engine API via Unix socket
type Client struct {
	httpc *http.Client
}

// NewClient creates a Docker API client that resolves EffectiveDockerHost dynamically per connection.
func NewClient() *Client {
	dial := func(ctx context.Context, _, _ string) (net.Conn, error) {
		dockerHost := config.Get().EffectiveDockerHost()
		if dockerHost == "" {
			return nil, fmt.Errorf("docker host not configured")
		}
		if strings.HasPrefix(dockerHost, "tcp://") {
			return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "tcp", strings.TrimPrefix(dockerHost, "tcp://"))
		}
		sockPath := strings.TrimPrefix(dockerHost, "unix://")
		return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "unix", sockPath)
	}

	return &Client{
		httpc: &http.Client{
			Transport: &http.Transport{
				DialContext:       dial,
				DisableKeepAlives: true,
			},
			// No global timeout: per-request contexts enforce fast timeouts for API calls
			// and long timeouts for image pulls (15m) and QEMU TCG builds (30m).
		},
	}
}

// Ping checks if Docker daemon is accessible (short 3s timeout).
func (c *Client) Ping() error {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", "http://localhost/v1.43/_ping", nil)
	if err != nil {
		return err
	}
	resp, err := c.httpc.Do(req)
	if err != nil {
		return fmt.Errorf("docker not reachable: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("docker ping returned HTTP %d", resp.StatusCode)
	}
	return nil
}

// ListContainers returns all containers
func (c *Client) ListContainers(all bool) ([]Container, error) {
	apiURL := "/containers/json"
	if all {
		apiURL += "?all=true"
	}

	resp, err := c.do("GET", apiURL, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("list containers (%d): %s", resp.StatusCode, strings.TrimSpace(string(errBody)))
	}

	var raw []struct {
		ID      string            `json:"Id"`
		Names   []string          `json:"Names"`
		Image   string            `json:"Image"`
		ImageID string            `json:"ImageID"`
		Status  string            `json:"Status"`
		State   string   `json:"State"`
		Created int64    `json:"Created"`
		Labels  map[string]string `json:"Labels"`
		Ports   []struct {
			PrivatePort int    `json:"PrivatePort"`
			PublicPort  int    `json:"PublicPort"`
			Type        string `json:"Type"`
		} `json:"Ports"`
	}

	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		return nil, fmt.Errorf("decode containers: %w", err)
	}

	containers := make([]Container, len(raw))
	for i, r := range raw {
		name := ""
		if len(r.Names) > 0 {
			name = strings.TrimPrefix(r.Names[0], "/")
		}
		ports := make([]PortMapping, len(r.Ports))
		for j, p := range r.Ports {
			ports[j] = PortMapping{
				PrivatePort: p.PrivatePort,
				PublicPort:  p.PublicPort,
				Type:        p.Type,
			}
		}
		id := r.ID
		if len(id) > 12 {
			id = id[:12]
		}
		imgID := strings.TrimPrefix(r.ImageID, "sha256:")
		if len(imgID) > 12 {
			imgID = imgID[:12]
		}
		containers[i] = Container{
			ID:      id,
			Name:    name,
			Image:   r.Image,
			ImageID: imgID,
			Status:  r.Status,
			State:   r.State,
			Ports:   ports,
			Created: r.Created,
			Labels:  r.Labels,
		}
	}
	return containers, nil
}

// CreateContainer creates and starts a container
func (c *Client) CreateContainer(req CreateContainerRequest) (string, error) {
	return c.CreateContainerContext(context.Background(), req)
}

// CreateContainerContext creates and starts a container, cleaning up if start fails.
func (c *Client) CreateContainerContext(ctx context.Context, req CreateContainerRequest) (string, error) {
	// Build Docker API request body
	body := map[string]interface{}{
		"Image": req.Image,
		"Env":   req.Env,
	}

	if len(req.Command) > 0 {
		body["Cmd"] = req.Command
	}

	// Port bindings
	exposedPorts := map[string]interface{}{}
	portBindings := map[string]interface{}{}
	for containerPort, hostPort := range req.Ports {
		exposedPorts[containerPort] = struct{}{}
		portBindings[containerPort] = []map[string]string{
			{"HostPort": hostPort},
		}
	}
	body["ExposedPorts"] = exposedPorts

	// Host config — map host.docker.internal so containers can reach host MariaDB/services safely
	hostConfig := map[string]interface{}{
		"PortBindings": portBindings,
		"ExtraHosts":   []string{"host.docker.internal:host-gateway"},
	}

	// Volumes / Binds
	binds := []string{}
	if len(req.VolumeMounts) > 0 {
		for _, m := range req.VolumeMounts {
			entry := strings.TrimSpace(m.HostPath) + ":" + strings.TrimSpace(m.ContainerPath)
			if m.ReadOnly {
				entry += ":ro"
			}
			binds = append(binds, entry)
		}
	} else if len(req.Volumes) > 0 {
		for hostPath, containerPath := range req.Volumes {
			binds = append(binds, hostPath+":"+containerPath)
		}
	}
	if len(binds) > 0 {
		hostConfig["Binds"] = binds
	}

	// Restart policy
	if req.RestartPolicy != "" {
		hostConfig["RestartPolicy"] = map[string]interface{}{
			"Name": req.RestartPolicy,
		}
	}

	body["HostConfig"] = hostConfig

	// Create — URL-encode container name
	apiURL := "/containers/create"
	if req.Name != "" {
		apiURL += "?name=" + url.QueryEscape(req.Name)
	}

	resp, err := c.doJSON("POST", apiURL, body)
	if err != nil {
		return "", fmt.Errorf("create container: %w", err)
	}
	if resp.StatusCode == http.StatusNotFound {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		_ = resp.Body.Close()
		if isLocalBuildTag(req.Image) {
			return "", fmt.Errorf("local image %s not found (build may have failed or timed out): %s", req.Image, strings.TrimSpace(string(errBody)))
		}
		log.Printf("[docker] Image %s missing locally (%s) — pulling automatically...", req.Image, strings.TrimSpace(string(errBody)))
		if err := c.PullImageStream(ctx, req.Image, nil); err != nil {
			return "", fmt.Errorf("auto-pull %s failed: %w", req.Image, err)
		}
		resp, err = c.doJSON("POST", apiURL, body)
		if err != nil {
			return "", fmt.Errorf("create container after pull: %w", err)
		}
	}
	defer resp.Body.Close()

	if resp.StatusCode != 201 {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return "", fmt.Errorf("create failed (%d): %s", resp.StatusCode, strings.TrimSpace(string(errBody)))
	}

	var result struct {
		ID string `json:"Id"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return "", fmt.Errorf("failed to decode container creation response: %w", err)
	}
	containerID := result.ID

	// Start the container and verify Docker returned 204 (started) or 304 (already started).
	startResp, err := c.do("POST", "/containers/"+url.PathEscape(containerID)+"/start", nil)
	if err != nil {
		_ = c.RemoveContainer(containerID, true)
		return "", fmt.Errorf("start container: %w", err)
	}
	startBody, _ := io.ReadAll(io.LimitReader(startResp.Body, 4096))
	_ = startResp.Body.Close()
	if startResp.StatusCode != http.StatusNoContent && startResp.StatusCode != http.StatusNotModified {
		_ = c.RemoveContainer(containerID, true)
		return "", fmt.Errorf("start failed (%d): %s", startResp.StatusCode, strings.TrimSpace(string(startBody)))
	}

	id := containerID
	if len(id) > 12 {
		id = id[:12]
	}
	log.Printf("[docker] Container created and started: %s (%s)", req.Name, id)
	return id, nil
}

// StartContainer starts a stopped container
func (c *Client) StartContainer(id string) error {
	resp, err := c.do("POST", "/containers/"+id+"/start", nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == 304 {
		return nil // already started
	}
	if resp.StatusCode != 204 {
		errBody, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("start failed (%d): %s", resp.StatusCode, string(errBody))
	}
	return nil
}

// StopContainer stops a running container
func (c *Client) StopContainer(id string) error {
	resp, err := c.do("POST", "/containers/"+id+"/stop?t=10", nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == 304 {
		return nil // already stopped
	}
	if resp.StatusCode != 204 {
		errBody, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("stop failed (%d): %s", resp.StatusCode, string(errBody))
	}
	return nil
}

// RestartContainer restarts a container
func (c *Client) RestartContainer(id string) error {
	resp, err := c.do("POST", "/containers/"+id+"/restart?t=10", nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 204 {
		errBody, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("restart failed (%d): %s", resp.StatusCode, string(errBody))
	}
	return nil
}

// RemoveContainer removes a container without wiping anonymous volumes by default.
func (c *Client) RemoveContainer(id string, force bool) error {
	return c.RemoveContainerWithVolumes(id, force, false)
}

// RemoveContainerWithVolumes removes a container and optionally its anonymous volumes.
func (c *Client) RemoveContainerWithVolumes(id string, force, removeVolumes bool) error {
	q := url.Values{}
	if removeVolumes {
		q.Set("v", "true")
	}
	if force {
		q.Set("force", "true")
	}
	apiURL := "/containers/" + url.PathEscape(id)
	if enc := q.Encode(); enc != "" {
		apiURL += "?" + enc
	}
	resp, err := c.do("DELETE", apiURL, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("remove failed (%d): %s", resp.StatusCode, strings.TrimSpace(string(errBody)))
	}
	return nil
}

// InspectContainerState returns running state, status string, exit code, and container name.
func (c *Client) InspectContainerState(id string) (running bool, status string, exitCode int, name string, err error) {
	resp, err := c.do("GET", "/containers/"+url.PathEscape(id)+"/json", nil)
	if err != nil {
		return false, "", 0, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return false, "", 0, "", fmt.Errorf("inspect failed (%d): %s", resp.StatusCode, strings.TrimSpace(string(errBody)))
	}
	var info struct {
		Name  string `json:"Name"`
		State struct {
			Running  bool   `json:"Running"`
			Status   string `json:"Status"`
			ExitCode int    `json:"ExitCode"`
		} `json:"State"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil {
		return false, "", 0, "", err
	}
	return info.State.Running, info.State.Status, info.State.ExitCode, strings.TrimPrefix(info.Name, "/"), nil
}

// RemoveImage deletes a local image tag or ID without forcing removal of in-use images.
func (c *Client) RemoveImage(ref string) error {
	return c.RemoveImageForce(ref, false)
}

// RemoveImageForce deletes a local image tag or ID, optionally passing force=true.
func (c *Client) RemoveImageForce(ref string, force bool) error {
	q := url.Values{}
	if force {
		q.Set("force", "true")
	}
	path := "/images/" + url.PathEscape(ref)
	if enc := q.Encode(); enc != "" {
		path += "?" + enc
	}
	resp, err := c.do("DELETE", path, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNotFound {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return fmt.Errorf("remove image failed (%d): %s", resp.StatusCode, strings.TrimSpace(string(errBody)))
	}
	return nil
}

// PruneImages removes dangling images (or all unused images when allUnused=true).
func (c *Client) PruneImages(allUnused bool) (int, int64, error) {
	path := "/images/prune"
	if allUnused {
		filters, _ := json.Marshal(map[string][]string{"dangling": {"false"}})
		path += "?filters=" + url.QueryEscape(string(filters))
	}
	resp, err := c.do("POST", path, nil)
	if err != nil {
		return 0, 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return 0, 0, fmt.Errorf("prune images failed (%d): %s", resp.StatusCode, strings.TrimSpace(string(errBody)))
	}
	var out struct {
		ImagesDeleted  []json.RawMessage `json:"ImagesDeleted"`
		SpaceReclaimed int64             `json:"SpaceReclaimed"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return 0, 0, fmt.Errorf("decode prune images: %w", err)
	}
	return len(out.ImagesDeleted), out.SpaceReclaimed, nil
}

// PruneContainers removes all stopped/exited containers.
func (c *Client) PruneContainers() (int, int64, error) {
	resp, err := c.do("POST", "/containers/prune", nil)
	if err != nil {
		return 0, 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return 0, 0, fmt.Errorf("prune containers failed (%d): %s", resp.StatusCode, strings.TrimSpace(string(errBody)))
	}
	var out struct {
		ContainersDeleted []string `json:"ContainersDeleted"`
		SpaceReclaimed    int64    `json:"SpaceReclaimed"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return 0, 0, fmt.Errorf("decode prune containers: %w", err)
	}
	return len(out.ContainersDeleted), out.SpaceReclaimed, nil
}

// DaemonArch returns the Docker daemon architecture (e.g. "aarch64", "arm64", "x86_64").
func (c *Client) DaemonArch() (string, error) {
	resp, err := c.do("GET", "/info", nil)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("info failed (%d)", resp.StatusCode)
	}
	var info struct {
		Architecture string `json:"Architecture"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil {
		return "", err
	}
	return strings.TrimSpace(info.Architecture), nil
}

// InspectContainerHostPorts returns unique TCP host ports published by a container.
func (c *Client) InspectContainerHostPorts(id string) ([]int, error) {
	resp, err := c.do("GET", "/containers/"+url.PathEscape(id)+"/json", nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return nil, fmt.Errorf("inspect failed (%d): %s", resp.StatusCode, strings.TrimSpace(string(errBody)))
	}
	var info struct {
		HostConfig struct {
			PortBindings map[string][]struct {
				HostPort string `json:"HostPort"`
			} `json:"PortBindings"`
		} `json:"HostConfig"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil {
		return nil, err
	}
	seen := map[int]bool{}
	var ports []int
	for protoPort, bindings := range info.HostConfig.PortBindings {
		if strings.HasSuffix(strings.ToLower(protoPort), "/udp") {
			continue
		}
		for _, b := range bindings {
			if p, err := strconv.Atoi(strings.TrimSpace(b.HostPort)); err == nil && p > 0 && !seen[p] {
				seen[p] = true
				ports = append(ports, p)
			}
		}
	}
	return ports, nil
}

// GetContainerLogs returns the last N lines of logs
func (c *Client) GetContainerLogs(id string, tail int) (string, error) {
	apiURL := fmt.Sprintf("/containers/%s/logs?stdout=true&stderr=true&tail=%d&timestamps=true", id, tail)
	resp, err := c.do("GET", apiURL, nil)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return "", fmt.Errorf("logs failed (%d): %s", resp.StatusCode, strings.TrimSpace(string(errBody)))
	}

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}

	// Docker log output normally uses 8-byte multiplexed frames (stream type 0/1/2 + 3 zero bytes + big-endian size).
	// If it doesn't look multiplexed (e.g. TTY container), return plain text directly.
	if len(raw) >= 8 && (raw[0] == 1 || raw[0] == 2) && raw[1] == 0 && raw[2] == 0 && raw[3] == 0 {
		lines := []string{}
		data := raw
		for len(data) >= 8 {
			size := int(data[4])<<24 | int(data[5])<<16 | int(data[6])<<8 | int(data[7])
			data = data[8:]
			if size > len(data) {
				size = len(data)
			}
			line := strings.TrimRight(string(data[:size]), "\n\r")
			if line != "" {
				lines = append(lines, line)
			}
			data = data[size:]
		}
		return strings.Join(lines, "\n"), nil
	}
	return strings.TrimRight(string(raw), "\n\r"), nil
}

// ListImages returns local Docker images
func (c *Client) ListImages() ([]Image, error) {
	resp, err := c.do("GET", "/images/json", nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("list images (%d): %s", resp.StatusCode, strings.TrimSpace(string(errBody)))
	}

	var raw []struct {
		ID          string   `json:"Id"`
		RepoTags    []string `json:"RepoTags"`
		Size        int64    `json:"Size"`
		Created     int64    `json:"Created"`
	}

	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		return nil, fmt.Errorf("decode images: %w", err)
	}

	images := make([]Image, len(raw))
	for i, r := range raw {
		id := r.ID
		if strings.HasPrefix(id, "sha256:") {
			id = id[7:]
		}
		if len(id) > 12 {
			id = id[:12]
		}
		images[i] = Image{
			ID:      id,
			Tags:    r.RepoTags,
			Size:    r.Size,
			Created: r.Created,
		}
	}
	return images, nil
}

// PullImage pulls an image (blocking, 15m timeout) and verifies the JSON event stream has no errors.
func (c *Client) PullImage(image string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	return c.PullImageStream(ctx, image, nil)
}

// PullImageStream pulls an image while decoding events incrementally (low memory) and emitting throttled progress.
func (c *Client) PullImageStream(ctx context.Context, image string, onLine func(string)) error {
	if err := ValidateImageRef(image); err != nil {
		return err
	}
	pullCtx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	apiURL := "/images/create?fromImage=" + url.QueryEscape(image)
	req, err := http.NewRequestWithContext(pullCtx, "POST", "http://localhost/v1.43"+apiURL, nil)
	if err != nil {
		return err
	}
	resp, err := c.httpc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("pull failed (%d): %s", resp.StatusCode, strings.TrimSpace(string(errBody)))
	}

	dec := json.NewDecoder(resp.Body)
	lastState := map[string]string{}
	lastEmit := map[string]time.Time{}
	for {
		var evt struct {
			ID          string `json:"id"`
			Status      string `json:"status"`
			Progress    string `json:"progress"`
			Error       string `json:"error"`
			ErrorDetail struct {
				Message string `json:"message"`
			} `json:"errorDetail"`
		}
		if err := dec.Decode(&evt); err != nil {
			if err == io.EOF {
				break
			}
			return fmt.Errorf("pull stream error: %w", err)
		}
		if evt.Error != "" {
			return fmt.Errorf("pull error: %s", evt.Error)
		}
		if evt.ErrorDetail.Message != "" {
			return fmt.Errorf("pull error: %s", evt.ErrorDetail.Message)
		}
		if onLine != nil && evt.Status != "" {
			key := evt.ID
			now := time.Now()
			isNoisy := evt.Status == "Downloading" || evt.Status == "Extracting"
			if lastState[key] != evt.Status || (isNoisy && now.Sub(lastEmit[key]) >= 4*time.Second) {
				lastState[key] = evt.Status
				lastEmit[key] = now
				msg := evt.Status
				if evt.ID != "" {
					msg = evt.ID + ": " + msg
				}
				if isNoisy && evt.Progress != "" {
					msg += " " + strings.TrimSpace(evt.Progress)
				}
				onLine(msg)
			}
		}
	}
	log.Printf("[docker] Image pulled: %s", image)
	return nil
}

// ImageExists checks whether an image tag exists locally on the Docker daemon.
func (c *Client) ImageExists(image string) (bool, error) {
	resp, err := c.do("GET", "/images/"+url.PathEscape(image)+"/json", nil)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		return true, nil
	}
	if resp.StatusCode == http.StatusNotFound {
		return false, nil
	}
	errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
	return false, fmt.Errorf("inspect image %s (%d): %s", image, resp.StatusCode, strings.TrimSpace(string(errBody)))
}

func isLocalBuildTag(image string) bool {
	return strings.HasPrefix(strings.TrimSpace(image), "tp-")
}

func extractDockerStreamError(raw []byte) string {
	dec := json.NewDecoder(bytes.NewReader(raw))
	for {
		var evt struct {
			Error       string `json:"error"`
			ErrorDetail struct {
				Message string `json:"message"`
			} `json:"errorDetail"`
		}
		if err := dec.Decode(&evt); err != nil {
			break
		}
		if evt.Error != "" {
			return evt.Error
		}
		if evt.ErrorDetail.Message != "" {
			return evt.ErrorDetail.Message
		}
	}
	return ""
}

// RenameContainer renames a container (used for safe zero-downtime-style swap during redeploys).
func (c *Client) RenameContainer(id, newName string) error {
	resp, err := c.do("POST", "/containers/"+url.PathEscape(id)+"/rename?name="+url.QueryEscape(newName), nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return fmt.Errorf("rename failed (%d): %s", resp.StatusCode, strings.TrimSpace(string(errBody)))
	}
	return nil
}

// CloneRepo clones or downloads a git repository into AppsDir/<name> (works without git CLI on Android).
func (c *Client) CloneRepo(repoURL, branch, name string) (string, error) {
	return c.CloneRepoWithDockerfileStream(repoURL, branch, name, "Dockerfile", nil)
}

// CloneRepoStream fetches a repository into AppsDir/<name> and emits live progress lines.
func (c *Client) CloneRepoStream(repoURL, branch, name string, onLine func(string)) (string, error) {
	return c.CloneRepoWithDockerfileStream(repoURL, branch, name, "Dockerfile", onLine)
}

// CloneRepoWithDockerfileStream fetches a repo and validates that dockerfileRel exists inside it.
func (c *Client) CloneRepoWithDockerfileStream(repoURL, branch, name, dockerfileRel string, onLine func(string)) (string, error) {
	return c.CloneRepoWithDockerfileStreamContext(context.Background(), repoURL, branch, name, dockerfileRel, onLine)
}

// CloneRepoWithDockerfileStreamContext is the cancellable variant of CloneRepoWithDockerfileStream.
func (c *Client) CloneRepoWithDockerfileStreamContext(ctx context.Context, repoURL, branch, name, dockerfileRel string, onLine func(string)) (string, error) {
	if err := validate.ContainerName(name); err != nil {
		return "", fmt.Errorf("invalid app name: %w", err)
	}

	appsDir := config.Get().AppsDir
	_ = os.MkdirAll(appsDir, 0755)
	appDir := filepath.Join(appsDir, name)

	output, err := FetchRepoStreamContext(ctx, repoURL, branch, appDir, onLine)
	if err != nil {
		return output, err
	}

	dfRel := strings.TrimSpace(dockerfileRel)
	if dfRel == "" {
		dfRel = "Dockerfile"
	}
	dfClean := filepath.Clean(filepath.FromSlash(dfRel))
	if filepath.IsAbs(dfClean) || strings.HasPrefix(dfClean, "..") {
		return output, fmt.Errorf("invalid Dockerfile path %q", dockerfileRel)
	}

	dockerfilePath := filepath.Join(appDir, dfClean)
	if _, err := os.Stat(dockerfilePath); os.IsNotExist(err) {
		lowerPath := filepath.Join(appDir, strings.ToLower(dfClean))
		if _, err2 := os.Stat(lowerPath); os.IsNotExist(err2) {
			return output, fmt.Errorf("no Dockerfile found at %q in repository", dfRel)
		}
	}

	log.Printf("[docker] Repo fetch complete: %s (Dockerfile: %s)", appDir, dfRel)
	return output, nil
}

// DeployFromRepo clones a Git repo, builds a Docker image, and runs a container
func (c *Client) DeployFromRepo(repoURL, branch, name string, port, internalPort int, envVars []string) (string, string, error) {
	if err := validate.ContainerName(name); err != nil {
		return "", "", fmt.Errorf("invalid app name: %w", err)
	}

	appsDir := config.Get().AppsDir
	os.MkdirAll(appsDir, 0755)

	appDir := filepath.Join(appsDir, name)

	// Clean up any previous clone
	os.RemoveAll(appDir)

	// Step 1: Clone the repo
	log.Printf("[docker] Cloning %s (branch: %s) into %s", repoURL, branch, appDir)
	cloneArgs := []string{"clone", "--depth", "1"}
	if branch != "" {
		cloneArgs = append(cloneArgs, "--branch", branch)
	}
	cloneArgs = append(cloneArgs, "--", repoURL, appDir)

	cmd := exec.Command("git", cloneArgs...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", "", fmt.Errorf("git clone failed: %s — %w", string(out), err)
	}
	log.Printf("[docker] Clone complete: %s", appDir)

	// Step 2: Check for Dockerfile
	dockerfilePath := filepath.Join(appDir, "Dockerfile")
	if _, err := os.Stat(dockerfilePath); os.IsNotExist(err) {
		return "", "", fmt.Errorf("no Dockerfile found in repository root")
	}

	// Step 3: Build Docker image using docker CLI
	imageTag := "tp-" + name + ":latest"
	log.Printf("[docker] Building image: %s", imageTag)
	buildOutput, err := c.BuildImage(appDir, imageTag)
	if err != nil {
		return "", buildOutput, fmt.Errorf("docker build failed: %w", err)
	}
	log.Printf("[docker] Build complete: %s", imageTag)

	// Step 4: Create and start container
	// Use internalPort as the container port, port as the host port
	if internalPort == 0 {
		internalPort = port // If no internal port specified, use same as host port
	}
	hostPortStr := fmt.Sprintf("%d", port)
	containerPortStr := fmt.Sprintf("%d", internalPort)

	createReq := CreateContainerRequest{
		Name:  name,
		Image: imageTag,
		Ports: map[string]string{
			containerPortStr + "/tcp": hostPortStr,
		},
		Env:           envVars,
		RestartPolicy: "unless-stopped",
	}

	containerID, err := c.CreateContainer(createReq)
	if err != nil {
		return "", buildOutput, fmt.Errorf("container creation failed: %w", err)
	}

	log.Printf("[docker] Deployed: %s → container %s (host:%d → container:%d)", name, containerID, port, internalPort)
	return containerID, buildOutput, nil
}

// BuildOptions configures Docker Engine HTTP /build requests (monorepo subdir, Dockerfile path, build args).
type BuildOptions struct {
	DockerfilePath string
	ContextSubdir  string
	BuildArgs      map[string]string
	LowRAM         bool
}

const lowRAMHostThresholdBytes uint64 = 2684354560 // 2.5 GiB

// HostIsLowRAM returns true on constrained devices (<= 2.5 GiB RAM) where parallel compilers can OOM.
func HostIsLowRAM() bool {
	if vm, err := mem.VirtualMemory(); err == nil && vm.Total > 0 {
		return vm.Total <= lowRAMHostThresholdBytes
	}
	return false
}

const lowRAMRunPrefix = `export GOGC=50 GOMAXPROCS=2 GOMEMLIMIT=1400MiB GOFLAGS="${GOFLAGS:+$GOFLAGS }-p=1" NODE_OPTIONS="${NODE_OPTIONS:---max-old-space-size=1280}" CARGO_BUILD_JOBS=2 MAKEFLAGS="-j2"; `

func isHeavyCompileRun(cmd string) bool {
	low := strings.ToLower(cmd)
	for _, tok := range []string{
		"go build", "go install", "go test",
		"npm run build", "pnpm build", "pnpm run build", "yarn build", "yarn run build",
		"vite build", "next build", "nuxt build", "astro build", "tsc ", "tsc\n",
		"cargo build", "cargo install", "rustc ",
		"composer install", "composer update",
		"cmake ", "ninja", "make ", "gcc ", "g++ ", "clang ",
	} {
		if strings.Contains(low, tok) {
			return true
		}
	}
	return false
}

// injectLowRAMRunEnv rewrites shell-form compile RUN instructions in memory (zero extra layers,
// preserves earlier download/COPY cache layers, never modifies the repo on disk).
func injectLowRAMRunEnv(src []byte) ([]byte, int) {
	norm := strings.ReplaceAll(string(src), "\r\n", "\n")
	lines := strings.Split(norm, "\n")
	injected := 0
	for i := 0; i < len(lines); i++ {
		trim := strings.TrimSpace(lines[i])
		if len(trim) < 4 || !strings.EqualFold(trim[:3], "RUN") || (trim[3] != ' ' && trim[3] != '\t') {
			continue
		}
		// Skip JSON exec-form RUN ["..."] and heredoc RUN <<EOF blocks.
		afterRun := strings.TrimSpace(trim[3:])
		if strings.HasPrefix(afterRun, "[") || strings.HasPrefix(afterRun, "<<") {
			continue
		}
		// Collect full continued command to detect heavy compiles accurately.
		var full strings.Builder
		full.WriteString(afterRun)
		j := i
		for strings.HasSuffix(strings.TrimRight(lines[j], " \t"), "\\") && j+1 < len(lines) {
			j++
			full.WriteByte(' ')
			full.WriteString(strings.TrimSpace(lines[j]))
		}
		if isHeavyCompileRun(full.String()) && !strings.Contains(full.String(), "GOMEMLIMIT=") {
			leadWS := lines[i][:len(lines[i])-len(strings.TrimLeft(lines[i], " \t"))]
			lines[i] = leadWS + "RUN " + lowRAMRunPrefix + afterRun
			injected++
		}
		i = j
	}
	return []byte(strings.Join(lines, "\n")), injected
}

// BuildImage builds a Docker image by streaming a tar archive to the Engine HTTP API (no docker CLI required).
func (c *Client) BuildImage(contextDir, tag string) (string, error) {
	return c.BuildImageWithOptionsStream(contextDir, tag, BuildOptions{}, nil)
}

// BuildImageStream builds a Docker image via HTTP API and emits every log line live via onLine.
func (c *Client) BuildImageStream(contextDir, tag string, onLine func(string)) (string, error) {
	return c.BuildImageWithOptionsStream(contextDir, tag, BuildOptions{}, onLine)
}

// BuildImageWithOptionsStream supports custom Dockerfile path, monorepo build context subdir, and ARG build args.
func (c *Client) BuildImageWithOptionsStream(repoDir, tag string, opts BuildOptions, onLine func(string)) (string, error) {
	return c.BuildImageWithOptionsStreamContext(context.Background(), repoDir, tag, opts, onLine)
}

type dockerIgnoreRule struct {
	pattern string
	negate  bool
}

func cleanDockerIgnorePattern(raw string) string {
	line := filepath.ToSlash(strings.TrimSpace(raw))
	line = strings.TrimPrefix(line, "./")
	line = strings.TrimPrefix(line, "/")
	line = strings.TrimSuffix(line, "/")
	if line == "" || line == "." {
		return ""
	}
	cleaned := path.Clean(line)
	if cleaned == "" || cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return ""
	}
	return cleaned
}

func loadDockerIgnore(contextDir string) []dockerIgnoreRule {
	data, err := os.ReadFile(filepath.Join(contextDir, ".dockerignore"))
	if err != nil {
		return nil
	}
	var rules []dockerIgnoreRule
	for _, raw := range strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		neg := false
		if strings.HasPrefix(line, "!") {
			neg = true
			line = strings.TrimSpace(strings.TrimPrefix(line, "!"))
		}
		pat := cleanDockerIgnorePattern(line)
		if pat == "" {
			continue
		}
		rules = append(rules, dockerIgnoreRule{pattern: pat, negate: neg})
	}
	return rules
}

func matchDockerIgnore(relSlash string, rules []dockerIgnoreRule) bool {
	if relSlash == ".git" || strings.HasPrefix(relSlash, ".git/") {
		return true
	}
	ignored := false
	for _, r := range rules {
		if matchDockerIgnorePattern(relSlash, r.pattern) {
			ignored = !r.negate
		}
	}
	return ignored
}

// canSkipDockerIgnoreDir returns true only if the directory is ignored AND no later negation rule
// could possibly re-include a descendant path inside it.
func canSkipDockerIgnoreDir(relSlash string, rules []dockerIgnoreRule) bool {
	if relSlash == ".git" || strings.HasPrefix(relSlash, ".git/") {
		return true
	}
	ignored := false
	lastIgnoreIdx := -1
	for i, r := range rules {
		if matchDockerIgnorePattern(relSlash, r.pattern) {
			ignored = !r.negate
			if ignored {
				lastIgnoreIdx = i
			}
		}
	}
	if !ignored {
		return false
	}
	dirPrefix := relSlash + "/"
	for i := lastIgnoreIdx + 1; i < len(rules); i++ {
		if !rules[i].negate {
			continue
		}
		p := rules[i].pattern
		if strings.HasPrefix(p, "**/") || strings.HasPrefix(p, dirPrefix) || p == relSlash {
			return false
		}
		if strings.ContainsAny(p, "*?[") {
			return false
		}
	}
	return true
}

// matchDockerIgnorePattern implements root-anchored Docker .dockerignore semantics
// (matching Moby patternmatcher: "dist/" ignores "./dist" and "./dist/...", NOT "internal/music/web/dist/").
func matchDockerIgnorePattern(relSlash, pattern string) bool {
	pSegs := strings.Split(strings.Trim(pattern, "/"), "/")
	rSegs := strings.Split(strings.Trim(relSlash, "/"), "/")
	return matchDockerSegs(rSegs, pSegs)
}

// matchDockerSegs checks whether pattern segments match relSlash segments or any parent directory prefix.
func matchDockerSegs(rSegs, pSegs []string) bool {
	if len(pSegs) == 0 {
		return true
	}
	if pSegs[0] == "**" {
		if matchDockerSegs(rSegs, pSegs[1:]) {
			return true
		}
		if len(rSegs) > 0 {
			return matchDockerSegs(rSegs[1:], pSegs)
		}
		return false
	}
	if len(rSegs) == 0 {
		return false
	}
	ok, err := path.Match(pSegs[0], rSegs[0])
	if err != nil || !ok {
		return false
	}
	return matchDockerSegs(rSegs[1:], pSegs[1:])
}

// BuildImageWithOptionsStreamContext supports cancellation, .dockerignore filtering, and Dockerfile path traversal checks.
func (c *Client) BuildImageWithOptionsStreamContext(ctx context.Context, repoDir, tag string, opts BuildOptions, onLine func(string)) (string, error) {
	contextDir := filepath.Clean(repoDir)
	if sub := strings.TrimSpace(opts.ContextSubdir); sub != "" && sub != "." {
		subClean := filepath.Clean(filepath.FromSlash(sub))
		if filepath.IsAbs(subClean) || strings.HasPrefix(subClean, "..") {
			return "", fmt.Errorf("invalid build context subdir %q", sub)
		}
		contextDir = filepath.Join(contextDir, subClean)
	}
	if info, err := os.Stat(contextDir); err != nil || !info.IsDir() {
		return "", fmt.Errorf("build context directory not found: %s", opts.ContextSubdir)
	}

	q := url.Values{}
	q.Set("t", tag)
	q.Set("rm", "1")
	q.Set("forcerm", "1")
	dfKeep := "Dockerfile"
	if df := strings.TrimSpace(opts.DockerfilePath); df != "" && df != "Dockerfile" {
		dfClean := filepath.Clean(filepath.FromSlash(df))
		if filepath.IsAbs(dfClean) || strings.HasPrefix(dfClean, "..") {
			return "", fmt.Errorf("invalid Dockerfile path %q", df)
		}
		dfSlash := filepath.ToSlash(dfClean)
		if sub := strings.Trim(filepath.ToSlash(filepath.Clean(filepath.FromSlash(opts.ContextSubdir))), "./"); sub != "" {
			if strings.HasPrefix(dfSlash, sub+"/") {
				dfSlash = strings.TrimPrefix(dfSlash, sub+"/")
			}
		}
		if strings.HasPrefix(dfSlash, "..") || strings.HasPrefix(dfSlash, "/") {
			return "", fmt.Errorf("invalid Dockerfile path %q", df)
		}
		dfKeep = dfSlash
		q.Set("dockerfile", dfSlash)
	}
	if len(opts.BuildArgs) > 0 {
		if ba, err := json.Marshal(opts.BuildArgs); err == nil {
			q.Set("buildargs", string(ba))
		}
	}

	ignoreRules := loadDockerIgnore(contextDir)
	pr, pw := io.Pipe()
	defer pr.Close()
	tarErrCh := make(chan error, 1)
	go func() {
		tw := tar.NewWriter(pw)
		walkErr := filepath.WalkDir(contextDir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if cerr := ctx.Err(); cerr != nil {
				return cerr
			}
			rel, err := filepath.Rel(contextDir, path)
			if err != nil {
				return err
			}
			if rel == "." {
				return nil
			}
			relSlash := filepath.ToSlash(rel)
			if d.Name() == ".git" && d.IsDir() {
				return filepath.SkipDir
			}
			if relSlash != dfKeep && relSlash != ".dockerignore" && matchDockerIgnore(relSlash, ignoreRules) {
				if d.IsDir() {
					if canSkipDockerIgnoreDir(relSlash, ignoreRules) {
						return filepath.SkipDir
					}
					return nil
				}
				return nil
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			var linkTarget string
			if info.Mode()&os.ModeSymlink != 0 {
				linkTarget, _ = os.Readlink(path)
			}
			hdr, err := tar.FileInfoHeader(info, linkTarget)
			if err != nil {
				return err
			}
			hdr.Name = relSlash
			if !d.IsDir() && info.Mode().IsRegular() {
				if opts.LowRAM && relSlash == dfKeep {
					rawDF, err := os.ReadFile(path)
					if err != nil {
						return err
					}
					patched, count := injectLowRAMRunEnv(rawDF)
					if count > 0 && onLine != nil {
						onLine(fmt.Sprintf("→ Low-RAM Build Mode: tuned %d compile RUN step(s) (GOGC=50, GOMAXPROCS=2, GOMEMLIMIT=1400MiB, GOFLAGS=-p=1, NODE=1280MB)", count))
					}
					hdr.Size = int64(len(patched))
					if err := tw.WriteHeader(hdr); err != nil {
						return err
					}
					_, copyErr := tw.Write(patched)
					return copyErr
				}
				f, err := os.Open(path)
				if err != nil {
					return err
				}
				if err := tw.WriteHeader(hdr); err != nil {
					_ = f.Close()
					return err
				}
				_, copyErr := io.Copy(tw, f)
				_ = f.Close()
				return copyErr
			}
			return tw.WriteHeader(hdr)
		})
		_ = tw.Close()
		_ = pw.CloseWithError(walkErr)
		tarErrCh <- walkErr
	}()

	buildCtx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(buildCtx, "POST", "http://localhost/v1.43/build?"+q.Encode(), pr)
	if err != nil {
		_ = pr.Close()
		<-tarErrCh
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-tar")
	resp, err := c.httpc.Do(req)
	if err != nil {
		_ = pr.Close()
		<-tarErrCh
		return "", fmt.Errorf("build request failed: %w", err)
	}
	defer resp.Body.Close()

	var logBuf strings.Builder
	dec := json.NewDecoder(resp.Body)
	var streamErr string
	var decodeErr error
	lastStatusEmit := map[string]time.Time{}
	buildStart := time.Now()
	var lastActivity atomic.Int64
	lastActivity.Store(buildStart.Unix())
	stopBeat := make(chan struct{})
	defer close(stopBeat)
	if onLine != nil {
		go func() {
			tk := time.NewTicker(15 * time.Second)
			defer tk.Stop()
			for {
				select {
				case <-stopBeat:
					return
				case <-buildCtx.Done():
					return
				case <-tk.C:
					now := time.Now()
					if now.Unix()-lastActivity.Load() >= 15 {
						elapsed := int(now.Sub(buildStart).Seconds())
						onLine(fmt.Sprintf("… still building / committing layer (%dm%02ds elapsed)", elapsed/60, elapsed%60))
						lastActivity.Store(now.Unix())
					}
				}
			}
		}()
	}
	for {
		var evt struct {
			Stream      string `json:"stream"`
			Status      string `json:"status"`
			Progress    string `json:"progress"`
			ID          string `json:"id"`
			Error       string `json:"error"`
			ErrorDetail struct {
				Message string `json:"message"`
			} `json:"errorDetail"`
		}
		if err := dec.Decode(&evt); err != nil {
			if err != io.EOF {
				decodeErr = err
			}
			break
		}
		lastActivity.Store(time.Now().Unix())
		if evt.Stream != "" {
			logBuf.WriteString(evt.Stream)
			if onLine != nil {
				for _, ln := range strings.Split(strings.TrimRight(evt.Stream, "\r\n"), "\n") {
					if ln != "" {
						onLine(ln)
					}
				}
			}
		} else if evt.Status != "" {
			key := evt.ID + ":" + evt.Status
			now := time.Now()
			isNoisy := evt.Status == "Downloading" || evt.Status == "Extracting" || evt.Status == "Pushing"
			last, seen := lastStatusEmit[key]
			shouldEmit := (!isNoisy && !seen) || (isNoisy && (!seen || now.Sub(last) >= 3*time.Second))
			if shouldEmit {
				lastStatusEmit[key] = now
				line := evt.Status
				if evt.ID != "" {
					line = evt.ID + ": " + evt.Status
				}
				if isNoisy && strings.TrimSpace(evt.Progress) != "" {
					line += " " + strings.TrimSpace(evt.Progress)
				}
				if onLine != nil {
					onLine(line)
				}
			}
		}
		if evt.Error != "" {
			streamErr = evt.Error
		} else if evt.ErrorDetail.Message != "" {
			streamErr = evt.ErrorDetail.Message
		}
	}
	if tarErr := <-tarErrCh; tarErr != nil {
		return logBuf.String(), fmt.Errorf("archive build context: %w", tarErr)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return logBuf.String(), fmt.Errorf("build failed (HTTP %d): %s", resp.StatusCode, streamErr)
	}
	if streamErr != "" {
		if strings.Contains(streamErr, "non-zero code: 137") {
			streamErr += " (SIGKILL / killed by OOM killer or memory limit — disable Android LMK, check dmesg, or free RAM/swap)"
		}
		return logBuf.String(), fmt.Errorf("build error: %s", streamErr)
	}
	if decodeErr != nil {
		return logBuf.String(), fmt.Errorf("build stream interrupted: %w", decodeErr)
	}
	if exists, err := c.ImageExists(tag); err != nil {
		return logBuf.String(), fmt.Errorf("verify built image %s: %w", tag, err)
	} else if !exists {
		return logBuf.String(), fmt.Errorf("build finished without producing image %s", tag)
	}
	return logBuf.String(), nil
}

// --- Internal helpers ---

func (c *Client) do(method, path string, body io.Reader) (*http.Response, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	req, err := http.NewRequestWithContext(ctx, method, "http://localhost/v1.43"+path, body)
	if err != nil {
		cancel()
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.httpc.Do(req)
	if err != nil {
		cancel()
		return nil, err
	}
	resp.Body = &cancelOnCloseBody{ReadCloser: resp.Body, cancel: cancel}
	return resp, nil
}

type cancelOnCloseBody struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (b *cancelOnCloseBody) Close() error {
	err := b.ReadCloser.Close()
	b.cancel()
	return err
}

func (c *Client) doJSON(method, path string, data interface{}) (*http.Response, error) {
	b, err := json.Marshal(data)
	if err != nil {
		return nil, err
	}
	return c.do(method, path, strings.NewReader(string(b)))
}
