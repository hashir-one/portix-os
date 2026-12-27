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
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Muhammedhashirm009/portix/internal/config"
	"github.com/Muhammedhashirm009/portix/internal/validate"
)

// Container represents a Docker container
type Container struct {
	ID      string            `json:"id"`
	Name    string            `json:"name"`
	Image   string            `json:"image"`
	Status  string            `json:"status"`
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
}

// CreateContainerRequest holds container creation params
type CreateContainerRequest struct {
	Name         string            `json:"name"`
	Image        string            `json:"image"`
	Ports        map[string]string `json:"ports"`        // "8080/tcp" -> "8080"
	Env          []string          `json:"env"`           // ["KEY=VALUE"]
	Volumes      map[string]string `json:"volumes"`       // "/host/path" -> "/container/path"
	RestartPolicy string          `json:"restart_policy"` // "always", "unless-stopped", "on-failure", ""
	Command      []string          `json:"command"`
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
		ID      string   `json:"Id"`
		Names   []string `json:"Names"`
		Image   string   `json:"Image"`
		Status  string   `json:"Status"`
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
		containers[i] = Container{
			ID:      id,
			Name:    name,
			Image:   r.Image,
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

	// Host config
	hostConfig := map[string]interface{}{
		"PortBindings": portBindings,
	}

	// Volumes / Binds
	if len(req.Volumes) > 0 {
		binds := []string{}
		for hostPath, containerPath := range req.Volumes {
			binds = append(binds, hostPath+":"+containerPath)
		}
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
		if err := c.PullImage(req.Image); err != nil {
			return "", fmt.Errorf("auto-pull %s failed: %w", req.Image, err)
		}
		resp, err = c.doJSON("POST", apiURL, body)
		if err != nil {
			return "", fmt.Errorf("create container after pull: %w", err)
		}
	}
	defer resp.Body.Close()

	if resp.StatusCode != 201 {
		errBody, _ := io.ReadAll(resp.Body)
		return "", fmt.Errorf("create failed (%d): %s", resp.StatusCode, string(errBody))
	}

	var result struct {
		ID string `json:"Id"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return "", fmt.Errorf("failed to decode container creation response: %w", err)
	}
	containerID := result.ID

	// Start the container
	startResp, err := c.do("POST", "/containers/"+containerID+"/start", nil)
	if err != nil {
		return containerID, fmt.Errorf("start container: %w", err)
	}
	defer startResp.Body.Close()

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

// RemoveContainer removes a container (force stops first)
func (c *Client) RemoveContainer(id string, force bool) error {
	apiURL := "/containers/" + id + "?v=true"
	if force {
		apiURL += "&force=true"
	}
	resp, err := c.do("DELETE", apiURL, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 204 {
		errBody, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("remove failed (%d): %s", resp.StatusCode, string(errBody))
	}
	return nil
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
	apiURL := "/images/create?fromImage=" + url.QueryEscape(image)
	req, err := http.NewRequestWithContext(ctx, "POST", "http://localhost/v1.43"+apiURL, nil)
	if err != nil {
		return err
	}
	resp, err := c.httpc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("pull stream error: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("pull failed (%d): %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	if errMsg := extractDockerStreamError(body); errMsg != "" {
		return fmt.Errorf("pull error: %s", errMsg)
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
	if err := validate.ContainerName(name); err != nil {
		return "", fmt.Errorf("invalid app name: %w", err)
	}

	appsDir := config.Get().AppsDir
	_ = os.MkdirAll(appsDir, 0755)
	appDir := filepath.Join(appsDir, name)

	output, err := FetchRepoStream(repoURL, branch, appDir, onLine)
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

	pr, pw := io.Pipe()
	tarErrCh := make(chan error, 1)
	go func() {
		tw := tar.NewWriter(pw)
		walkErr := filepath.WalkDir(contextDir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(contextDir, path)
			if err != nil {
				return err
			}
			if rel == "." {
				return nil
			}
			if d.Name() == ".git" && d.IsDir() {
				return filepath.SkipDir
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
			hdr.Name = filepath.ToSlash(rel)
			if err := tw.WriteHeader(hdr); err != nil {
				return err
			}
			if !d.IsDir() && info.Mode().IsRegular() {
				f, err := os.Open(path)
				if err != nil {
					return err
				}
				_, copyErr := io.Copy(tw, f)
				_ = f.Close()
				return copyErr
			}
			return nil
		})
		_ = tw.Close()
		_ = pw.CloseWithError(walkErr)
		tarErrCh <- walkErr
	}()

	q := url.Values{}
	q.Set("t", tag)
	if df := strings.TrimSpace(opts.DockerfilePath); df != "" && df != "Dockerfile" {
		// If Dockerfile was specified relative to repo root while contextDir is a subdir, compute relative path cleanly.
		dfClean := filepath.ToSlash(filepath.Clean(filepath.FromSlash(df)))
		if sub := strings.Trim(filepath.ToSlash(filepath.Clean(filepath.FromSlash(opts.ContextSubdir))), "./"); sub != "" {
			if strings.HasPrefix(dfClean, sub+"/") {
				dfClean = strings.TrimPrefix(dfClean, sub+"/")
			}
		}
		q.Set("dockerfile", dfClean)
	}
	if len(opts.BuildArgs) > 0 {
		if ba, err := json.Marshal(opts.BuildArgs); err == nil {
			q.Set("buildargs", string(ba))
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "POST", "http://localhost/v1.43/build?"+q.Encode(), pr)
	if err != nil {
		_ = pr.Close()
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-tar")
	resp, err := c.httpc.Do(req)
	if err != nil {
		return "", fmt.Errorf("build request failed: %w", err)
	}
	defer resp.Body.Close()

	var logBuf strings.Builder
	dec := json.NewDecoder(resp.Body)
	var streamErr string
	var decodeErr error
	lastStatus := ""
	for {
		var evt struct {
			Stream      string `json:"stream"`
			Status      string `json:"status"`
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
		if evt.Stream != "" {
			logBuf.WriteString(evt.Stream)
			if onLine != nil {
				for _, ln := range strings.Split(strings.TrimRight(evt.Stream, "\r\n"), "\n") {
					if ln != "" {
						onLine(ln)
					}
				}
			}
		} else if evt.Status != "" && evt.Status != lastStatus {
			lastStatus = evt.Status
			line := evt.Status
			if evt.ID != "" {
				line = evt.ID + ": " + evt.Status
			}
			if onLine != nil {
				onLine(line)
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
