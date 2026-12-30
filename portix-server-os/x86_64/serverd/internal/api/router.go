package api

import (
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/gorilla/websocket"
	"github.com/hashir-one/portix-os/portix-server-os/x86_64/serverd/internal/netos"
	"github.com/hashir-one/portix-os/portix-server-os/x86_64/serverd/internal/store"
)

//go:embed all:webdist
var embeddedUI embed.FS

type Server struct {
	st        *store.Store
	mon       *netos.Monitor
	inst      *netos.InstallerRunner
	auth      *Auth
	guard     *netos.RevertGuard
	applier   *netos.PolicyApplier
	watchdog  *netos.WANWatchdog
	demo      bool
	staticDir string
	upgrader  websocket.Upgrader
}

func NewServer(st *store.Store, mon *netos.Monitor, inst *netos.InstallerRunner, auth *Auth, demo bool, staticDir string) *Server {
	s := &Server{
		st:        st,
		mon:       mon,
		inst:      inst,
		auth:      auth,
		applier:   netos.NewPolicyApplier(),
		watchdog:  netos.NewWANWatchdog(demo),
		demo:      demo,
		staticDir: staticDir,
		upgrader: websocket.Upgrader{
			CheckOrigin: func(r *http.Request) bool { return true },
		},
	}
	s.guard = netos.NewRevertGuard(func(revID int64) {
		_ = s.st.RestoreRevision(revID)
		if b, err := s.st.ExportBundle(); err == nil {
			_, _ = s.applier.ApplyDiff(b, s.demo, true)
		}
		_ = s.st.ClearPending()
		_ = s.st.AddAudit("CONFIG", fmt.Sprintf("Auto-revert triggered after 60s — restored Revision #%d", revID))
	})
	return s
}

func (s *Server) SetEngines(ap *netos.PolicyApplier, wd *netos.WANWatchdog) {
	if ap != nil {
		s.applier = ap
	}
	if wd != nil {
		s.watchdog = wd
	}
}

func (s *Server) reapplyPolicyAsync() {
	go func() {
		if b, err := s.st.ExportBundle(); err == nil {
			_, _ = s.applier.ApplyDiff(b, s.demo, false)
		}
	}()
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	// Public health, read-only Tier-1 status summary & auth endpoints
	mux.HandleFunc("GET /api/health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "product": "PortixOS Server"})
	})
	mux.HandleFunc("GET /api/status/public", s.handlePublicStatus)
	mux.HandleFunc("GET /api/auth/status", s.handleAuthStatus)
	mux.HandleFunc("POST /api/auth/setup", s.handleAuthSetup)
	mux.HandleFunc("POST /api/auth/login", s.handleAuthLogin)
	mux.HandleFunc("POST /api/auth/logout", func(w http.ResponseWriter, r *http.Request) {
		s.auth.ClearSession(w)
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	})

	// Protected API wrapper (requires valid password session cookie on installed servers)
	wrap := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if _, ok := s.auth.IsAuthenticated(r); !ok {
				writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "authentication required"})
				return
			}
			h(w, r)
		}
	}
	// Live ISO wrapper (allows local installer wizard before OS installation; auth-required once installed)
	wrapLiveISO := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if _, ok := s.auth.IsAuthenticated(r); ok || s.auth.IsLiveISOLoopback(r) {
				h(w, r)
				return
			}
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "authentication required"})
		}
	}
	// First-run wrapper (allows local Setup Wizard Wi-Fi config strictly before admin password exists or on Live ISO)
	wrapFirstRun := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if _, ok := s.auth.IsAuthenticated(r); ok || s.auth.IsFirstRunLoopback(r) {
				h(w, r)
				return
			}
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "authentication required"})
		}
	}

	// Overview & Telemetry
	mux.HandleFunc("GET /api/overview", wrap(s.handleOverview))
	mux.HandleFunc("GET /api/interfaces", wrap(s.handleInterfaces))
	mux.HandleFunc("GET /ws/live", wrap(s.handleWSLive))

	// Gateway Mode, NIC Detection, Diff, Commit, Rollback & Safe Reset
	mux.HandleFunc("GET /api/config", wrap(s.handleGetConfig))
	mux.HandleFunc("PUT /api/config", wrap(s.handlePutConfig))
	mux.HandleFunc("GET /api/netctl/nics", wrap(s.handleListNICs))
	mux.HandleFunc("POST /api/netctl/probe-dhcp", wrap(s.handleProbeDHCP))
	mux.HandleFunc("POST /api/netctl/mode", wrap(s.handleSetMode))
	mux.HandleFunc("POST /api/netctl/confirm", wrap(s.handleConfirm))
	mux.HandleFunc("POST /api/netctl/safe-reset", wrap(s.handleSafeReset))
	mux.HandleFunc("GET /api/netctl/diff", wrap(s.handleDiff))
	mux.HandleFunc("POST /api/netctl/commit", wrap(s.handleCommit))
	mux.HandleFunc("GET /api/revisions", wrap(s.handleRevisions))
	mux.HandleFunc("POST /api/revisions/{id}/rollback", wrap(s.handleRollback))
	mux.HandleFunc("GET /api/backup/export", wrap(s.handleExportBackup))

	// Devices, Bandwidth Shaping, Quotas, Wake-on-LAN & Live Conntrack Flows
	mux.HandleFunc("GET /api/devices", wrap(s.handleListDevices))
	mux.HandleFunc("PUT /api/devices/{mac}", wrap(s.handleUpsertDevice))
	mux.HandleFunc("POST /api/devices/{mac}/pause", wrap(s.handlePauseDevice))
	mux.HandleFunc("POST /api/devices/{mac}/wol", wrap(s.handleWoL))
	mux.HandleFunc("GET /api/devices/{mac}/flows", wrap(s.handleClientFlows))
	mux.HandleFunc("POST /api/flows/kill", wrap(s.handleKillFlow))
	mux.HandleFunc("DELETE /api/devices/{mac}", wrap(s.handleDeleteDevice))

	// Guest Open Wi-Fi AP & Captive Portal Controls
	mux.HandleFunc("GET /api/guest", wrap(s.handleGetGuest))
	mux.HandleFunc("PUT /api/guest/config", wrap(s.handleSaveGuestConfig))
	mux.HandleFunc("POST /api/guest/{id}/{action}", wrap(s.handleGuestAction))

	// Firewall ACLs, VLANs, NAT, DNS Filtering & Adblock Manager
	mux.HandleFunc("GET /api/acl", wrap(s.handleListACL))
	mux.HandleFunc("POST /api/acl", wrap(s.handleSaveACL))
	mux.HandleFunc("PUT /api/acl/{id}", wrap(s.handleSaveACL))
	mux.HandleFunc("DELETE /api/acl/{id}", wrap(s.handleDeleteACL))

	mux.HandleFunc("GET /api/vlans", wrap(s.handleListVLANs))
	mux.HandleFunc("POST /api/vlans", wrap(s.handleSaveVLAN))
	mux.HandleFunc("DELETE /api/vlans/{id}", wrap(s.handleDeleteVLAN))

	mux.HandleFunc("GET /api/nat", wrap(s.handleListNAT))
	mux.HandleFunc("POST /api/nat", wrap(s.handleSaveNAT))
	mux.HandleFunc("DELETE /api/nat/{id}", wrap(s.handleDeleteNAT))

	mux.HandleFunc("GET /api/dns", wrap(s.handleListDNS))
	mux.HandleFunc("POST /api/dns", wrap(s.handleSaveDNS))
	mux.HandleFunc("DELETE /api/dns/{domain}", wrap(s.handleDeleteDNS))
	mux.HandleFunc("GET /api/adblock", wrap(s.handleGetAdblock))
	mux.HandleFunc("POST /api/adblock/update", wrap(s.handleUpdateAdblock))
	mux.HandleFunc("POST /api/adblock/pause", wrap(s.handlePauseAdblock))

	// WAN Watchdog, Alerts & Public-IP-less Remote Access
	mux.HandleFunc("GET /api/watchdog", wrap(s.handleWatchdog))
	mux.HandleFunc("GET /api/alerts", wrap(s.handleGetAlerts))
	mux.HandleFunc("PUT /api/alerts", wrap(s.handleSaveAlerts))
	mux.HandleFunc("POST /api/alerts/test", wrap(s.handleTestAlerts))
	mux.HandleFunc("GET /api/remote", wrap(s.handleRemoteAccess))

	// Multi-Wi-Fi Failover (NetworkManager; loopback allowed on first run before admin password exists or on Live ISO)
	mux.HandleFunc("GET /api/wifi", wrapFirstRun(s.handleWifiStatus))
	mux.HandleFunc("POST /api/wifi/connect", wrapFirstRun(s.handleWifiConnect))
	mux.HandleFunc("POST /api/wifi/priority", wrap(s.handleWifiPriority))
	mux.HandleFunc("DELETE /api/wifi/{name}", wrap(s.handleWifiForget))

	// Unified All-in-One Server Stack
	mux.HandleFunc("GET /api/server/services", wrap(s.handleServices))
	mux.HandleFunc("POST /api/server/services/{name}/{action}", wrap(s.handleServiceAction))
	mux.HandleFunc("GET /api/server/docker", wrap(s.handleDockerList))
	mux.HandleFunc("POST /api/server/docker/{id}/{action}", wrap(s.handleDockerAction))
	mux.HandleFunc("GET /api/server/sites", wrap(s.handleSites))
	mux.HandleFunc("GET /api/server/databases", wrap(s.handleDatabases))
	mux.HandleFunc("GET /api/server/disks", wrap(s.handleDisks))
	mux.HandleFunc("POST /api/server/power", wrap(s.handlePower))
	mux.HandleFunc("GET /api/tunnels", wrap(s.handleGetTunnels))
	mux.HandleFunc("POST /api/tunnels/{id}/{action}", wrap(s.handleTunnelAction))
	mux.HandleFunc("PUT /api/tunnels/{id}/token", wrap(s.handleTunnelToken))

	// Audit, Diagnostics & Installer
	mux.HandleFunc("GET /api/audit", wrap(s.handleAudit))
	mux.HandleFunc("POST /api/diag/run", wrap(s.handleDiag))
	mux.HandleFunc("GET /api/diag/logs", wrap(s.handleLogs))
	mux.HandleFunc("GET /api/installer/status", wrapLiveISO(s.handleInstallerStatus))
	mux.HandleFunc("GET /api/installer/disks", wrapLiveISO(s.handleDisks))
	mux.HandleFunc("POST /api/installer/start", wrapLiveISO(s.handleInstallerStart))

	// Serve SPA (supports disk static dir override or embedded webdist)
	var subFS fs.FS
	if s.staticDir != "" {
		subFS = os.DirFS(s.staticDir)
	} else {
		subFS, _ = fs.Sub(embeddedUI, "webdist")
	}
	fileSrv := http.FileServer(http.FS(subFS))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if s.auth.CheckKioskQuery(w, r) {
			http.Redirect(w, r, r.URL.Path, http.StatusFound)
			return
		}
		p := strings.TrimPrefix(r.URL.Path, "/")
		if p != "" && !strings.Contains(p, "..") {
			if f, err := subFS.Open(p); err == nil {
				_ = f.Close()
				fileSrv.ServeHTTP(w, r)
				return
			}
		}
		idx, err := fs.ReadFile(subFS, "index.html")
		if err != nil {
			http.Error(w, "UI bundle missing", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		_, _ = w.Write(idx)
	})

	return mux
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func decodeJSON(r *http.Request, dst any) error {
	defer r.Body.Close()
	return json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20)).Decode(dst)
}

func (s *Server) handlePublicStatus(w http.ResponseWriter, r *http.Request) {
	cfg, _ := s.st.GetConfig()
	host := s.mon.SampleHost(cfg.WANIFace)
	svcs := netos.ListServices(s.demo)
	health := netos.ComputeHealthSummary(svcs)
	tunOv := netos.GetTunnelOverview(s.demo)
	wifi := netos.WifiStatus(cfg.WifiInetFailover, s.demo)

	// Strictly sanitize: zero secrets, tokens, MACs, client lists, firewall rules, or logs!
	pubSvcs := make([]map[string]any, 0, len(svcs))
	for _, sv := range svcs {
		pubSvcs = append(pubSvcs, map[string]any{"name": sv.Name, "active": sv.Active})
	}
	pubTuns := make([]map[string]any, 0, len(tunOv.Tunnels))
	for _, t := range tunOv.Tunnels {
		pubTuns = append(pubTuns, map[string]any{
			"id":                t.ID,
			"name":              t.Name,
			"domain":            t.Domain,
			"ready":             t.Ready,
			"ready_connections": t.ReadyConnections,
			"status":            t.Status,
			"protocol":          t.Protocol,
		})
	}
	hasAdmin, _ := s.st.HasAdminUser()
	accessURLs := make([]map[string]any, 0, 3)
	if host.PrimaryIP != "" && host.PrimaryIP != "—" {
		accessURLs = append(accessURLs, map[string]any{
			"label":   "LAN IP",
			"url":     fmt.Sprintf("http://%s:8443", host.PrimaryIP),
			"primary": true,
		})
	}
	if host.Hostname != "" {
		accessURLs = append(accessURLs, map[string]any{
			"label":   "mDNS",
			"url":     fmt.Sprintf("http://%s.local:8443", host.Hostname),
			"primary": len(accessURLs) == 0,
		})
	}
	for _, t := range tunOv.Tunnels {
		if t.ID == "panel" && t.Domain != "" {
			dom := strings.TrimPrefix(strings.TrimPrefix(t.Domain, "https://"), "http://")
			accessURLs = append(accessURLs, map[string]any{
				"label":   "Remote Tunnel",
				"url":     "https://" + dom,
				"primary": false,
			})
		}
	}
	wd := s.watchdog.Status()
	writeJSON(w, http.StatusOK, map[string]any{
		"hostname":       host.Hostname,
		"base_os":        host.BaseOS,
		"kernel":         host.Kernel,
		"version":        host.Version,
		"codename":       netos.ReleaseCodename,
		"needs_setup":    !hasAdmin && !s.demo,
		"access_urls":    accessURLs,
		"watchdog":       wd,
		"mode":           cfg.Mode,
		"uptime":         host.Uptime,
		"cpu_cores":      host.CPUCores,
		"cpu_pct":        host.CPUPct,
		"cpu_mhz":        host.CPUMHz,
		"temp_c":         host.TempC,
		"mem_total_mb":   host.MemTotalMB,
		"mem_used_mb":    host.MemUsedMB,
		"zram_mb":        host.ZramMB,
		"disk_total_gb":  host.DiskTotalGB,
		"disk_used_gb":   host.DiskUsedGB,
		"ac_online":      host.ACOnline,
		"battery_pct":    host.BatteryPct,
		"lid_policy":     host.LidPolicy,
		"primary_ip":     host.PrimaryIP,
		"primary_iface":  host.PrimaryIFace,
		"wifi_connected": wifi.Connected,
		"down_mbps":      host.DownMbps,
		"up_mbps":        host.UpMbps,
		"health":         health,
		"tunnels":        pubTuns,
		"services":       pubSvcs,
	})
}

func (s *Server) handleAuthStatus(w http.ResponseWriter, r *http.Request) {
	hasAdmin, _ := s.st.HasAdminUser()
	user, ok := s.auth.IsAuthenticated(r)
	writeJSON(w, http.StatusOK, map[string]any{
		"needs_setup":   !hasAdmin && !s.demo,
		"authenticated": ok,
		"username":      user,
		"live_iso":      IsLiveISO(),
		"demo":          s.demo,
	})
}

func (s *Server) handleAuthSetup(w http.ResponseWriter, r *http.Request) {
	if has, _ := s.st.HasAdminUser(); has {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "already configured"})
		return
	}
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := decodeJSON(r, &req); err != nil || len(req.Password) < 6 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "password must be at least 6 characters"})
		return
	}
	if err := s.auth.SetupAdmin(req.Username, req.Password); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	s.auth.SetSession(w, req.Username)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleAuthLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := decodeJSON(r, &req); err != nil || !s.auth.VerifyLogin(req.Username, req.Password) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid credentials"})
		return
	}
	s.auth.SetSession(w, req.Username)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleOverview(w http.ResponseWriter, r *http.Request) {
	cfg, _ := s.st.GetConfig()
	host := s.mon.SampleHost(cfg.WANIFace)
	devs, _ := s.st.ListDevices()
	if devs == nil {
		devs = []store.Device{}
	}
	online, throttled, blocked := 0, 0, 0
	var dailySum float64
	for i := range devs {
		if s.demo {
			if devs[i].MAC == "aa:bb:cc:12:34:56" {
				devs[i].Online, devs[i].LiveDownMbps, devs[i].LiveUpMbps = true, 12.4, 3.1
			} else if devs[i].MAC == "44:12:99:ab:10:22" {
				devs[i].Online, devs[i].LiveDownMbps, devs[i].LiveUpMbps = true, 14.8, 0.4
			} else if devs[i].MAC == "9c:2e:a1:77:01:44" {
				devs[i].Online, devs[i].LiveDownMbps, devs[i].LiveUpMbps = true, 1.0, 0.2
			} else if devs[i].MAC == "00:1b:44:11:3a:b7" {
				devs[i].Online, devs[i].LiveDownMbps, devs[i].LiveUpMbps = true, 8.2, 5.6
			} else if devs[i].MAC == "f8:b1:56:44:21:90" {
				devs[i].Online, devs[i].LiveDownMbps, devs[i].LiveUpMbps = true, 4.1, 1.9
			}
		}
		if devs[i].Online {
			online++
		}
		if devs[i].QuotaState == "throttled" {
			throttled++
		}
		if devs[i].QuotaState == "blocked" {
			blocked++
		}
		dailySum += devs[i].DailyUsedMB / 1024.0
	}
	if !s.demo {
		host.DailyTotalGB = dailySum
	}
	pending, _ := s.st.HasPending()
	revActive, revRem := s.guard.Status()
	audit, _ := s.st.ListAudit(10)
	if audit == nil {
		audit = []store.AuditEntry{}
	}
	series := s.mon.Series(60)
	if series == nil {
		series = []netos.SeriesPoint{}
	}
	ifaces := s.mon.ListInterfaces(cfg.WANIFace, cfg.LANIFace)
	if ifaces == nil {
		ifaces = []netos.IFaceStat{}
	}
	revs, _ := s.st.ListRevisions(false)
	var latestRev int64
	if len(revs) > 0 {
		latestRev = revs[0].ID
	}
	svcs := netos.ListServices(s.demo)
	health := netos.ComputeHealthSummary(svcs)
	tunnels := netos.GetTunnelOverview(s.demo)
	writeJSON(w, http.StatusOK, map[string]any{
		"config":         cfg,
		"host":           host,
		"series":         series,
		"interfaces":     ifaces,
		"wifi":           netos.WifiStatus(cfg.WifiInetFailover, s.demo),
		"clients":        devs,
		"client_counts":  map[string]int{"total": len(devs), "online": online, "throttled": throttled, "blocked": blocked},
		"audit":          audit,
		"tunnels":        tunnels,
		"health":         health,
		"pending":        pending,
		"revision":       latestRev,
		"revert_active":  revActive,
		"revert_seconds": revRem,
	})
}

func (s *Server) handleWSLive(w http.ResponseWriter, r *http.Request) {
	conn, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()
	for range t.C {
		cfg, _ := s.st.GetConfig()
		hm := s.mon.SampleHost(cfg.WANIFace)
		revActive, revRem := s.guard.Status()
		if err := conn.WriteJSON(map[string]any{
			"host":           hm,
			"point":          map[string]any{"ts": time.Now().Unix(), "down_mbps": hm.DownMbps, "up_mbps": hm.UpMbps, "lat_ms": hm.LatencyMs},
			"revert_active":  revActive,
			"revert_seconds": revRem,
		}); err != nil {
			return
		}
	}
}

func (s *Server) handleInterfaces(w http.ResponseWriter, r *http.Request) {
	cfg, _ := s.st.GetConfig()
	writeJSON(w, http.StatusOK, s.mon.ListInterfaces(cfg.WANIFace, cfg.LANIFace))
}

func (s *Server) handleGetConfig(w http.ResponseWriter, r *http.Request) {
	cfg, _ := s.st.GetConfig()
	writeJSON(w, http.StatusOK, cfg)
}

func (s *Server) handlePutConfig(w http.ResponseWriter, r *http.Request) {
	var cfg store.Config
	if err := decodeJSON(r, &cfg); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if cfg.Mode != "host" && cfg.Mode != "single-nic-gw" && cfg.Mode != "dual-nic-gw" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid mode"})
		return
	}
	if err := s.st.SaveConfig(cfg); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	_ = s.st.SetPending("config updated")
	_ = s.st.AddAudit("CONFIG", fmt.Sprintf("Updated settings (mode=%s, cap=%d/%d Mbps, adblock=%v)", cfg.Mode, cfg.GlobalDLMbps, cfg.GlobalULMbps, cfg.DNSAdblock))
	writeJSON(w, http.StatusOK, cfg)
}

func (s *Server) handleListNICs(w http.ResponseWriter, r *http.Request) {
	cfg, _ := s.st.GetConfig()
	writeJSON(w, http.StatusOK, netos.DetectPhysicalNICs(cfg.WANIFace, cfg.LANIFace, s.demo))
}

func (s *Server) handleProbeDHCP(w http.ResponseWriter, r *http.Request) {
	iface := r.URL.Query().Get("iface")
	if iface == "" {
		cfg, _ := s.st.GetConfig()
		iface = cfg.LANIFace
	}
	writeJSON(w, http.StatusOK, netos.ProbeDHCPConflict(iface, s.demo))
}

func (s *Server) handleSetMode(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Mode       string `json:"mode"`
		WANIFace   string `json:"wan_iface"`
		LANIFace   string `json:"lan_iface"`
		LANCIDR    string `json:"lan_cidr"`
		UpstreamGW string `json:"upstream_gw"`
		DHCPStart  string `json:"dhcp_start"`
		DHCPEnd    string `json:"dhcp_end"`
		AutoRevert bool   `json:"auto_revert"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if req.Mode != "host" && req.Mode != "single-nic-gw" && req.Mode != "dual-nic-gw" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid gateway mode"})
		return
	}
	prevBundle, _ := s.st.ExportBundle()
	prevRev, _ := s.st.SaveRevision("Pre-mode switch backup")
	cfg, _ := s.st.GetConfig()
	cfg.Mode = req.Mode
	if strings.TrimSpace(req.WANIFace) != "" {
		cfg.WANIFace = strings.TrimSpace(req.WANIFace)
	}
	if strings.TrimSpace(req.LANIFace) != "" {
		cfg.LANIFace = strings.TrimSpace(req.LANIFace)
	}
	if strings.TrimSpace(req.LANCIDR) != "" {
		cfg.LANCIDR = strings.TrimSpace(req.LANCIDR)
		if idx := strings.IndexByte(cfg.LANCIDR, '/'); idx > 0 {
			cfg.LANIP = cfg.LANCIDR[:idx]
		}
	}
	if strings.TrimSpace(req.UpstreamGW) != "" {
		cfg.UpstreamGW = strings.TrimSpace(req.UpstreamGW)
	}
	if strings.TrimSpace(req.DHCPStart) != "" {
		cfg.DHCPStart = strings.TrimSpace(req.DHCPStart)
	}
	if strings.TrimSpace(req.DHCPEnd) != "" {
		cfg.DHCPEnd = strings.TrimSpace(req.DHCPEnd)
	}
	if req.Mode != "host" && strings.TrimSpace(req.LANCIDR) == "" {
		netos.ApplyInferredSubnet(&cfg, s.demo)
	}
	if err := netos.ValidateModeConfig(cfg, s.demo); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error(), "detail": "Check WAN/LAN interface selection and subnet settings."})
		return
	}
	_ = s.st.SaveConfig(cfg)
	b, _ := s.st.ExportBundle()
	if err := netos.ApplyFullBundle(b, s.demo); err != nil {
		_ = s.st.RestoreRevision(prevRev)
		// Re-apply previous live kernel rules so DB & kernel stay strictly in sync!
		_ = netos.ApplyFullBundle(prevBundle, s.demo)
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error(), "detail": "Previous gateway mode was restored automatically."})
		return
	}
	_ = s.st.ClearPending()
	_ = s.st.AddAudit("CONFIG", fmt.Sprintf("Switched Gateway Mode -> %s (wan=%s, lan=%s)", req.Mode, cfg.WANIFace, cfg.LANIFace))
	if req.AutoRevert && req.Mode != "host" {
		s.guard.Arm(prevRev, 60)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "mode": req.Mode, "wan_iface": cfg.WANIFace, "lan_iface": cfg.LANIFace, "revert_armed": req.AutoRevert && req.Mode != "host"})
}

func (s *Server) handleConfirm(w http.ResponseWriter, r *http.Request) {
	ok := s.guard.Confirm()
	_, _ = s.st.SaveRevision("Confirmed live gateway configuration")
	_ = s.st.AddAudit("CONFIG", "Confirmed active gateway policy (auto-revert disarmed)")
	writeJSON(w, http.StatusOK, map[string]bool{"confirmed": ok})
}

func (s *Server) handleSafeReset(w http.ResponseWriter, r *http.Request) {
	s.guard.Confirm()
	cfg, _ := s.st.GetConfig()
	cfg.Mode = "host"
	_ = s.st.SaveConfig(cfg)
	b, _ := s.st.ExportBundle()
	_ = netos.ApplyFullBundle(b, s.demo)
	_ = s.st.ClearPending()
	_, _ = s.st.SaveRevision("Safe Reset -> Host Only mode")
	_ = s.st.AddAudit("CONFIG", "Safe Reset executed — reverted cleanly to Host Only mode")
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleDiff(w http.ResponseWriter, r *http.Request) {
	cur, _ := s.st.ExportBundle()
	revs, _ := s.st.ListRevisions(true)
	var prev store.ConfigBundle
	if len(revs) > 0 {
		_ = json.Unmarshal([]byte(revs[0].Snapshot), &prev)
	}
	writeJSON(w, http.StatusOK, map[string]any{"diff": netos.ComputeConfigDiff(prev, cur)})
}

func (s *Server) handleCommit(w http.ResponseWriter, r *http.Request) {
	b, _ := s.st.ExportBundle()
	if err := netos.ApplyFullBundle(b, s.demo); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	revID, _ := s.st.SaveRevision("Committed policy changes")
	_ = s.st.ClearPending()
	_ = s.st.AddAudit("CONFIG", fmt.Sprintf("Committed atomic nftables + tc ruleset (Revision #%d)", revID))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "revision": revID})
}

func (s *Server) handleRevisions(w http.ResponseWriter, r *http.Request) {
	revs, _ := s.st.ListRevisions(false)
	writeJSON(w, http.StatusOK, revs)
}

func (s *Server) handleRollback(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid revision id"})
		return
	}
	if err := s.st.RestoreRevision(id); err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	b, _ := s.st.ExportBundle()
	_ = netos.ApplyFullBundle(b, s.demo)
	_ = s.st.ClearPending()
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleExportBackup(w http.ResponseWriter, r *http.Request) {
	b, _ := s.st.ExportBundle()
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Disposition", "attachment; filename=portix-server-backup.json")
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(b)
}

func (s *Server) handleListDevices(w http.ResponseWriter, r *http.Request) {
	devs, _ := s.st.ListDevices()
	if s.demo {
		rates := map[string][2]float64{
			"aa:bb:cc:12:34:56": {12.4, 3.1},
			"44:12:99:ab:10:22": {14.8, 0.4},
			"9c:2e:a1:77:01:44": {1.0, 0.2},
			"00:1b:44:11:3a:b7": {8.2, 5.6},
			"f8:b1:56:44:21:90": {4.1, 1.9},
		}
		for i := range devs {
			if rt, ok := rates[devs[i].MAC]; ok {
				devs[i].Online, devs[i].LiveDownMbps, devs[i].LiveUpMbps = true, rt[0], rt[1]
			}
		}
	}
	writeJSON(w, http.StatusOK, devs)
}

func (s *Server) handleUpsertDevice(w http.ResponseWriter, r *http.Request) {
	var d store.Device
	if err := decodeJSON(r, &d); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	d.MAC = r.PathValue("mac")
	if d.Vendor == "" {
		d.Vendor = netos.LookupVendor(d.MAC)
	}
	if err := s.st.UpsertDevice(d); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if d.Blocked && !s.demo {
		netos.FlushConntrack(d.IP)
	}
	_ = s.st.SetPending("device policy updated")
	_ = s.st.AddAudit("LIMIT", fmt.Sprintf("Policy updated for %s (%s): %d/%d Mbps, daily quota %d MB", d.Name, d.MAC, d.DLMbps, d.ULMbps, d.DailyQuotaMB))
	b, _ := s.st.ExportBundle()
	_ = netos.ApplyFullBundle(b, s.demo)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handlePauseDevice(w http.ResponseWriter, r *http.Request) {
	mac := r.PathValue("mac")
	var req struct {
		Minutes int `json:"minutes"`
	}
	_ = decodeJSON(r, &req)
	d, err := s.st.GetDevice(mac)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "device not found"})
		return
	}
	if d.IsAdmin {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "cannot pause admin device"})
		return
	}
	if req.Minutes <= 0 {
		d.PauseUntil = 0
		d.Blocked = false
	} else {
		d.PauseUntil = time.Now().Add(time.Duration(req.Minutes) * time.Minute).Unix()
		if !s.demo {
			netos.FlushConntrack(d.IP)
		}
	}
	_ = s.st.UpsertDevice(d)
	b, _ := s.st.ExportBundle()
	_ = netos.ApplyFullBundle(b, s.demo)
	_ = s.st.AddAudit("DROP", fmt.Sprintf("Paused %s for %d min", d.Name, req.Minutes))
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleDeleteDevice(w http.ResponseWriter, r *http.Request) {
	_ = s.st.DeleteDevice(r.PathValue("mac"))
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleListACL(w http.ResponseWriter, r *http.Request) {
	list, _ := s.st.ListACLRules()
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleSaveACL(w http.ResponseWriter, r *http.Request) {
	var rule store.ACLRule
	if err := decodeJSON(r, &rule); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if idStr := r.PathValue("id"); idStr != "" {
		rule.ID, _ = strconv.ParseInt(idStr, 10, 64)
	}
	id, err := s.st.UpsertACLRule(rule)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	_ = s.st.SetPending("acl changed")
	_ = s.st.AddAudit("CONFIG", fmt.Sprintf("ACL #%d (%s %s %s -> %s)", rule.Num, rule.Action, rule.Proto, rule.Src, rule.Dst))
	writeJSON(w, http.StatusOK, map[string]any{"id": id})
}

func (s *Server) handleDeleteACL(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	_ = s.st.DeleteACLRule(id)
	_ = s.st.SetPending("acl deleted")
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleListVLANs(w http.ResponseWriter, r *http.Request) {
	v, _ := s.st.ListVLANs()
	writeJSON(w, http.StatusOK, v)
}

func (s *Server) handleSaveVLAN(w http.ResponseWriter, r *http.Request) {
	var v store.VLAN
	if err := decodeJSON(r, &v); err != nil || v.ID < 1 || v.ID > 4094 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid VLAN"})
		return
	}
	_ = s.st.SaveVLAN(v)
	_ = s.st.SetPending("vlan updated")
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleDeleteVLAN(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.Atoi(r.PathValue("id"))
	if err := s.st.DeleteVLAN(id); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	_ = s.st.SetPending("vlan deleted")
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleListNAT(w http.ResponseWriter, r *http.Request) {
	list, _ := s.st.ListPortForwards()
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleSaveNAT(w http.ResponseWriter, r *http.Request) {
	var pf store.PortForward
	if err := decodeJSON(r, &pf); err != nil || pf.ExtPort <= 0 || pf.IntPort <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid port forward"})
		return
	}
	_ = s.st.SavePortForward(pf)
	_ = s.st.SetPending("nat updated")
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleDeleteNAT(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	_ = s.st.DeletePortForward(id)
	_ = s.st.SetPending("nat deleted")
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleListDNS(w http.ResponseWriter, r *http.Request) {
	list, _ := s.st.ListDNSRules()
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleSaveDNS(w http.ResponseWriter, r *http.Request) {
	var dr store.DNSRule
	if err := decodeJSON(r, &dr); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if err := s.st.SaveDNSRule(dr); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	_ = s.st.SetPending("dns rule updated")
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleDeleteDNS(w http.ResponseWriter, r *http.Request) {
	_ = s.st.DeleteDNSRule(r.PathValue("domain"))
	_ = s.st.SetPending("dns rule deleted")
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleWifiStatus(w http.ResponseWriter, r *http.Request) {
	cfg, _ := s.st.GetConfig()
	writeJSON(w, http.StatusOK, netos.WifiStatus(cfg.WifiInetFailover, s.demo))
}

func (s *Server) handleWifiConnect(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SSID        string `json:"ssid"`
		Password    string `json:"password"`
		Priority    int    `json:"priority"`
		Hidden      bool   `json:"hidden"`
		AutoConnect bool   `json:"auto_connect"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if req.Priority == 0 {
		req.Priority = 50
	}
	if err := netos.WifiSaveAndConnect(req.SSID, req.Password, req.Priority, req.Hidden, req.AutoConnect, s.demo); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	_ = s.st.AddAudit("WIFI", fmt.Sprintf("Saved & connected Wi-Fi %s (priority %d)", req.SSID, req.Priority))
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleWifiPriority(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name        string `json:"name"`
		Priority    int    `json:"priority"`
		AutoConnect bool   `json:"auto_connect"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if err := netos.WifiSetPriority(req.Name, req.Priority, req.AutoConnect, s.demo); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleWifiForget(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := netos.WifiForget(name, s.demo); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	_ = s.st.AddAudit("WIFI", "Forgot saved Wi-Fi profile: "+name)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleServices(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, netos.ListServices(s.demo))
}

func (s *Server) handleServiceAction(w http.ResponseWriter, r *http.Request) {
	name, act := r.PathValue("name"), r.PathValue("action")
	if err := netos.ControlService(name, act, s.demo); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	_ = s.st.AddAudit("SERVER", fmt.Sprintf("Service %s -> %s", name, act))
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleDockerList(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, netos.ListContainers(s.demo))
}

func (s *Server) handleDockerAction(w http.ResponseWriter, r *http.Request) {
	if err := netos.DockerAction(r.PathValue("id"), r.PathValue("action"), s.demo); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleSites(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, netos.ListSites(s.demo))
}

func (s *Server) handleDatabases(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, netos.ListDatabases(s.demo))
}

func (s *Server) handleDisks(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, netos.ListDisks(s.demo))
}

func (s *Server) handlePower(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Key   string `json:"key"`
		Value string `json:"value"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if err := netos.ApplyPowerSetting(req.Key, req.Value, s.demo); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	_ = s.st.AddAudit("SERVER", fmt.Sprintf("System power/host setting: %s=%s", req.Key, req.Value))
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleGetTunnels(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, netos.GetTunnelOverview(s.demo))
}

func (s *Server) handleTunnelAction(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	action := r.PathValue("action")
	if err := netos.ControlTunnel(id, action, s.demo); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	_ = s.st.AddAudit("TUNNEL", fmt.Sprintf("Tunnel %s -> %s", id, action))
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleTunnelToken(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req struct {
		Token  string `json:"token"`
		Domain string `json:"domain"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if err := netos.SaveTunnelToken(id, req.Token, req.Domain, s.demo); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	_ = s.st.AddAudit("TUNNEL", fmt.Sprintf("Updated Cloudflare Tunnel token for %s (%s)", id, req.Domain))
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleAudit(w http.ResponseWriter, r *http.Request) {
	list, _ := s.st.ListAudit(100)
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleDiag(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Tool   string `json:"tool"`
		Target string `json:"target"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	out, err := netos.RunDiag(req.Tool, req.Target, s.demo)
	if err != nil && out == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"output": out})
}

func (s *Server) handleLogs(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"lines": netos.TailJournal(r.URL.Query().Get("unit"), s.demo)})
}

func (s *Server) handleInstallerStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.inst.Status())
}

func (s *Server) handleInstallerStart(w http.ResponseWriter, r *http.Request) {
	var req netos.InstallReq
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if err := s.inst.Start(req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleWoL(w http.ResponseWriter, r *http.Request) {
	mac := r.PathValue("mac")
	if err := netos.SendWakeOnLAN(mac, s.demo); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	_ = s.st.AddAudit("CONFIG", "Sent Wake-on-LAN magic packet to "+mac)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleClientFlows(w http.ResponseWriter, r *http.Request) {
	mac := r.PathValue("mac")
	d, err := s.st.GetDevice(mac)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "device not found"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ip": d.IP, "flows": netos.ListClientFlows(d.IP, s.demo)})
}

func (s *Server) handleKillFlow(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Src string `json:"src"`
		Dst string `json:"dst"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	_ = netos.KillFlow(req.Src, req.Dst, s.demo)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleGetGuest(w http.ResponseWriter, r *http.Request) {
	gc, _ := s.st.GetGuestConfig()
	sessions, _ := s.st.ListGuestSessions(100)
	if sessions == nil {
		sessions = []store.GuestSession{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"config":     gc,
		"capability": netos.DetectAPCapability(s.demo),
		"sessions":   sessions,
	})
}

func (s *Server) handleSaveGuestConfig(w http.ResponseWriter, r *http.Request) {
	var gc store.GuestConfig
	if err := decodeJSON(r, &gc); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if err := s.st.SaveGuestConfig(gc); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if err := netos.ApplyGuestAP(gc, s.demo); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	s.reapplyPolicyAsync()
	_ = s.st.AddAudit("GUEST", fmt.Sprintf("Updated Guest AP (%s, enabled=%v, mode=%s)", gc.SSID, gc.Enabled, gc.ApprovalMode))
	writeJSON(w, http.StatusOK, gc)
}

func (s *Server) handleGuestAction(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid guest id"})
		return
	}
	action := r.PathValue("action")
	g, err := s.st.GetGuestByID(id)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "session not found"})
		return
	}
	gc, _ := s.st.GetGuestConfig()
	switch action {
	case "approve":
		exp := time.Now().Add(time.Duration(gc.DefaultMins) * time.Minute).Unix()
		_ = s.st.UpdateGuestStatus(id, "active", exp, "")
		_ = s.st.AddAudit("GUEST", fmt.Sprintf("Approved guest %s (%s)", g.Name, g.IP))
	case "deny":
		_ = s.st.UpdateGuestStatus(id, "denied", 0, "denied_by_admin")
	case "kick":
		_ = s.st.UpdateGuestStatus(id, "kicked", 0, "kicked_by_admin")
		if !s.demo {
			netos.FlushConntrack(g.IP)
		}
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unknown action"})
		return
	}
	s.reapplyPolicyAsync()
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleGetAdblock(w http.ResponseWriter, r *http.Request) {
	cfg, _ := s.st.GetConfig()
	writeJSON(w, http.StatusOK, map[string]any{
		"status":      netos.GetAdblockStatus(cfg.DNSAdblock, s.demo),
		"app_blocks":  cfg.AppBlocks,
		"safe_search": cfg.SafeSearch,
	})
}

func (s *Server) handleUpdateAdblock(w http.ResponseWriter, r *http.Request) {
	var req struct {
		URL string `json:"url"`
	}
	_ = decodeJSON(r, &req)
	n, err := netos.UpdateAdblockList(req.URL, s.demo)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	s.reapplyPolicyAsync()
	_ = s.st.AddAudit("DNS", fmt.Sprintf("Updated adblock hosts list (%d domains)", n))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "entry_count": n})
}

func (s *Server) handlePauseAdblock(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Minutes int `json:"minutes"`
	}
	_ = decodeJSON(r, &req)
	until := netos.PauseAdblock(req.Minutes)
	s.reapplyPolicyAsync()
	writeJSON(w, http.StatusOK, map[string]any{"paused_until": until})
}

func (s *Server) handleWatchdog(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.watchdog.Status())
}

func (s *Server) handleGetAlerts(w http.ResponseWriter, r *http.Request) {
	ac, _ := s.st.GetAlertsConfig()
	writeJSON(w, http.StatusOK, netos.MaskAlerts(ac))
}

func (s *Server) handleSaveAlerts(w http.ResponseWriter, r *http.Request) {
	var ac store.AlertsConfig
	if err := decodeJSON(r, &ac); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if err := s.st.SaveAlertsConfig(ac); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	saved, _ := s.st.GetAlertsConfig()
	writeJSON(w, http.StatusOK, netos.MaskAlerts(saved))
}

func (s *Server) handleTestAlerts(w http.ResponseWriter, r *http.Request) {
	ac, _ := s.st.GetAlertsConfig()
	ac.Enabled = true
	if err := netos.SendAlertWebhook(ac, "test", "Test Alert", "PortixOS Server Kestrel webhooks are working!", s.demo); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleRemoteAccess(w http.ResponseWriter, r *http.Request) {
	cfg, _ := s.st.GetConfig()
	lanNet := "192.168.1.0/24"
	if cfg.LANCIDR != "" {
		if _, ipn, err := net.ParseCIDR(cfg.LANCIDR); err == nil {
			lanNet = ipn.String()
		}
	}
	writeJSON(w, http.StatusOK, netos.GetRemoteAccessStatus(lanNet, s.demo))
}
