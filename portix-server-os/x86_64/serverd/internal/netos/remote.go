package netos

import (
	"encoding/json"
	"os/exec"
	"strings"
)

type RemoteAccessStatus struct {
	WarpCIDR          string   `json:"warp_cidr"`
	TunnelConnected   bool     `json:"tunnel_connected"`
	TailscaleFound    bool     `json:"tailscale_found"`
	TailscaleRunning  bool     `json:"tailscale_running"`
	TailscaleIP       string   `json:"tailscale_ip"`
	TailscaleAuthURL  string   `json:"tailscale_auth_url"`
	TailscaleDNSName  string   `json:"tailscale_dns_name"`
	TailscaleSubnets  []string `json:"tailscale_subnets"`
	CGNATNote         string   `json:"cgnat_note"`
}

func GetRemoteAccessStatus(lanSubnet string, demo bool) RemoteAccessStatus {
	if lanSubnet == "" {
		lanSubnet = "192.168.1.0/24"
	}
	st := RemoteAccessStatus{
		WarpCIDR:         lanSubnet,
		TailscaleSubnets: []string{},
		CGNATNote:        "Plain inbound UDP WireGuard requires a public IP/port-forward. Use Cloudflare WARP Private CIDR or Tailscale Mesh to reach your entire LAN with zero public IP.",
	}
	if demo {
		st.TunnelConnected = true
		st.TailscaleFound = true
		st.TailscaleRunning = false
		st.TailscaleAuthURL = "https://login.tailscale.com/a/demo-portix"
		return st
	}
	tunOv := GetTunnelOverview(false)
	for _, t := range tunOv.Tunnels {
		if t.Ready {
			st.TunnelConnected = true
			break
		}
	}
	if _, err := exec.LookPath("tailscale"); err == nil {
		st.TailscaleFound = true
		if out, err := exec.Command("tailscale", "status", "--json").Output(); err == nil {
			var doc struct {
				BackendState string `json:"BackendState"`
				AuthURL      string `json:"AuthURL"`
				Self         struct {
					DNSName      string   `json:"DNSName"`
					TailscaleIPs []string `json:"TailscaleIPs"`
				} `json:"Self"`
			}
			if json.Unmarshal(out, &doc) == nil {
				st.TailscaleRunning = strings.EqualFold(doc.BackendState, "Running")
				st.TailscaleAuthURL = doc.AuthURL
				st.TailscaleDNSName = strings.TrimSuffix(doc.Self.DNSName, ".")
				if len(doc.Self.TailscaleIPs) > 0 {
					st.TailscaleIP = doc.Self.TailscaleIPs[0]
				}
			}
		}
	}
	return st
}
