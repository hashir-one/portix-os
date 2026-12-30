package netos

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var safeTunnelTokenRe = regexp.MustCompile(`^[A-Za-z0-9._+/-]+={0,2}$`)

// TunnelInfo describes a managed Cloudflare Tunnel instance (zero secrets exposed).
type TunnelInfo struct {
	ID               string `json:"id"`       // panel | apps
	Name             string `json:"name"`     // Human label
	Unit             string `json:"unit"`     // systemd unit name
	Domain           string `json:"domain"`   // Optional display domain
	Configured       bool   `json:"configured"`
	Active           bool   `json:"active"`
	Ready            bool   `json:"ready"`
	ReadyConnections int    `json:"ready_connections"`
	MetricsPort      int    `json:"metrics_port"`
	Protocol         string `json:"protocol"`
	Status           string `json:"status"` // connected | connecting | stopped | unconfigured
}

// TunnelOverview bundles binary metadata + panel/apps tunnel states.
type TunnelOverview struct {
	Installed bool         `json:"installed"`
	Version   string       `json:"version"`
	Tunnels   []TunnelInfo `json:"tunnels"`
}

// HealthSummary mirrors the mobile OS HUD health counter (e.g. "9/10 HEALTHY").
type HealthSummary struct {
	Healthy int    `json:"healthy"`
	Total   int    `json:"total"`
	Label   string `json:"label"`
}

var tunnelDefs = []struct {
	ID      string
	Name    string
	Unit    string
	Metrics int
}{
	{ID: "panel", Name: "Panel Tunnel", Unit: "portix-panel-tunnel", Metrics: 20241},
	{ID: "apps", Name: "Apps Tunnel", Unit: "portix-apps-tunnel", Metrics: 20242},
}

func tunnelEnvPath(id string) string {
	return filepath.Join("/etc/portix", "tunnel-"+id+".env")
}

func tunnelMetaPath(id string) string {
	return filepath.Join("/etc/portix", "tunnel-"+id+".domain")
}

func probeCloudflaredReady(port int) (bool, int) {
	cli := &http.Client{Timeout: 800 * time.Millisecond}
	resp, err := cli.Get(fmt.Sprintf("http://127.0.0.1:%d/ready", port))
	if err != nil {
		return false, 0
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return false, 0
	}
	var body struct {
		Status           int `json:"status"`
		ReadyConnections int `json:"readyConnections"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 16*1024)).Decode(&body); err != nil {
		return false, 0
	}
	return body.Status == 200 && body.ReadyConnections > 0, body.ReadyConnections
}

func probeCloudflaredProtocol(port int) string {
	cli := &http.Client{Timeout: 700 * time.Millisecond}
	resp, err := cli.Get(fmt.Sprintf("http://127.0.0.1:%d/metrics", port))
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return ""
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return ""
	}
	quicCount, h2Count := 0.0, 0.0
	for _, ln := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(ln, "#") || !strings.Contains(ln, "cloudflared_tunnel_ha_connections") {
			continue
		}
		f := strings.Fields(ln)
		if len(f) < 2 {
			continue
		}
		val, verr := strconv.ParseFloat(f[len(f)-1], 64)
		if verr != nil {
			continue
		}
		if strings.Contains(ln, `protocol="quic"`) {
			quicCount += val
		} else if strings.Contains(ln, `protocol="http2"`) {
			h2Count += val
		}
	}
	switch {
	case quicCount > 0 && h2Count > 0:
		return "QUIC+HTTP2"
	case quicCount > 0:
		return "QUIC"
	case h2Count > 0:
		return "HTTP2"
	}
	// Fallback for cloudflared builds without protocol label on ha_connections
	s := string(raw)
	if strings.Contains(s, `protocol="quic"`) {
		return "QUIC"
	}
	if strings.Contains(s, `protocol="http2"`) {
		return "HTTP2"
	}
	return ""
}

// GetTunnelOverview collects live Cloudflare Tunnel status safely without leaking tokens.
func GetTunnelOverview(demo bool) TunnelOverview {
	if demo {
		return TunnelOverview{
			Installed: true,
			Version:   "cloudflared 2026.12.2",
			Tunnels: []TunnelInfo{
				{ID: "panel", Name: "Panel Tunnel", Unit: "portix-panel-tunnel", Domain: "portix.hashir.one", Configured: true, Active: true, Ready: true, ReadyConnections: 4, MetricsPort: 20241, Protocol: "QUIC", Status: "connected"},
				{ID: "apps", Name: "Apps Tunnel", Unit: "portix-apps-tunnel", Domain: "apps.hashir.one", Configured: true, Active: true, Ready: true, ReadyConnections: 4, MetricsPort: 20242, Protocol: "QUIC", Status: "connected"},
			},
		}
	}
	ov := TunnelOverview{Tunnels: []TunnelInfo{}}
	if path, err := exec.LookPath("cloudflared"); err == nil && path != "" {
		ov.Installed = true
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		out, vErr := exec.CommandContext(ctx, "cloudflared", "--version").Output()
		cancel()
		if vErr == nil {
			fields := strings.Fields(string(out))
			if len(fields) >= 3 {
				ov.Version = fields[0] + " " + fields[2]
			} else {
				ov.Version = strings.TrimSpace(string(out))
			}
		}
	}
	for _, d := range tunnelDefs {
		ti := TunnelInfo{
			ID:          d.ID,
			Name:        d.Name,
			Unit:        d.Unit,
			Domain:      readTrimFile(tunnelMetaPath(d.ID), ""),
			MetricsPort: d.Metrics,
			Protocol:    "",
			Status:      "unconfigured",
		}
		if info, err := os.Stat(tunnelEnvPath(d.ID)); err == nil && info.Size() >= 33 {
			ti.Configured = true
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		active := exec.CommandContext(ctx, "systemctl", "is-active", "--quiet", d.Unit).Run() == nil
		cancel()
		if active {
			ti.Active = true
			ti.Configured = true
			ready, conns := probeCloudflaredReady(d.Metrics)
			ti.Ready = ready
			ti.ReadyConnections = conns
			if ready {
				ti.Status = "connected"
				if p := probeCloudflaredProtocol(d.Metrics); p != "" {
					ti.Protocol = p
				}
			} else {
				ti.Status = "connecting"
			}
		} else if ti.Configured {
			ti.Status = "stopped"
		}
		ov.Tunnels = append(ov.Tunnels, ti)
	}
	return ov
}

// ComputeHealthSummary reports live active/total core stack services.
func ComputeHealthSummary(services []ServiceStatus) HealthSummary {
	total := 0
	healthy := 0
	for _, s := range services {
		if (s.Name == "portix-panel-tunnel" || s.Name == "portix-apps-tunnel") && !s.Enabled && !s.Active {
			continue
		}
		total++
		if s.Active {
			healthy++
		}
	}
	label := "HEALTHY"
	if total == 0 {
		label = "UNKNOWN"
	} else if healthy == 0 {
		label = "OFFLINE"
	} else if healthy < total {
		label = "DEGRADED"
	}
	return HealthSummary{Healthy: healthy, Total: total, Label: fmt.Sprintf("%d/%d %s", healthy, total, label)}
}

// SaveTunnelToken atomically persists a Cloudflare Tunnel token into a 0600/0640 env file
// and installs/restarts the corresponding systemd unit (running unprivileged as portix-cf when present).
func SaveTunnelToken(id, token, domain string, demo bool) error {
	var unit string
	var port int
	for _, d := range tunnelDefs {
		if d.ID == id {
			unit = d.Unit
			port = d.Metrics
			break
		}
	}
	if unit == "" {
		return fmt.Errorf("unknown tunnel id: %s", id)
	}
	token = strings.TrimSpace(token)
	if len(token) < 20 || len(token) > 4096 || !safeTunnelTokenRe.MatchString(token) || strings.Trim(token, "./_-+=") == "" {
		return fmt.Errorf("invalid tunnel token (must be base64/URL-safe token with no spaces or newlines)")
	}
	cleanDomain := strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(strings.ToLower(domain)), "https://"), "http://")
	cleanDomain = strings.TrimSuffix(cleanDomain, "/")
	if cleanDomain != "" && !IsSafeDomain(cleanDomain) {
		return fmt.Errorf("invalid tunnel domain")
	}
	if demo {
		return nil
	}
	cfBin, err := exec.LookPath("cloudflared")
	if err != nil || cfBin == "" || strings.ContainsAny(cfBin, " \t\r\n\"") {
		return fmt.Errorf("cloudflared binary is not installed")
	}
	_ = os.MkdirAll("/etc/portix", 0755)
	envPath := tunnelEnvPath(id)
	tmpEnv, err := os.CreateTemp("/etc/portix", ".tunnel-"+id+"-*.tmp")
	if err != nil {
		return err
	}
	tmpEnvPath := tmpEnv.Name()
	envContent := fmt.Sprintf("TUNNEL_TOKEN=%s\n", token)
	if _, err := tmpEnv.WriteString(envContent); err != nil {
		_ = tmpEnv.Close()
		_ = os.Remove(tmpEnvPath)
		return err
	}
	envPerm := os.FileMode(0600)
	userLine := ""
	if u, uerr := user.Lookup("portix-cf"); uerr == nil {
		uid, _ := strconv.Atoi(u.Uid)
		gid, _ := strconv.Atoi(u.Gid)
		_ = tmpEnv.Chown(0, gid)
		envPerm = 0640
		userLine = "User=portix-cf\nGroup=portix-cf\n"
		_ = uid
	}
	_ = tmpEnv.Chmod(envPerm)
	if err := tmpEnv.Close(); err != nil {
		_ = os.Remove(tmpEnvPath)
		return err
	}
	if err := os.Rename(tmpEnvPath, envPath); err != nil {
		_ = os.Remove(tmpEnvPath)
		return err
	}
	if cleanDomain != "" {
		_ = os.WriteFile(tunnelMetaPath(id), []byte(cleanDomain+"\n"), 0644)
	} else {
		_ = os.Remove(tunnelMetaPath(id))
	}
	execLine := fmt.Sprintf("%s tunnel --no-autoupdate --metrics 127.0.0.1:%d run", cfBin, port)
	if _, err := os.Stat("/usr/local/bin/portix-tunnel-run"); err == nil {
		execLine = fmt.Sprintf("/usr/local/bin/portix-tunnel-run %s 127.0.0.1:%d %s", id, port, cfBin)
	}
	unitFile := fmt.Sprintf(`[Unit]
Description=PortixOS Server Cloudflare %s
After=network-online.target portixosd.service chrony.service
Wants=network-online.target

[Service]
Type=simple
%sEnvironmentFile=%s
ExecStart=%s
Restart=always
RestartSec=6

[Install]
WantedBy=multi-user.target
`, id, userLine, envPath, execLine)
	if err := os.WriteFile(filepath.Join("/etc/systemd/system", unit+".service"), []byte(unitFile), 0644); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if out, err := exec.CommandContext(ctx, "systemctl", "daemon-reload").CombinedOutput(); err != nil {
		return fmt.Errorf("systemctl daemon-reload: %s", strings.TrimSpace(string(out)))
	}
	if out, err := exec.CommandContext(ctx, "systemctl", "enable", unit+".service").CombinedOutput(); err != nil {
		return fmt.Errorf("systemctl enable: %s", strings.TrimSpace(string(out)))
	}
	out, err := exec.CommandContext(ctx, "systemctl", "restart", unit+".service").CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s", strings.TrimSpace(string(out)))
	}
	return nil
}

// ControlTunnel starts, stops, or restarts a managed Cloudflare Tunnel unit.
func ControlTunnel(id, action string, demo bool) error {
	var unit string
	for _, d := range tunnelDefs {
		if d.ID == id {
			unit = d.Unit
			break
		}
	}
	if unit == "" {
		return fmt.Errorf("unknown tunnel id: %s", id)
	}
	if !demo && action == "start" {
		if info, err := os.Stat(tunnelEnvPath(id)); err != nil || info.Size() < 33 {
			return fmt.Errorf("tunnel %s is not configured yet — add a token first", id)
		}
	}
	return ControlService(unit, action, demo)
}
