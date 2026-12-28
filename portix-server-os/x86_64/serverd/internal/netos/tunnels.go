package netos

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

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
	var body struct {
		Status           int `json:"status"`
		ReadyConnections int `json:"readyConnections"`
	}
	if json.NewDecoder(resp.Body).Decode(&body) == nil {
		return resp.StatusCode == 200 && body.ReadyConnections > 0, body.ReadyConnections
	}
	return resp.StatusCode == 200, 0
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
		if out, vErr := exec.Command("cloudflared", "--version").Output(); vErr == nil {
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
			Protocol:    "QUIC",
			Status:      "unconfigured",
		}
		if info, err := os.Stat(tunnelEnvPath(d.ID)); err == nil && info.Size() > 16 {
			ti.Configured = true
		}
		if exec.Command("systemctl", "is-active", "--quiet", d.Unit).Run() == nil {
			ti.Active = true
			ti.Configured = true
			ready, conns := probeCloudflaredReady(d.Metrics)
			ti.Ready = ready
			ti.ReadyConnections = conns
			if ready {
				ti.Status = "connected"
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
		// Skip optional tunnels if they aren't enabled yet so unconfigured servers still read healthy
		if (s.Name == "portix-panel-tunnel" || s.Name == "portix-apps-tunnel") && !s.Enabled && !s.Active {
			continue
		}
		total++
		if s.Active {
			healthy++
		}
	}
	label := "HEALTHY"
	if healthy == 0 && total > 0 {
		label = "OFFLINE"
	} else if healthy < total {
		label = "DEGRADED"
	}
	return HealthSummary{Healthy: healthy, Total: total, Label: fmt.Sprintf("%d/%d %s", healthy, total, label)}
}

// SaveTunnelToken persists a Cloudflare Tunnel token into a root-only 0600 env file
// and installs/restarts the corresponding systemd unit without putting the secret in argv.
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
	if len(token) < 20 {
		return fmt.Errorf("invalid tunnel token")
	}
	if demo {
		return nil
	}
	_ = os.MkdirAll("/etc/portix", 0750)
	envContent := fmt.Sprintf("TUNNEL_TOKEN=%s\n", token)
	if err := os.WriteFile(tunnelEnvPath(id), []byte(envContent), 0600); err != nil {
		return err
	}
	if d := strings.TrimSpace(domain); d != "" {
		_ = os.WriteFile(tunnelMetaPath(id), []byte(d+"\n"), 0644)
	}
	unitFile := fmt.Sprintf(`[Unit]
Description=PortixOS Server Cloudflare %s
After=network-online.target portixosd.service
Wants=network-online.target

[Service]
Type=simple
EnvironmentFile=%s
ExecStart=/usr/local/bin/cloudflared tunnel --no-autoupdate --metrics 127.0.0.1:%d run
Restart=always
RestartSec=4

[Install]
WantedBy=multi-user.target
`, id, tunnelEnvPath(id), port)
	if err := os.WriteFile(filepath.Join("/etc/systemd/system", unit+".service"), []byte(unitFile), 0644); err != nil {
		return err
	}
	_ = exec.Command("systemctl", "daemon-reload").Run()
	_ = exec.Command("systemctl", "enable", unit+".service").Run()
	out, err := exec.Command("systemctl", "restart", unit+".service").CombinedOutput()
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
	return ControlService(unit, action, demo)
}
