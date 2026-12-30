package api

import (
	"bytes"
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"strconv"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/hashir-one/portix-os/portix-server-os/x86_64/serverd/internal/netos"
	"github.com/hashir-one/portix-os/portix-server-os/x86_64/serverd/internal/store"
)

//go:embed all:webdist
var embeddedUI embed.FS

type webhookJob struct {
	cfg   store.AlertsConfig
	key   string
	title string
	body  string
}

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
	setupMu   sync.Mutex
	upgrader  websocket.Upgrader

	loginRL  *guestRateLimiter
	loginSem chan struct{}

	wsMu    sync.Mutex
	wsCount int

	pubMu      sync.Mutex
	pubCache   map[string]any
	pubCacheAt time.Time

	applyCh     chan struct{}
	webhookCh   chan webhookJob
	shutdownCtx context.Context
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
		loginRL:   newGuestRateLimiter(10, 60*time.Second),
		loginSem:  make(chan struct{}, 4),
		applyCh:     make(chan struct{}, 1),
		webhookCh:   make(chan webhookJob, 32),
		shutdownCtx: context.Background(),
		upgrader: websocket.Upgrader{
			CheckOrigin: func(r *http.Request) bool { return auth.IsAllowedOrigin(r) },
		},
	}
	s.guard = netos.NewRevertGuard(func(revID int64) {
		prevGC, _ := s.st.GetGuestConfig()
		if err := s.st.RestoreRevision(revID); err != nil {
			_ = s.st.AddAudit("CONFIG", fmt.Sprintf("Auto-revert failed for Revision #%d: %v", revID, err))
			return
		}
		if _, err := s.applier.ApplyFromStore(s.st.ExportBundle, s.demo, true); err != nil {
			_ = s.st.AddAudit("CONFIG", fmt.Sprintf("Auto-revert apply failed for Revision #%d: %v", revID, err))
			return
		}
		if gc, gerr := s.st.GetGuestConfig(); gerr == nil && gc != prevGC {
			cfg, _ := s.st.GetConfig()
			_ = netos.ApplyGuestAP(gc, s.demo, cfg.LANIFace, cfg.WANIFace)
		}
		_ = s.st.ClearPending()
		_ = s.st.AddAudit("CONFIG", fmt.Sprintf("Auto-revert triggered after 60s — restored Revision #%d", revID))
	})
	go s.policyWorker()
	go s.webhookWorker()
	return s
}

func (s *Server) policyWorker() {
	for range s.applyCh {
		if _, err := s.applier.ApplyFromStore(s.st.ExportBundle, s.demo, false); err != nil {
			log.Printf("portixosd: async policy apply failed: %v", err)
		}
	}
}

func (s *Server) webhookWorker() {
	for job := range s.webhookCh {
		if err := netos.SendAlertWebhook(job.cfg, job.key, job.title, job.body, s.demo); err != nil {
			log.Printf("portixosd: webhook (%s) error: %v", job.key, err)
		}
	}
}

func (s *Server) DispatchWebhook(ac store.AlertsConfig, key, title, body string) {
	select {
	case s.webhookCh <- webhookJob{cfg: ac, key: key, title: title, body: body}:
	default:
		log.Printf("portixosd: webhook queue full — dropping %s alert", key)
	}
}

func (s *Server) dispatchWebhook(ac store.AlertsConfig, key, title, body string) {
	s.DispatchWebhook(ac, key, title, body)
}

func (s *Server) SetShutdownContext(ctx context.Context) {
	if ctx != nil {
		s.shutdownCtx = ctx
	}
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
	select {
	case s.applyCh <- struct{}{}:
	default:
	}
}

func addSecurityHeaders(w http.ResponseWriter) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Permitted-Cross-Domain-Policies", "none")
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /api/health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "product": "PortixOS Server"})
	})
	mux.HandleFunc("GET /api/status/public", s.handlePublicStatus)
	mux.HandleFunc("GET /api/auth/status", s.handleAuthStatus)
	mux.HandleFunc("POST /api/auth/setup", s.handleAuthSetup)
	mux.HandleFunc("POST /api/auth/login", s.handleAuthLogin)
	mux.HandleFunc("POST /api/auth/logout", func(w http.ResponseWriter, r *http.Request) {
		if !s.auth.IsAllowedOrigin(r) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "cross-origin request blocked"})
			return
		}
		s.auth.RevokeRequest(r)
		s.auth.ClearSessionForRequest(w, r)
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	})

	checkCSRF := func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions {
			if !s.auth.IsAllowedOrigin(r) {
				writeJSON(w, http.StatusForbidden, map[string]string{"error": "cross-origin request blocked"})
				return false
			}
		}
		return true
	}

	wrap := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if !checkCSRF(w, r) {
				return
			}
			if _, ok := s.auth.IsAuthenticated(r); !ok {
				writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "authentication required"})
				return
			}
			h(w, r)
		}
	}
	wrapLiveISO := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if !checkCSRF(w, r) {
				return
			}
			if (!IsLiveISO() || IsTryLive()) && !s.demo {
				writeJSON(w, http.StatusForbidden, map[string]string{"error": "installer is disabled on an installed or Try-Live server"})
				return
			}
			if _, ok := s.auth.IsAuthenticated(r); ok {
				h(w, r)
				return
			}
			if s.auth.IsLiveISOLoopback(r) {
				hasAdmin, err := s.st.HasAdminUser()
				if err == nil && !hasAdmin {
					h(w, r)
					return
				}
			}
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "authentication required"})
		}
	}
	wrapInstallerReboot := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if !checkCSRF(w, r) {
				return
			}
			if (!IsLiveISO() || IsTryLive()) && !s.demo {
				writeJSON(w, http.StatusForbidden, map[string]string{"error": "installer is disabled on an installed or Try-Live server"})
				return
			}
			if _, ok := s.auth.IsAuthenticated(r); ok {
				h(w, r)
				return
			}
			if s.auth.IsLiveISOLoopback(r) || (s.demo && isLoopback(r)) {
				hasAdmin, err := s.st.HasAdminUser()
				if err == nil && !hasAdmin {
					h(w, r)
					return
				}
				// Allow reboot immediately after successful disk install even if Setup Wizard created an admin earlier.
				if ist := s.inst.Status(); ist.Done && ist.Error == "" {
					h(w, r)
					return
				}
			}
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "authentication required"})
		}
	}
	wrapFirstRun := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if !checkCSRF(w, r) {
				return
			}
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

	// Multi-Wi-Fi Failover
	mux.HandleFunc("GET /api/wifi", wrapFirstRun(s.handleWifiStatus))
	mux.HandleFunc("POST /api/wifi/connect", wrapFirstRun(s.handleWifiConnect))
	mux.HandleFunc("POST /api/wifi/priority", wrapFirstRun(s.handleWifiPriority))
	mux.HandleFunc("DELETE /api/wifi/{name}", wrapFirstRun(s.handleWifiForget))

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
	mux.HandleFunc("POST /api/installer/reboot", wrapInstallerReboot(s.handleInstallerReboot))

	var subFS fs.FS
	rootClean := ""
	if s.staticDir != "" {
		if abs, err := filepath.EvalSymlinks(s.staticDir); err == nil {
			rootClean = abs
		}
		subFS = os.DirFS(s.staticDir)
	} else {
		sub, err := fs.Sub(embeddedUI, "webdist")
		if err == nil {
			subFS = sub
		} else {
			log.Printf("portixosd: embedded webdist error: %v", err)
			subFS = os.DirFS(".")
		}
	}
	fileSrv := http.FileServer(http.FS(subFS))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if s.auth.CheckKioskQuery(w, r) {
			target := r.URL.Path
			if !strings.HasPrefix(target, "/") || strings.HasPrefix(target, "//") {
				target = "/"
			}
			http.Redirect(w, r, target, http.StatusFound)
			return
		}
		p := strings.TrimPrefix(r.URL.Path, "/")
		if p != "" && p != "." && !strings.HasPrefix(p, "/") {
			clean := filepath.ToSlash(filepath.Clean(p))
			if !strings.HasPrefix(clean, "../") && clean != ".." {
				// Prevent escaping staticDir via symlinks
				safe := true
				if rootClean != "" {
					cand := filepath.Join(rootClean, filepath.FromSlash(clean))
					if resolved, rerr := filepath.EvalSymlinks(cand); rerr == nil {
						if resolved != rootClean && !strings.HasPrefix(resolved, rootClean+string(os.PathSeparator)) {
							safe = false
						}
					}
				}
				if safe {
					if info, serr := fs.Stat(subFS, clean); serr == nil && !info.IsDir() {
						if strings.HasPrefix(clean, "assets/") {
							w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
						}
						fileSrv.ServeHTTP(w, r)
						return
					}
				}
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

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		addSecurityHeaders(w)
		mux.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func decodeJSON(r *http.Request, dst any) error {
	defer r.Body.Close()
	return json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20)).Decode(dst)
}

func decodeOptionalJSON(r *http.Request, dst any) error {
	defer r.Body.Close()
	err := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20)).Decode(dst)
	if errors.Is(err, io.EOF) {
		return nil
	}
	return err
}

func (s *Server) handlePublicStatus(w http.ResponseWriter, r *http.Request) {
	hasAdmin, herr := s.st.HasAdminUser()
	if herr != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "status temporarily unavailable"})
		return
	}
	s.pubMu.Lock()
	if s.pubCache != nil && time.Since(s.pubCacheAt) < 5*time.Second && !s.demo {
		snap := map[string]any{}
		for k, v := range s.pubCache {
			snap[k] = v
		}
		snap["needs_setup"] = !hasAdmin && !s.demo
		s.pubMu.Unlock()
		writeJSON(w, http.StatusOK, snap)
		return
	}
	s.pubMu.Unlock()

	cfg, _ := s.st.GetConfig()
	host := s.mon.SampleHost(cfg.WANIFace)
	svcs := netos.ListServices(s.demo)
	health := netos.ComputeHealthSummary(svcs)
	tunOv := netos.GetTunnelOverview(s.demo)
	wifi := netos.WifiStatus(cfg.WifiInetFailover, s.demo)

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
	scheme := requestScheme(r)
	portSuffix := ":8443"
	if _, p, err := net.SplitHostPort(r.Host); err == nil && p != "" {
		portSuffix = ":" + p
		if (scheme == "http" && p == "80") || (scheme == "https" && p == "443") {
			portSuffix = ""
		}
	}
	accessURLs := make([]map[string]any, 0, 3)
	if ip := net.ParseIP(host.PrimaryIP); ip != nil && ip.To4() != nil {
		accessURLs = append(accessURLs, map[string]any{
			"label":   "LAN IP",
			"url":     fmt.Sprintf("%s://%s%s", scheme, ip.To4().String(), portSuffix),
			"primary": true,
		})
	}
	if host.Hostname != "" {
		accessURLs = append(accessURLs, map[string]any{
			"label":   "mDNS",
			"url":     fmt.Sprintf("%s://%s.local%s", scheme, host.Hostname, portSuffix),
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
	payload := map[string]any{
		"hostname":       host.Hostname,
		"base_os":        host.BaseOS,
		"kernel":         host.Kernel,
		"version":        host.Version,
		"codename":       netos.ReleaseCodename,
		"needs_setup":    !hasAdmin && !s.demo,
		"is_loopback":    isLoopback(r),
		"access_urls":    accessURLs,
		"watchdog":       s.watchdog.Status(),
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
		"wifi_connected": wifi.Connected != "",
		"down_mbps":      host.DownMbps,
		"up_mbps":        host.UpMbps,
		"health":         health,
		"tunnels":        pubTuns,
		"services":       pubSvcs,
	}
	if !s.demo {
		s.pubMu.Lock()
		s.pubCache = payload
		s.pubCacheAt = time.Now()
		s.pubMu.Unlock()
	}
	writeJSON(w, http.StatusOK, payload)
}

func (s *Server) handleAuthStatus(w http.ResponseWriter, r *http.Request) {
	hasAdmin, err := s.st.HasAdminUser()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "auth database unavailable"})
		return
	}
	user, ok := s.auth.IsAuthenticated(r)
	writeJSON(w, http.StatusOK, map[string]any{
		"needs_setup":   !hasAdmin && !s.demo,
		"authenticated": ok,
		"username":      user,
		"live_iso":      IsLiveISO() && !IsTryLive(),
		"demo":          s.demo,
		"is_loopback":   isLoopback(r),
	})
}

func (s *Server) handleAuthSetup(w http.ResponseWriter, r *http.Request) {
	if !s.auth.IsAllowedOrigin(r) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "cross-origin request blocked"})
		return
	}
	if s.demo {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "setup disabled in demo mode"})
		return
	}
	if !s.auth.IsFirstRunLoopback(r) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "first-run setup is allowed only from the local console"})
		return
	}
	s.setupMu.Lock()
	defer s.setupMu.Unlock()
	has, herr := s.st.HasAdminUser()
	if herr != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "database error"})
		return
	}
	if has {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "already configured"})
		return
	}
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := decodeJSON(r, &req); err != nil || len([]rune(req.Password)) < 6 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "password must be at least 6 characters"})
		return
	}
	if err := s.auth.SetupAdmin(req.Username, req.Password); err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") || strings.Contains(strings.ToLower(err.Error()), "constraint") {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "already configured"})
			return
		}
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	user := strings.TrimSpace(req.Username)
	if user == "" {
		user = "admin"
	}
	_ = s.st.AddAudit("AUTH", "Initial admin account created: "+user)
	s.auth.SetSessionForRequest(w, r, user)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleAuthLogin(w http.ResponseWriter, r *http.Request) {
	if !s.auth.IsAllowedOrigin(r) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "cross-origin request blocked"})
		return
	}
	ip := canonicalClientIP(r.RemoteAddr)
	if !s.loginRL.allow(ip) {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "too many login attempts — wait a minute"})
		return
	}
	select {
	case s.loginSem <- struct{}{}:
		defer func() { <-s.loginSem }()
	default:
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "authentication busy — retry shortly"})
		return
	}
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request"})
		return
	}
	if !s.auth.VerifyLogin(req.Username, req.Password) {
		_ = s.st.AddAudit("AUTH", fmt.Sprintf("Failed login attempt from %s", ip))
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid credentials"})
		return
	}
	user := strings.TrimSpace(req.Username)
	if user == "" {
		user = "admin"
	}
	_ = s.st.AddAudit("AUTH", fmt.Sprintf("Admin login: %s from %s", user, ip))
	s.auth.SetSessionForRequest(w, r, user)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleOverview(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.st.GetConfig()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	host := s.mon.SampleHost(cfg.WANIFace)
	devs, derr := s.st.ListDevices()
	if derr != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": derr.Error()})
		return
	}
	online, throttled, blocked := 0, 0, 0
	var dailySum float64
	var onlineMACs map[string]bool
	var onlineCutoff int64
	if !s.demo {
		onlineMACs = netos.OnlineMACs("", time.Now())
		onlineCutoff = time.Now().Add(-15 * time.Minute).Unix()
	}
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
		} else if onlineMACs[strings.ToLower(devs[i].MAC)] || (devs[i].LastSeen > 0 && devs[i].LastSeen >= onlineCutoff) {
			devs[i].Online = true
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
	var shutCh <-chan struct{}
	if s.shutdownCtx != nil {
		shutCh = s.shutdownCtx.Done()
		select {
		case <-shutCh:
			return
		default:
		}
	}
	s.wsMu.Lock()
	if s.wsCount >= 16 {
		s.wsMu.Unlock()
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "too many live telemetry streams"})
		return
	}
	s.wsCount++
	s.wsMu.Unlock()
	defer func() {
		s.wsMu.Lock()
		s.wsCount--
		s.wsMu.Unlock()
	}()

	conn, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	conn.SetReadLimit(4096)
	_ = conn.SetReadDeadline(time.Now().Add(60 * time.Second))
	conn.SetPongHandler(func(string) error {
		return conn.SetReadDeadline(time.Now().Add(60 * time.Second))
	})
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	}()
	t := time.NewTicker(2 * time.Second)
	pingT := time.NewTicker(20 * time.Second)
	defer t.Stop()
	defer pingT.Stop()
	tickCount := 0
	for {
		select {
		case <-shutCh:
			_ = conn.WriteControl(
				websocket.CloseMessage,
				websocket.FormatCloseMessage(websocket.CloseGoingAway, "server shutting down"),
				time.Now().Add(300*time.Millisecond),
			)
			return
		case <-done:
			return
		case <-pingT.C:
			if _, ok := s.auth.IsAuthenticated(r); !ok {
				return
			}
			_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
			if err := conn.WriteMessage(websocket.PingMessage, nil); err != nil {
				return
			}
		case <-t.C:
			tickCount++
			if tickCount%15 == 0 {
				if _, ok := s.auth.IsAuthenticated(r); !ok {
					return
				}
			}
			cfg, _ := s.st.GetConfig()
			hm := s.mon.SampleHost(cfg.WANIFace)
			revActive, revRem := s.guard.Status()
			_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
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
}

func (s *Server) handleInterfaces(w http.ResponseWriter, r *http.Request) {
	cfg, _ := s.st.GetConfig()
	list := s.mon.ListInterfaces(cfg.WANIFace, cfg.LANIFace)
	if list == nil {
		list = []netos.IFaceStat{}
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleGetConfig(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.st.GetConfig()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, cfg)
}

var allowedAppBlocks = map[string]bool{"youtube": true, "social": true, "gaming": true, "adult": true}

func (s *Server) handlePutConfig(w http.ResponseWriter, r *http.Request) {
	prev, err := s.st.GetConfig()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	cfg := prev
	if err := decodeJSON(r, &cfg); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if err := netos.ValidateModeConfig(cfg, s.demo); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if cfg.AdminMAC != "" {
		if _, err := net.ParseMAC(strings.TrimSpace(cfg.AdminMAC)); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid admin MAC address"})
			return
		}
	}
	for _, u := range cfg.DNSUpstream {
		if ip := net.ParseIP(strings.TrimSpace(u)); ip == nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": fmt.Sprintf("invalid DNS upstream IP: %s", u)})
			return
		}
	}
	for _, app := range cfg.AppBlocks {
		if !allowedAppBlocks[strings.ToLower(strings.TrimSpace(app))] {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": fmt.Sprintf("unknown app block category: %s", app)})
			return
		}
	}
	if cfg.GlobalDLMbps < 0 || cfg.GlobalDLMbps > 10000 || cfg.GlobalULMbps < 0 || cfg.GlobalULMbps > 10000 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "global bandwidth cap must be 0–10000 Mbps"})
		return
	}
	if err := s.st.SaveConfig(cfg); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	s.guard.Confirm()
	if _, err := s.applier.ApplyFromStore(s.st.ExportBundle, s.demo, false); err != nil {
		_ = s.st.SetPending("config apply failed")
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	_ = s.st.ClearPending()
	_, _ = s.st.SaveRevision("Updated server & policy settings")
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
	prevBundle, err := s.st.ExportBundle()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	cfg := prevBundle.Config
	cfg.Mode = req.Mode
	if strings.TrimSpace(req.WANIFace) != "" {
		cfg.WANIFace = strings.TrimSpace(req.WANIFace)
	}
	if strings.TrimSpace(req.LANIFace) != "" {
		cfg.LANIFace = strings.TrimSpace(req.LANIFace)
	}
	if strings.TrimSpace(req.LANCIDR) != "" {
		cfg.LANCIDR = strings.TrimSpace(req.LANCIDR)
		if ip, _, perr := net.ParseCIDR(cfg.LANCIDR); perr == nil && ip.To4() != nil {
			cfg.LANIP = ip.To4().String()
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
	prevRev, rerr := s.st.SaveRevision("Pre-mode switch backup")
	if rerr != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": rerr.Error()})
		return
	}
	if serr := s.st.SaveConfig(cfg); serr != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": serr.Error()})
		return
	}
	if _, err := s.applier.ApplyFromStore(s.st.ExportBundle, s.demo, true); err != nil {
		_ = s.st.RestoreRevision(prevRev)
		if _, rbErr := s.applier.ApplyDiff(prevBundle, s.demo, true); rbErr != nil {
			log.Printf("portixosd: mode rollback apply error: %v", rbErr)
		}
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error(), "detail": "Previous gateway mode was restored automatically."})
		return
	}
	if req.Mode == "host" || !req.AutoRevert {
		s.guard.Confirm()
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
	if ok {
		_, _ = s.st.SaveRevision("Confirmed live gateway configuration")
		_ = s.st.AddAudit("CONFIG", "Confirmed active gateway policy (auto-revert disarmed)")
	}
	writeJSON(w, http.StatusOK, map[string]bool{"confirmed": ok})
}

func (s *Server) handleSafeReset(w http.ResponseWriter, r *http.Request) {
	s.guard.Confirm()
	prev, err := s.st.GetConfig()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	cfg := prev
	cfg.Mode = "host"
	b, berr := s.st.ExportBundle()
	if berr != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": berr.Error()})
		return
	}
	b.Config = cfg
	if _, err := s.applier.ApplyDiff(b, s.demo, true); err != nil {
		// Save host mode only if kernel apply succeeded, otherwise return clean error!
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if err := s.st.SaveConfig(cfg); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	_ = s.st.ClearPending()
	_, _ = s.st.SaveRevision("Safe Reset -> Host Only mode")
	_ = s.st.AddAudit("CONFIG", "Safe Reset executed — reverted cleanly to Host Only mode")
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleDiff(w http.ResponseWriter, r *http.Request) {
	cur, err := s.st.ExportBackup()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	revs, err := s.st.ListRevisions(true)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	var prev store.ConfigBundle
	if len(revs) > 0 {
		_ = json.Unmarshal([]byte(revs[0].Snapshot), &prev)
	}
	writeJSON(w, http.StatusOK, map[string]any{"diff": netos.ComputeConfigDiff(prev, cur)})
}

func (s *Server) handleCommit(w http.ResponseWriter, r *http.Request) {
	if _, err := s.applier.ApplyFromStore(s.st.ExportBundle, s.demo, true); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	revID, err := s.st.SaveRevision("Committed policy changes")
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	_ = s.st.ClearPending()
	_ = s.st.AddAudit("CONFIG", fmt.Sprintf("Committed atomic nftables + tc ruleset (Revision #%d)", revID))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "revision": revID})
}

func (s *Server) handleRevisions(w http.ResponseWriter, r *http.Request) {
	revs, err := s.st.ListRevisions(false)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, revs)
}

func (s *Server) handleRollback(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid revision id"})
		return
	}
	prevBundle, err := s.st.ExportBackup()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	prevRaw, _ := json.Marshal(prevBundle)
	if err := s.st.RestoreRevision(id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "revision not found"})
			return
		}
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if _, err := s.applier.ApplyFromStore(s.st.ExportBundle, s.demo, true); err != nil {
		_ = s.st.RestoreBundleJSON(string(prevRaw), "")
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	s.guard.Confirm()
	if gc, gerr := s.st.GetGuestConfig(); gerr == nil {
		cfg, _ := s.st.GetConfig()
		_ = netos.ApplyGuestAP(gc, s.demo, cfg.LANIFace, cfg.WANIFace)
	}
	_ = s.st.ClearPending()
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleExportBackup(w http.ResponseWriter, r *http.Request) {
	b, err := s.st.ExportBackup()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Disposition", "attachment; filename=portix-server-backup.json")
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(b)
}

func (s *Server) handleListDevices(w http.ResponseWriter, r *http.Request) {
	devs, err := s.st.ListDevices()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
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
	} else {
		online := netos.OnlineMACs("", time.Now())
		cutoff := time.Now().Add(-15 * time.Minute).Unix()
		for i := range devs {
			if online[strings.ToLower(devs[i].MAC)] || (devs[i].LastSeen > 0 && devs[i].LastSeen >= cutoff) {
				devs[i].Online = true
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
	macRaw := strings.TrimSpace(r.PathValue("mac"))
	hw, err := net.ParseMAC(macRaw)
	if err != nil || len(hw) != 6 || bytes.Equal(hw, make([]byte, 6)) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid MAC address"})
		return
	}
	d.MAC = strings.ToLower(hw.String())
	prev, prevErr := s.st.GetDevice(d.MAC)
	if prevErr == nil {
		if d.Hostname == "" {
			d.Hostname = prev.Hostname
		}
		if d.LastSeen == 0 {
			d.LastSeen = prev.LastSeen
		}
	}
	if d.IP != "" {
		if ip := net.ParseIP(strings.TrimSpace(d.IP)); ip == nil || ip.To4() == nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid IPv4 address"})
			return
		}
		d.IP = strings.TrimSpace(d.IP)
	}
	if d.DLMbps < 0 || d.DLMbps > 10000 || d.ULMbps < 0 || d.ULMbps > 10000 || d.BurstMbps < 0 || d.BurstMbps > 10000 || d.DailyQuotaMB < 0 || d.DailyQuotaMB > 10485760 || d.MonthlyQuotaMB < 0 || d.MonthlyQuotaMB > 104857600 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "limits or quotas out of allowed bounds"})
		return
	}
	if d.VLANID != 0 && (d.VLANID < 1 || d.VLANID > 4094) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "VLAN ID must be 1-4094"})
		return
	}
	switch d.QoSTier {
	case "", "high", "normal", "low", "bulk":
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid QoS tier"})
		return
	}
	switch d.QuotaAction {
	case "", "throttle_1m", "block", "alert":
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid quota action"})
		return
	}
	if d.IsAdmin && (d.Blocked || d.PauseUntil > 0) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "cannot block or pause admin device"})
		return
	}
	if d.Vendor == "" {
		d.Vendor = netos.LookupVendor(d.MAC)
	}
	_ = s.st.ClearDeletedMAC(d.MAC)
	if err := s.st.UpsertDevice(d); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if !s.demo && (d.Blocked || d.PauseUntil > time.Now().Unix()) {
		netos.FlushConntrack(d.IP)
		if prevErr == nil && prev.IP != "" && prev.IP != d.IP {
			netos.FlushConntrack(prev.IP)
		}
	}
	_ = s.st.AddAudit("LIMIT", fmt.Sprintf("Policy updated for %s (%s): %d/%d Mbps, daily quota %d MB", d.Name, d.MAC, d.DLMbps, d.ULMbps, d.DailyQuotaMB))
	s.reapplyPolicyAsync()
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handlePauseDevice(w http.ResponseWriter, r *http.Request) {
	mac := r.PathValue("mac")
	var req struct {
		Minutes int `json:"minutes"`
	}
	if err := decodeOptionalJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON payload"})
		return
	}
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
		if req.Minutes > 10080 {
			req.Minutes = 10080
		}
		// Keep UI/backend consistent: timed Pause clears permanent Block so resuming restores access cleanly.
		d.Blocked = false
		d.PauseUntil = time.Now().Add(time.Duration(req.Minutes) * time.Minute).Unix()
		if !s.demo {
			netos.FlushConntrack(d.IP)
		}
	}
	if err := s.st.UpsertDevice(d); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	s.reapplyPolicyAsync()
	_ = s.st.AddAudit("DROP", fmt.Sprintf("Paused %s for %d min", d.Name, req.Minutes))
	writeJSON(w, http.StatusOK, d)
}

func (s *Server) handleDeleteDevice(w http.ResponseWriter, r *http.Request) {
	mac := r.PathValue("mac")
	d, err := s.st.GetDevice(mac)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "device not found"})
			return
		}
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if d.IsAdmin {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "cannot delete admin device"})
		return
	}
	if d.IP != "" && !s.demo {
		netos.FlushConntrack(d.IP)
	}
	if err := s.st.DeleteDevice(mac); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	s.reapplyPolicyAsync()
	_ = s.st.AddAudit("CONFIG", "Removed device policy "+mac)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleListACL(w http.ResponseWriter, r *http.Request) {
	list, err := s.st.ListACLRules()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func isValidACLEndpoint(raw string, isDst bool, chain string) bool {
	s := strings.TrimSpace(raw)
	sl := strings.ToLower(s)
	if s == "" || sl == "any" || sl == "rfc1918" {
		return true
	}
	if !isDst && sl == "admin" {
		return true
	}
	if isDst && sl == "self" {
		return true
	}
	if net.ParseIP(s) != nil {
		return true
	}
	if _, _, err := net.ParseCIDR(s); err == nil {
		return true
	}
	if strings.HasPrefix(sl, "vlan:") {
		if isDst && strings.EqualFold(chain, "INPUT") {
			return false
		}
		if id, err := strconv.Atoi(strings.TrimPrefix(sl, "vlan:")); err == nil && id >= 1 && id <= 4094 {
			return true
		}
	}
	return false
}

func (s *Server) handleSaveACL(w http.ResponseWriter, r *http.Request) {
	var rule store.ACLRule
	if err := decodeJSON(r, &rule); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if idStr := r.PathValue("id"); idStr != "" {
		id, err := strconv.ParseInt(idStr, 10, 64)
		if err != nil || id <= 0 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid ACL rule id"})
			return
		}
		rule.ID = id
	}
	rule.Chain = strings.ToUpper(strings.TrimSpace(rule.Chain))
	if rule.Chain != "INPUT" && rule.Chain != "FWD" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "chain must be INPUT or FWD"})
		return
	}
	rule.Action = strings.ToUpper(strings.TrimSpace(rule.Action))
	if rule.Action != "ALLOW" && rule.Action != "DROP" && rule.Action != "LIMIT" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "action must be ALLOW, DROP, or LIMIT"})
		return
	}
	rule.Proto = strings.ToLower(strings.TrimSpace(rule.Proto))
	if rule.Proto == "" {
		rule.Proto = "any"
	}
	if rule.Proto != "any" && rule.Proto != "tcp" && rule.Proto != "udp" && rule.Proto != "icmp" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "proto must be any, tcp, udp, or icmp"})
		return
	}
	if !isValidACLEndpoint(rule.Src, false, rule.Chain) || !isValidACLEndpoint(rule.Dst, true, rule.Chain) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid ACL source or destination address/selector"})
		return
	}
	if strings.TrimSpace(rule.DstPort) != "" {
		if rule.Proto != "tcp" && rule.Proto != "udp" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "destination ports require tcp or udp protocol"})
			return
		}
		norm, ok := netos.ParseSafePortList(rule.DstPort)
		if !ok {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid destination port list (use 1-65535, e.g. 22,8443 or 8000-8100)"})
			return
		}
		rule.DstPort = norm
	}
	id, err := s.st.UpsertACLRule(rule)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "rule not found or locked"})
			return
		}
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	_ = s.st.SetPending("acl changed")
	_ = s.st.AddAudit("CONFIG", fmt.Sprintf("ACL #%d (%s %s %s -> %s)", rule.Num, rule.Action, rule.Proto, rule.Src, rule.Dst))
	writeJSON(w, http.StatusOK, map[string]any{"id": id})
}

func (s *Server) handleDeleteACL(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid ACL rule id"})
		return
	}
	if err := s.st.DeleteACLRule(id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "rule not found or locked"})
			return
		}
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	_ = s.st.SetPending("acl deleted")
	_ = s.st.AddAudit("CONFIG", fmt.Sprintf("Deleted ACL rule #%d", id))
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleListVLANs(w http.ResponseWriter, r *http.Request) {
	v, err := s.st.ListVLANs()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (s *Server) handleSaveVLAN(w http.ResponseWriter, r *http.Request) {
	var v store.VLAN
	if err := decodeJSON(r, &v); err != nil || v.ID < 1 || v.ID > 4094 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid VLAN id (1-4094)"})
		return
	}
	if v.Parent == "" || !netos.IsSafeIFace(v.Parent) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "valid VLAN parent interface is required"})
		return
	}
	if v.ID > 1 && len(fmt.Sprintf("%s.%d", v.Parent, v.ID)) > 15 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "VLAN interface name exceeds 15 characters"})
		return
	}
	if v.RateMbps < 0 || v.RateMbps > 10000 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "VLAN rate must be 0-10000 Mbps"})
		return
	}
	ip, ipn, err := net.ParseCIDR(strings.TrimSpace(v.CIDR))
	if err != nil || ip.To4() == nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "valid IPv4 VLAN CIDR is required"})
		return
	}
	var s4, e4 net.IP
	if v.DHCPStart != "" {
		s4 = net.ParseIP(strings.TrimSpace(v.DHCPStart)).To4()
		if s4 == nil || !ipn.Contains(s4) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "VLAN DHCP start must be inside CIDR"})
			return
		}
	}
	if v.DHCPEnd != "" {
		e4 = net.ParseIP(strings.TrimSpace(v.DHCPEnd)).To4()
		if e4 == nil || !ipn.Contains(e4) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "VLAN DHCP end must be inside CIDR"})
			return
		}
	}
	if s4 != nil && e4 != nil && bytes.Compare(s4, e4) > 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "VLAN DHCP start must be <= DHCP end"})
		return
	}
	if err := s.st.SaveVLAN(v); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	_ = s.st.SetPending("vlan updated")
	_ = s.st.AddAudit("CONFIG", fmt.Sprintf("Saved VLAN %d (%s, %s)", v.ID, v.Name, v.CIDR))
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleDeleteVLAN(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil || id <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid VLAN id"})
		return
	}
	if err := s.st.DeleteVLAN(id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "VLAN not found"})
			return
		}
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	_ = s.st.SetPending("vlan deleted")
	_ = s.st.AddAudit("CONFIG", fmt.Sprintf("Deleted VLAN %d", id))
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleListNAT(w http.ResponseWriter, r *http.Request) {
	list, err := s.st.ListPortForwards()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleSaveNAT(w http.ResponseWriter, r *http.Request) {
	var pf store.PortForward
	if err := decodeJSON(r, &pf); err != nil || pf.ExtPort <= 0 || pf.ExtPort > 65535 || pf.IntPort <= 0 || pf.IntPort > 65535 || pf.ID < 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid port forward (ports 1-65535)"})
		return
	}
	if ip := net.ParseIP(strings.TrimSpace(pf.IntIP)); ip == nil || ip.To4() == nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid internal IPv4 address"})
		return
	}
	pf.Proto = strings.ToLower(strings.TrimSpace(pf.Proto))
	if pf.Proto != "tcp" && pf.Proto != "udp" && pf.Proto != "both" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "protocol must be tcp, udp, or both"})
		return
	}
	if err := s.st.SavePortForward(pf); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "port forward not found"})
			return
		}
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	_ = s.st.SetPending("nat updated")
	_ = s.st.AddAudit("CONFIG", fmt.Sprintf("Saved NAT %s (%s %d -> %s:%d)", pf.Name, pf.Proto, pf.ExtPort, pf.IntIP, pf.IntPort))
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleDeleteNAT(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid port forward id"})
		return
	}
	if err := s.st.DeletePortForward(id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "port forward not found"})
			return
		}
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	_ = s.st.SetPending("nat deleted")
	_ = s.st.AddAudit("CONFIG", fmt.Sprintf("Deleted NAT rule #%d", id))
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleListDNS(w http.ResponseWriter, r *http.Request) {
	list, err := s.st.ListDNSRules()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleSaveDNS(w http.ResponseWriter, r *http.Request) {
	var dr store.DNSRule
	if err := decodeJSON(r, &dr); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if !netos.IsSafeDomain(dr.Domain) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid domain name (use e.g. ads.example.com)"})
		return
	}
	dr.Action = strings.ToLower(strings.TrimSpace(dr.Action))
	if dr.Action == "" {
		dr.Action = "block"
	}
	if dr.Action != "block" && dr.Action != "allow" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "action must be block or allow"})
		return
	}
	dr.Domain = strings.ToLower(strings.TrimSpace(dr.Domain))
	if err := s.st.SaveDNSRule(dr); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	_ = s.st.AddAudit("DNS", fmt.Sprintf("Saved DNS %s rule: %s", dr.Action, dr.Domain))
	s.reapplyPolicyAsync()
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleDeleteDNS(w http.ResponseWriter, r *http.Request) {
	dom := r.PathValue("domain")
	if err := s.st.DeleteDNSRule(dom); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	_ = s.st.AddAudit("DNS", "Deleted DNS rule: "+dom)
	s.reapplyPolicyAsync()
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleWifiStatus(w http.ResponseWriter, r *http.Request) {
	cfg, _ := s.st.GetConfig()
	rescan := r.URL.Query().Get("rescan") == "1" || r.URL.Query().Get("rescan") == "true"
	writeJSON(w, http.StatusOK, netos.WifiStatusWithRescan(cfg.WifiInetFailover, rescan, s.demo))
}

func (s *Server) handleWifiConnect(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SSID        string `json:"ssid"`
		Password    string `json:"password"`
		Priority    *int   `json:"priority"`
		Hidden      bool   `json:"hidden"`
		AutoConnect bool   `json:"auto_connect"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	prio := 50
	if req.Priority != nil {
		prio = *req.Priority
	}
	if prio < 0 || prio > 999 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "priority must be 0-999"})
		return
	}
	if err := netos.WifiSaveAndConnect(req.SSID, req.Password, prio, req.Hidden, req.AutoConnect, s.demo); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	_ = s.st.AddAudit("WIFI", fmt.Sprintf("Saved & connected Wi-Fi %s (priority %d)", netos.SanitizeSSID(req.SSID), prio))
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
	if req.Priority < 0 || req.Priority > 999 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "priority must be 0-999"})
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
	id, act := r.PathValue("id"), r.PathValue("action")
	if err := netos.DockerAction(id, act, s.demo); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	_ = s.st.AddAudit("SERVER", fmt.Sprintf("Docker %s -> %s", id, act))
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
	_ = http.NewResponseController(w).Flush()
}

func (s *Server) handleGetTunnels(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, netos.GetTunnelOverview(s.demo))
}

func (s *Server) handleTunnelAction(w http.ResponseWriter, r *http.Request) {
	id, action := r.PathValue("id"), r.PathValue("action")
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
	list, err := s.st.ListAudit(100)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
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
	writeJSON(w, http.StatusOK, map[string]any{"output": out, "ok": err == nil})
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
		code := http.StatusBadRequest
		if errors.Is(err, netos.ErrInstallBusy) {
			code = http.StatusConflict
		}
		writeJSON(w, code, map[string]string{"error": err.Error()})
		return
	}
	_ = s.st.AddAudit("INSTALL", fmt.Sprintf("Started OS installation to %s (%s, %s)", req.Disk, req.Scheme, req.Profile))
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleInstallerReboot(w http.ResponseWriter, r *http.Request) {
	if err := netos.ApplyPowerSetting("reboot", "now", s.demo); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	_ = s.st.AddAudit("INSTALL", "Initiated reboot from Live ISO installer")
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	_ = http.NewResponseController(w).Flush()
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
	if err := netos.KillFlow(req.Src, req.Dst, s.demo); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleGetGuest(w http.ResponseWriter, r *http.Request) {
	gc, err := s.st.GetGuestConfig()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	sessions, err := s.st.ListGuestSessions(100)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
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
	gc.SSID = netos.SanitizeSSID(gc.SSID)
	if gc.SSID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid Guest SSID"})
		return
	}
	if !netos.IsSafeIFace(gc.Iface) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid Guest Wi-Fi interface name"})
		return
	}
	if ip, ipn, err := net.ParseCIDR(gc.SubnetCIDR); err != nil || ip.To4() == nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid Guest subnet CIDR"})
		return
	} else {
		if gw := net.ParseIP(gc.GatewayIP).To4(); gw == nil || !ipn.Contains(gw) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Guest gateway IP must fall inside subnet CIDR"})
			return
		}
	}
	if gc.DefaultDLMbps < 1 || gc.DefaultDLMbps > 1000 || gc.DefaultULMbps < 1 || gc.DefaultULMbps > 1000 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "guest speed caps must be 1–1000 Mbps"})
		return
	}
	if gc.DefaultQuotaMB < 0 || gc.DefaultQuotaMB > 1048576 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "guest data cap must be 0–1048576 MB"})
		return
	}
	if gc.DefaultMins < 1 || gc.DefaultMins > 10080 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "guest duration must be 1–10080 minutes"})
		return
	}
	cfg, _ := s.st.GetConfig()
	if gc.Enabled {
		if err := netos.ValidateGuestTarget(gc, cfg.LANIFace, cfg.WANIFace); err != nil && !s.demo {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
	}
	prevGC, _ := s.st.GetGuestConfig()
	if err := s.st.SaveGuestConfig(gc); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if err := netos.ApplyGuestAP(gc, s.demo, cfg.LANIFace, cfg.WANIFace); err != nil {
		_ = s.st.SaveGuestConfig(prevGC)
		_ = netos.ApplyGuestAP(prevGC, s.demo, cfg.LANIFace, cfg.WANIFace)
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	s.reapplyPolicyAsync()
	_ = s.st.AddAudit("GUEST", fmt.Sprintf("Updated Guest AP (%s, enabled=%v, mode=%s)", gc.SSID, gc.Enabled, gc.ApprovalMode))
	writeJSON(w, http.StatusOK, gc)
}

func (s *Server) handleGuestAction(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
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
		if g.Status != "pending" {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "only pending requests can be approved"})
			return
		}
		mins := gc.DefaultMins
		if mins <= 0 || mins > 10080 {
			mins = 120
		}
		exp := time.Now().Add(time.Duration(mins) * time.Minute).Unix()
		if err := s.st.UpdateGuestStatus(id, "active", exp, ""); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		_ = s.st.AddAudit("GUEST", fmt.Sprintf("Approved guest %s (%s)", g.Name, g.IP))
	case "deny":
		if g.Status != "pending" {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "only pending requests can be denied"})
			return
		}
		if err := s.st.UpdateGuestStatus(id, "denied", 0, "denied_by_admin"); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		_ = s.st.AddAudit("GUEST", fmt.Sprintf("Denied guest %s (%s)", g.Name, g.IP))
	case "kick":
		if g.Status != "active" {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "only active sessions can be kicked"})
			return
		}
		if err := s.st.UpdateGuestStatus(id, "kicked", 0, "kicked_by_admin"); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		if !s.demo {
			netos.FlushConntrack(g.IP)
		}
		_ = s.st.AddAudit("GUEST", fmt.Sprintf("Kicked guest %s (%s)", g.Name, g.IP))
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unknown action"})
		return
	}
	s.reapplyPolicyAsync()
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleGetAdblock(w http.ResponseWriter, r *http.Request) {
	cfg, _ := s.st.GetConfig()
	apps := cfg.AppBlocks
	if apps == nil {
		apps = []string{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":      netos.GetAdblockStatus(cfg.DNSAdblock, s.demo),
		"app_blocks":  apps,
		"safe_search": cfg.SafeSearch,
	})
}

func (s *Server) handleUpdateAdblock(w http.ResponseWriter, r *http.Request) {
	var req struct {
		URL string `json:"url"`
	}
	if err := decodeOptionalJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON payload"})
		return
	}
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
	if err := decodeOptionalJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON payload"})
		return
	}
	until := netos.PauseAdblock(req.Minutes)
	_ = s.st.AddAudit("DNS", fmt.Sprintf("Adblock pause set (%d min)", req.Minutes))
	s.reapplyPolicyAsync()
	writeJSON(w, http.StatusOK, map[string]any{"paused_until": until})
}

func (s *Server) handleWatchdog(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.watchdog.Status())
}

func (s *Server) handleGetAlerts(w http.ResponseWriter, r *http.Request) {
	ac, err := s.st.GetAlertsConfig()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, netos.MaskAlerts(ac))
}

func (s *Server) handleSaveAlerts(w http.ResponseWriter, r *http.Request) {
	var ac store.AlertsConfig
	if err := decodeJSON(r, &ac); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if wh := strings.TrimSpace(ac.DiscordWebhook); wh != "" && !netos.IsAllowedDiscordWebhook(wh) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "discord webhook must be an https://discord.com/api/webhooks/<id>/<token> URL"})
		return
	}
	if tok := strings.TrimSpace(ac.TelegramToken); tok != "" && !netos.IsValidTelegramToken(tok) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid Telegram bot token format"})
		return
	}
	if cid := strings.TrimSpace(ac.TelegramChatID); cid != "" && !netos.IsValidTelegramChatID(cid) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid Telegram chat ID format"})
		return
	}
	if err := s.st.SaveAlertsConfig(ac); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	saved, _ := s.st.GetAlertsConfig()
	_ = s.st.AddAudit("CONFIG", fmt.Sprintf("Updated alerts config (enabled=%v, discord=%v, telegram=%v)", saved.Enabled, saved.HasDiscord, saved.HasTelegram))
	writeJSON(w, http.StatusOK, netos.MaskAlerts(saved))
}

func (s *Server) handleTestAlerts(w http.ResponseWriter, r *http.Request) {
	ac, err := s.st.GetAlertsConfig()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if !ac.HasDiscord && !ac.HasTelegram {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "configure a Discord webhook or Telegram bot token first"})
		return
	}
	ac.Enabled = true
	if err := netos.SendAlertWebhook(ac, "test", "Test Alert", fmt.Sprintf("PortixOS Server %s webhooks are working!", netos.ReleaseCodename), s.demo); err != nil {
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
