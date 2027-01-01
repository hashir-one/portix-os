package tunnel

import (
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Muhammedhashirm009/portix/internal/database"
	"github.com/Muhammedhashirm009/portix/internal/svc"
)

// Watchdog monitors tunnel health and performs safe, non-destructive recovery.
// It NEVER automatically deletes or recreates Cloudflare tunnels; fatal auth/404
// conditions raise needs_repair alerts for explicit user-confirmed repair.
type Watchdog struct {
	manager       *Manager
	checkInterval time.Duration
	maxRestarts   int
	stopCh        chan struct{}
	wg            sync.WaitGroup

	mu          sync.Mutex
	panelState  tunnelWatchState
	appsState   tunnelWatchState
	recoveryLog []RecoveryEvent
	lastChrony  time.Time
	stateCB     func(tunnelType, state, detail string)
}

type tunnelWatchState struct {
	failCount      int
	backoffStep    int
	nextRetryAt    time.Time
	lastRepair     time.Time
	lastState      string
	needsRepair    bool
	paused         bool
	lastAlertError string
}

// RecoveryEvent records a recovery or diagnostic transition event.
type RecoveryEvent struct {
	TunnelType string    `json:"tunnel_type"`
	Level      int       `json:"level"`
	Reason     string    `json:"reason"`
	Success    bool      `json:"success"`
	Timestamp  time.Time `json:"timestamp"`
}

// WatchdogStatus holds the current watchdog state.
type WatchdogStatus struct {
	Running          bool            `json:"running"`
	PanelFailCount   int             `json:"panel_fail_count"`
	AppsFailCount    int             `json:"apps_fail_count"`
	PanelState       string          `json:"panel_state"`
	AppsState        string          `json:"apps_state"`
	PanelNeedsRepair bool            `json:"panel_needs_repair"`
	AppsNeedsRepair  bool            `json:"apps_needs_repair"`
	PanelPaused      bool            `json:"panel_paused"`
	AppsPaused       bool            `json:"apps_paused"`
	LastPanelRepair  *time.Time      `json:"last_panel_repair,omitempty"`
	LastAppsRepair   *time.Time      `json:"last_apps_repair,omitempty"`
	RecentRecoveries []RecoveryEvent `json:"recent_recoveries"`
}

var (
	nowFunc         = time.Now
	chronyNudgeFunc = defaultChronyNudge
)

func defaultChronyNudge() {
	if _, err := exec.LookPath("chronyc"); err != nil {
		return
	}
	go func() {
		_ = exec.Command("chronyc", "burst", "4/4").Run()
		time.Sleep(3 * time.Second)
		_ = exec.Command("chronyc", "makestep").Run()
	}()
}

func NewWatchdog(mgr *Manager) *Watchdog {
	return &Watchdog{
		manager:       mgr,
		checkInterval: 30 * time.Second,
		maxRestarts:   5,
		stopCh:        make(chan struct{}),
		recoveryLog:   make([]RecoveryEvent, 0),
	}
}

func (w *Watchdog) Start() {
	w.wg.Add(1)
	go func() {
		defer w.wg.Done()
		log.Println("[watchdog] Tunnel health watchdog started")

		// Initial delay to let services start
		select {
		case <-time.After(15 * time.Second):
		case <-w.stopCh:
			return
		}

		ticker := time.NewTicker(w.checkInterval)
		defer ticker.Stop()

		for {
			select {
			case <-ticker.C:
				w.checkAndRecover()
			case <-w.stopCh:
				log.Println("[watchdog] Tunnel health watchdog stopped")
				return
			}
		}
	}()
}

func (w *Watchdog) Stop() {
	close(w.stopCh)
	w.wg.Wait()
}

// SetStateCallback registers a listener invoked (outside w.mu) on tunnel health evaluations.
func (w *Watchdog) SetStateCallback(cb func(tunnelType, state, detail string)) {
	w.mu.Lock()
	w.stateCB = cb
	w.mu.Unlock()
}

func (w *Watchdog) notifyState(tunnelType, state, detail string) {
	w.mu.Lock()
	cb := w.stateCB
	w.mu.Unlock()
	if cb != nil {
		cb(tunnelType, state, detail)
	}
}

// GetStatus returns a race-free snapshot of watchdog state.
func (w *Watchdog) GetStatus() WatchdogStatus {
	w.mu.Lock()
	defer w.mu.Unlock()

	status := WatchdogStatus{
		Running:          true,
		PanelFailCount:   w.panelState.failCount,
		AppsFailCount:    w.appsState.failCount,
		PanelState:       w.panelState.lastState,
		AppsState:        w.appsState.lastState,
		PanelNeedsRepair: w.panelState.needsRepair,
		AppsNeedsRepair:  w.appsState.needsRepair,
		PanelPaused:      w.panelState.paused,
		AppsPaused:       w.appsState.paused,
	}
	if !w.panelState.lastRepair.IsZero() {
		t := w.panelState.lastRepair
		status.LastPanelRepair = &t
	}
	if !w.appsState.lastRepair.IsZero() {
		t := w.appsState.lastRepair
		status.LastAppsRepair = &t
	}
	// Clone tail slice so callers never alias internal backing array.
	start := 0
	if len(w.recoveryLog) > 10 {
		start = len(w.recoveryLog) - 10
	}
	recent := make([]RecoveryEvent, len(w.recoveryLog)-start)
	copy(recent, w.recoveryLog[start:])
	status.RecentRecoveries = recent
	return status
}

func (w *Watchdog) checkAndRecover() {
	w.checkTunnel("panel", "portix-panel-tunnel")
	w.checkTunnel("apps", "portix-apps-tunnel")
}

// recoveryLevel decides which safe non-destructive watchdog escalation applies.
// 0 = wait grace (~90s); 1 = service restart; 2 = atomic config drift regen + restart.
// Automatic Level 3 tunnel deletion is intentionally disabled.
func recoveryLevel(failCount int) int {
	switch {
	case failCount < 3:
		return 0
	case failCount == 3:
		return 1
	default:
		return 2
	}
}

func backoffDuration(step int) time.Duration {
	switch step {
	case 0:
		return 2 * time.Minute
	case 1:
		return 5 * time.Minute
	default:
		return 15 * time.Minute
	}
}

func (w *Watchdog) statePtr(tunnelType string) *tunnelWatchState {
	if tunnelType == "panel" {
		return &w.panelState
	}
	return &w.appsState
}

func (w *Watchdog) tunnelConfigPath(tunnelType string) string {
	file := "portix-apps.yml"
	if tunnelType == "panel" {
		file = "portix-panel.yml"
	}
	dir := ""
	if w.manager != nil {
		w.manager.mu.RLock()
		dir = w.manager.configDir
		w.manager.mu.RUnlock()
	}
	if dir == "" {
		return file
	}
	return filepath.Join(dir, file)
}

func (w *Watchdog) checkTunnel(tunnelType, serviceName string) {
	// 1. Skip unconfigured tunnels (no YAML yet or empty file).
	cfgPath := w.tunnelConfigPath(tunnelType)
	if st, err := os.Stat(cfgPath); err != nil || st.Size() == 0 {
		w.mu.Lock()
		sp := w.statePtr(tunnelType)
		sp.lastState = "unconfigured"
		sp.failCount = 0
		sp.needsRepair = false
		sp.paused = false
		w.mu.Unlock()
		w.notifyState(tunnelType, "unconfigured", "")
		return
	}

	// 2. Respect explicit user pause marker (until Start/Restart or reboot).
	if IsTunnelPaused(serviceName) {
		w.mu.Lock()
		sp := w.statePtr(tunnelType)
		if sp.lastState != "paused" {
			log.Printf("[watchdog] %s tunnel is paused by user — skipping recovery", tunnelType)
		}
		sp.lastState = "paused"
		sp.paused = true
		sp.failCount = 0
		sp.backoffStep = 0
		sp.nextRetryAt = time.Time{}
		w.mu.Unlock()
		w.notifyState(tunnelType, "paused", "paused by user")
		return
	}

	mgr := svc.Default()
	if mgr.Mode() == "supervisor" && !mgr.IsEnabled(serviceName) {
		return
	}

	// 3. Probe process state AND /ready HTTP endpoint across ALL modes (OpenRC/systemd/supervisor).
	active, status := mgr.IsActive(serviceName)
	ready := false
	if active {
		ready = readyProbeFunc(serviceName)
	}
	if active && ready {
		w.mu.Lock()
		sp := w.statePtr(tunnelType)
		if sp.lastState != "" && sp.lastState != "connected" {
			log.Printf("[watchdog] %s tunnel recovered -> connected", tunnelType)
		}
		sp.failCount = 0
		sp.backoffStep = 0
		sp.nextRetryAt = time.Time{}
		sp.needsRepair = false
		sp.paused = false
		sp.lastAlertError = ""
		sp.lastState = "connected"
		w.mu.Unlock()
		w.notifyState(tunnelType, "connected", "")
		return
	}

	// 4. Clock skew guard (e.g. J5 Prime dead-battery boot at Jan 1 2016 before chrony sync).
	now := nowFunc()
	if now.Year() < 2024 {
		w.mu.Lock()
		sp := w.statePtr(tunnelType)
		shouldLog := sp.lastState != "clock_unsynced"
		sp.lastState = "clock_unsynced"
		shouldNudge := w.lastChrony.IsZero() || now.Sub(w.lastChrony) > time.Minute
		if shouldNudge {
			w.lastChrony = now
		}
		w.mu.Unlock()
		if shouldLog {
			log.Printf("[watchdog] %s tunnel waiting for NTP clock sync (year=%d)", tunnelType, now.Year())
		}
		if shouldNudge {
			chronyNudgeFunc()
		}
		w.notifyState(tunnelType, "clock_unsynced", fmt.Sprintf("year=%d", now.Year()))
		return
	}

	// 5. Network reachability guard: NEVER churn or restart tunnels while internet is down.
	if !internetProbeFunc() {
		w.mu.Lock()
		sp := w.statePtr(tunnelType)
		shouldLog := sp.lastState != "offline"
		sp.lastState = "offline"
		sp.paused = false
		w.mu.Unlock()
		if shouldLog {
			log.Printf("[watchdog] %s tunnel offline (no internet reachability) — waiting without restarting", tunnelType)
		}
		w.notifyState(tunnelType, "offline", "no internet reachability")
		return
	}

	// 6. Inspect current-run fatal auth / missing-tunnel errors (since latest "Starting tunnel").
	healthErr := checkTunnelServiceHealth(serviceName)
	if healthErr != "" && (strings.Contains(healthErr, "Unauthorized") || strings.Contains(healthErr, "Tunnel not found")) {
		w.mu.Lock()
		sp := w.statePtr(tunnelType)
		shouldAlert := !sp.needsRepair || sp.lastAlertError != healthErr
		sp.needsRepair = true
		sp.lastState = "needs_repair"
		sp.lastAlertError = healthErr
		sp.paused = false
		w.mu.Unlock()
		if shouldAlert {
			log.Printf("[watchdog] %s tunnel needs manual repair (auto-delete disabled): %s", tunnelType, healthErr)
			w.recordEvent(tunnelType, 3, "needs manual repair: "+healthErr, false)
		}
		w.notifyState(tunnelType, "needs_repair", healthErr)
		return
	}

	// 7. Process down or /ready != 200 while online & clock synced: safe bounded escalation.
	w.mu.Lock()
	sp := w.statePtr(tunnelType)
	sp.paused = false
	sp.failCount++
	failCount := sp.failCount
	level := recoveryLevel(failCount)
	reason := fmt.Sprintf("status=%s", status)
	if !ready && active {
		reason += ", /ready!=200"
	}
	if healthErr != "" {
		reason += ", error: " + healthErr
	}
	sp.lastState = "recovering"
	if failCount <= 3 || failCount%10 == 0 {
		log.Printf("[watchdog] %s tunnel unhealthy (count=%d): %s", tunnelType, failCount, reason)
	}
	if level == 0 {
		w.mu.Unlock()
		w.notifyState(tunnelType, "recovering", reason)
		return
	}
	if !sp.nextRetryAt.IsZero() && now.Before(sp.nextRetryAt) {
		w.mu.Unlock()
		w.notifyState(tunnelType, "recovering", reason)
		return
	}
	backoffStep := sp.backoffStep
	w.mu.Unlock()

	// Execute blocking actions WITHOUT holding w.mu.
	var success bool
	switch level {
	case 1:
		log.Printf("[watchdog] %s tunnel: Level 1 recovery — restarting service", tunnelType)
		err := mgr.Restart(serviceName)
		success = err == nil
		if err != nil {
			log.Printf("[watchdog] %s tunnel: restart failed: %v", tunnelType, err)
		}
	default:
		level = 2
		log.Printf("[watchdog] %s tunnel: Level 2 recovery — verifying config & restarting (no tunnel deletion)", tunnelType)
		if tunnelType == "apps" && w.manager != nil {
			w.manager.mu.Lock()
			if err := w.manager.regenerateConfig(); err != nil {
				log.Printf("[watchdog] %s tunnel: config regen failed: %v", tunnelType, err)
			}
			w.manager.mu.Unlock()
		}
		err := mgr.Restart(serviceName)
		success = err == nil
		if err != nil {
			log.Printf("[watchdog] %s tunnel: Level 2 restart failed: %v", tunnelType, err)
		}
	}

	if success && waitForTunnelReady(serviceName, 12*time.Second) {
		w.mu.Lock()
		sp := w.statePtr(tunnelType)
		sp.lastRepair = nowFunc()
		sp.failCount = 0
		sp.backoffStep = 0
		sp.nextRetryAt = time.Time{}
		sp.lastState = "connected"
		sp.needsRepair = false
		w.mu.Unlock()
		w.notifyState(tunnelType, "connected", "")
	} else {
		delay := backoffDuration(backoffStep)
		w.mu.Lock()
		sp := w.statePtr(tunnelType)
		sp.lastRepair = nowFunc()
		sp.backoffStep = backoffStep + 1
		sp.nextRetryAt = sp.lastRepair.Add(delay)
		w.mu.Unlock()
		w.notifyState(tunnelType, "recovering", reason)
		log.Printf("[watchdog] %s tunnel: next recovery backoff %s", tunnelType, delay)
	}

	w.recordEvent(tunnelType, level, reason, success)
}

func (w *Watchdog) recordEvent(tunnelType string, level int, reason string, success bool) {
	w.mu.Lock()
	event := RecoveryEvent{
		TunnelType: tunnelType,
		Level:      level,
		Reason:     reason,
		Success:    success,
		Timestamp:  nowFunc(),
	}
	w.recoveryLog = append(w.recoveryLog, event)
	if len(w.recoveryLog) > 100 {
		w.recoveryLog = w.recoveryLog[len(w.recoveryLog)-100:]
	}
	w.mu.Unlock()

	if database.DB() != nil {
		database.DB().Exec(
			"INSERT INTO tunnel_recovery_log (tunnel_type, recovery_level, reason, success) VALUES (?, ?, ?, ?)",
			tunnelType, level, reason, success,
		)
	}
}
