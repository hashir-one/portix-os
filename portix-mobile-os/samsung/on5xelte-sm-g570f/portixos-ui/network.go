package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"time"
)

const (
	networkStatusFile = "/run/portix-network-status.json"
	networkSocketPath = "/run/portix-network.sock"
)

type NetworkHostname struct {
	Domain     string `json:"domain"`
	AppType    string `json:"app_type"`
	IsPanel    bool   `json:"is_panel"`
	Eligible   bool   `json:"eligible"`
	IPv6Direct bool   `json:"ipv6_direct"`
}

type NetworkIPv6Status struct {
	State          string            `json:"state"`
	Enabled        bool              `json:"enabled"`
	Interface      string            `json:"interface"`
	CurrentIPv6    string            `json:"current_ipv6"`
	Prefix         string            `json:"prefix"`
	LastIPv6       string            `json:"last_ipv6"`
	LastProbeAt    string            `json:"last_probe_at"`
	LastSyncAt     string            `json:"last_sync_at"`
	LastError      string            `json:"last_error"`
	HasOriginCert  bool              `json:"has_origin_cert"`
	CFConfigured   bool              `json:"cf_configured"`
	ZoneName       string            `json:"zone_name"`
	CFCIDRsCount   int               `json:"cf_cidrs_count"`
	ProbeLatencyMs int64             `json:"probe_latency_ms"`
	Hostnames      []NetworkHostname `json:"hostnames"`
	Rotations      []string          `json:"rotations"`
}

type NetworkWANConfig struct {
	Mode          string `json:"mode"`
	APN           string `json:"apn"`
	AuthType      string `json:"auth_type"`
	Username      string `json:"username"`
	SIMSlot       int    `json:"sim_slot"`
	PreferIPv6    bool   `json:"prefer_ipv6"`
	MTU           int    `json:"mtu"`
	Roaming       bool   `json:"roaming"`
	AutoReconnect bool   `json:"auto_reconnect"`
}

type NetworkWANStatus struct {
	Supported   bool             `json:"supported"`
	Backend     string           `json:"backend"`
	DeviceNodes []string         `json:"device_nodes"`
	Reason      string           `json:"reason"`
	Uplinks     []string         `json:"uplinks"`
	Config      NetworkWANConfig `json:"config"`
}

type NetworkSnapshot struct {
	UpdatedAt string            `json:"updated_at"`
	IPv6      NetworkIPv6Status `json:"ipv6"`
	WAN       NetworkWANStatus  `json:"wan"`
}

type networkIPCResp struct {
	OK       bool            `json:"ok"`
	Error    string          `json:"error"`
	Snapshot NetworkSnapshot `json:"snapshot"`
}

// ReadFastNetworkSnapshot reads /run/portix-network-status.json with zero forks,
// falling back to direct kernel detection if the panel has not written it yet.
func ReadFastNetworkSnapshot() NetworkSnapshot {
	if b, err := os.ReadFile(networkStatusFile); err == nil {
		var snap NetworkSnapshot
		if json.Unmarshal(b, &snap) == nil && snap.IPv6.State != "" {
			return snap
		}
	}
	v6 := ifaceGlobalIPv6("wlan0")
	state := "no_ipv6"
	if v6 != "" {
		state = "outbound_only"
	}
	_, enabledErr := os.Stat("/etc/portix/ipv6-direct.enabled")
	if enabledErr == nil {
		state = "active"
	}
	var nodes []string
	for _, pat := range []string{"/dev/cdc-wdm*", "/dev/umts*", "/dev/ttyUSB*", "/dev/wwan*"} {
		if m, err := filepath.Glob(pat); err == nil {
			nodes = append(nodes, m...)
		}
	}
	var uplinks []string
	for _, ifc := range []string{"wlan0", "eth0", "rndis0", "usb0"} {
		if ifaceIPv4(ifc) != "" || ifaceGlobalIPv6(ifc) != "" {
			uplinks = append(uplinks, ifc)
		}
	}
	reason := "No cellular modem userspace on this device (Wi-Fi / USB RNDIS mode)."
	if len(nodes) > 0 {
		reason = "Modem device nodes found, awaiting ModemManager userspace."
	}
	return NetworkSnapshot{
		IPv6: NetworkIPv6Status{
			State:       state,
			Enabled:     enabledErr == nil,
			Interface:   "wlan0",
			CurrentIPv6: v6,
		},
		WAN: NetworkWANStatus{
			Supported:   false,
			Backend:     "none",
			DeviceNodes: nodes,
			Reason:      reason,
			Uplinks:     uplinks,
			Config:      NetworkWANConfig{Mode: "wifi", AuthType: "none", SIMSlot: 1, PreferIPv6: true, AutoReconnect: true},
		},
	}
}

// RunNetworkIPC triggers probe | enable_all | revert | refresh on the panel's root-only Unix socket.
func RunNetworkIPC(action string) (NetworkSnapshot, error) {
	conn, err := net.DialTimeout("unix", networkSocketPath, 3*time.Second)
	if err != nil {
		return ReadFastNetworkSnapshot(), fmt.Errorf("panel IPC unavailable (ensure portix service is running)")
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(60 * time.Second))

	if _, err := fmt.Fprintf(conn, `{"action":%q}`+"\n", action); err != nil {
		return ReadFastNetworkSnapshot(), err
	}
	line, err := bufio.NewReader(conn).ReadBytes('\n')
	if err != nil {
		return ReadFastNetworkSnapshot(), err
	}
	var resp networkIPCResp
	if err := json.Unmarshal(line, &resp); err != nil {
		return ReadFastNetworkSnapshot(), err
	}
	if !resp.OK {
		return resp.Snapshot, fmt.Errorf("%s", resp.Error)
	}
	return resp.Snapshot, nil
}
