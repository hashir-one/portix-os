package netos

import (
	"context"
	"encoding/json"
	"net/url"
	"os/exec"
	"strings"
	"time"
)

type RemoteAccessStatus struct {
	WarpCIDR         string   `json:"warp_cidr"`
	TunnelConnected  bool     `json:"tunnel_connected"`
	TailscaleFound   bool     `json:"tailscale_found"`
	TailscaleRunning bool     `json:"tailscale_running"`
	TailscaleIP      string   `json:"tailscale_ip"`
	TailscaleAuthURL string   `json:"tailscale_auth_url"`
	TailscaleDNSName string   `json:"tailscale_dns_name"`
	TailscaleSubnets []string `json:"tailscale_subnets"`
	CGNATNote        string   `json:"cgnat_note"`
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
		st.TailscaleSubnets = []string{lanSubnet}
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
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		out, err := exec.CommandContext(ctx, "tailscale", "status", "--json").Output()
		cancel()
		if err == nil {
			var doc struct {
				BackendState string `json:"BackendState"`
				AuthURL      string `json:"AuthURL"`
				Self         struct {
					DNSName      string   `json:"DNSName"`
					TailscaleIPs []string `json:"TailscaleIPs"`
				} `json:"Self"`
				Peer map[string]struct {
					PrimaryRoutes []string `json:"PrimaryRoutes"`
				} `json:"Peer"`
			}
			if json.Unmarshal(out, &doc) == nil {
				st.TailscaleRunning = strings.EqualFold(doc.BackendState, "Running")
				if u, uerr := url.Parse(doc.AuthURL); uerr == nil && u.Scheme == "https" {
					st.TailscaleAuthURL = doc.AuthURL
				}
				st.TailscaleDNSName = strings.TrimSuffix(doc.Self.DNSName, ".")
				if len(doc.Self.TailscaleIPs) > 0 {
					st.TailscaleIP = doc.Self.TailscaleIPs[0]
				}
				seen := map[string]bool{}
				for _, peer := range doc.Peer {
					for _, rt := range peer.PrimaryRoutes {
						if rt != "" && !seen[rt] {
							seen[rt] = true
							st.TailscaleSubnets = append(st.TailscaleSubnets, rt)
						}
					}
				}
			}
		}
		// Also include locally advertised subnet routes from `tailscale debug prefs` if present.
		pctx, pcancel := context.WithTimeout(context.Background(), 3*time.Second)
		pout, perr := exec.CommandContext(pctx, "tailscale", "debug", "prefs").Output()
		pcancel()
		if perr == nil {
			var prefs struct {
				AdvertiseRoutes []string `json:"AdvertiseRoutes"`
			}
			if json.Unmarshal(pout, &prefs) == nil {
				for _, rt := range prefs.AdvertiseRoutes {
					if rt != "" {
						dup := false
						for _, cur := range st.TailscaleSubnets {
							if cur == rt {
								dup = true
								break
							}
						}
						if !dup {
							st.TailscaleSubnets = append(st.TailscaleSubnets, rt)
						}
					}
				}
			}
		}
	}
	return st
}
