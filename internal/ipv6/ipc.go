package ipv6

import (
	"bufio"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"time"

	"github.com/Muhammedhashirm009/portix/internal/wan"
)

const (
	DefaultStatusFile = "/run/portix-network-status.json"
	DefaultSocketPath = "/run/portix-network.sock"
)

// LocalSnapshot combines non-secret IPv6 + Cellular/SIM WAN status for the on-device HUD.
type LocalSnapshot struct {
	UpdatedAt string             `json:"updated_at"`
	IPv6      Status             `json:"ipv6"`
	WAN       wan.CellularStatus `json:"wan"`
}

type ipcRequest struct {
	Action string `json:"action"` // probe | enable_all | revert | refresh
}

type ipcResponse struct {
	OK       bool          `json:"ok"`
	Error    string        `json:"error,omitempty"`
	Snapshot LocalSnapshot `json:"snapshot"`
}

// Snapshot returns the current combined non-secret IPv6 + WAN snapshot.
func (m *Manager) Snapshot() LocalSnapshot {
	return LocalSnapshot{
		UpdatedAt: time.Now().Format("2006-01-02 15:04:05"),
		IPv6:      m.GetStatus(),
		WAN:       wan.ProbeCellular(),
	}
}

// WriteStatusFile atomically writes /run/portix-network-status.json for zero-fork HUD reads.
func (m *Manager) WriteStatusFile() error {
	if m.statusFilePath == "" {
		return nil
	}
	snap := m.Snapshot()
	data, err := json.Marshal(snap)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(m.statusFilePath), 0755); err != nil {
		return err
	}
	tmp := m.statusFilePath + ".tmp"
	if err := os.WriteFile(tmp, data, 0644); err != nil {
		return err
	}
	return os.Rename(tmp, m.statusFilePath)
}

// StartIPCServer starts a root-only (0600) Unix socket so portixos-ui can trigger IPv6 actions locally without JWTs.
func (m *Manager) StartIPCServer() {
	if m.ipcSocketPath == "" {
		return
	}
	_ = os.MkdirAll(filepath.Dir(m.ipcSocketPath), 0755)
	_ = os.Remove(m.ipcSocketPath)
	ln, err := net.Listen("unix", m.ipcSocketPath)
	if err != nil {
		log.Printf("[ipv6] local IPC socket disabled (%s): %v", m.ipcSocketPath, err)
		return
	}
	_ = os.Chmod(m.ipcSocketPath, 0600)

	m.mu.Lock()
	m.ipcListener = ln
	m.mu.Unlock()

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go m.handleIPCConn(conn)
		}
	}()
}

func (m *Manager) stopIPCServer() {
	m.mu.Lock()
	ln := m.ipcListener
	m.ipcListener = nil
	sock := m.ipcSocketPath
	m.mu.Unlock()
	if ln != nil {
		_ = ln.Close()
	}
	if sock != "" {
		_ = os.Remove(sock)
	}
}

func (m *Manager) handleIPCConn(conn net.Conn) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(45 * time.Second))

	line, err := bufio.NewReader(conn).ReadBytes('\n')
	if err != nil && len(line) == 0 {
		return
	}
	var req ipcRequest
	if err := json.Unmarshal(line, &req); err != nil {
		_ = json.NewEncoder(conn).Encode(ipcResponse{OK: false, Error: "invalid request"})
		return
	}

	var opErr error
	switch req.Action {
	case "probe":
		_, opErr = m.ProbeInbound()
	case "enable_all":
		st := m.GetStatus()
		var domains []string
		for _, h := range st.Hostnames {
			if h.Eligible {
				domains = append(domains, h.Domain)
			}
		}
		if len(domains) == 0 {
			opErr = fmt.Errorf("no eligible app hostnames found")
		} else {
			_, opErr = m.Configure(true, domains)
		}
	case "revert":
		_, opErr = m.RevertAll("Reverted to tunnel via J5 touchscreen")
	case "refresh", "":
	default:
		opErr = fmt.Errorf("unknown action: %s", req.Action)
	}

	_ = m.WriteStatusFile()
	log.Printf("[ipv6-ipc] action=%s ok=%v err=%v", req.Action, opErr == nil, opErr)
	resp := ipcResponse{OK: opErr == nil, Snapshot: m.Snapshot()}
	if opErr != nil {
		resp.Error = opErr.Error()
	}
	_ = json.NewEncoder(conn).Encode(resp)
}
