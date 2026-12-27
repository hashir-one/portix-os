package tunnel

import (
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/Muhammedhashirm009/portix/internal/database"
	"github.com/Muhammedhashirm009/portix/internal/svc"
)

// Watchdog monitors tunnel health and auto-recovers
type Watchdog struct {
	manager       *Manager
	checkInterval time.Duration
	maxRestarts   int
	stopCh        chan struct{}
	wg            sync.WaitGroup

	mu              sync.Mutex
	panelFailCount  int
	appsFailCount   int
	lastPanelRepair time.Time
	lastAppsRepair  time.Time
	recoveryLog     []RecoveryEvent
}

// RecoveryEvent records a recovery action
type RecoveryEvent struct {
	TunnelType    string    `json:"tunnel_type"`
	Level         int       `json:"level"`
	Reason        string    `json:"reason"`
	Success       bool      `json:"success"`
	Timestamp     time.Time `json:"timestamp"`
}

// WatchdogStatus holds the current watchdog state
type WatchdogStatus struct {
	Running          bool            `json:"running"`
	PanelFailCount   int             `json:"panel_fail_count"`
	AppsFailCount    int             `json:"apps_fail_count"`
	LastPanelRepair  *time.Time      `json:"last_panel_repair,omitempty"`
	LastAppsRepair   *time.Time      `json:"last_apps_repair,omitempty"`
	RecentRecoveries []RecoveryEvent `json:"recent_recoveries"`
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

func (w *Watchdog) GetStatus() WatchdogStatus {
	w.mu.Lock()
	defer w.mu.Unlock()

	status := WatchdogStatus{
		Running:        true,
		PanelFailCount: w.panelFailCount,
		AppsFailCount:  w.appsFailCount,
	}
	if !w.lastPanelRepair.IsZero() {
		t := w.lastPanelRepair
		status.LastPanelRepair = &t
	}
	if !w.lastAppsRepair.IsZero() {
		t := w.lastAppsRepair
		status.LastAppsRepair = &t
	}
	// Return last 10 events
	start := 0
	if len(w.recoveryLog) > 10 {
		start = len(w.recoveryLog) - 10
	}
	status.RecentRecoveries = w.recoveryLog[start:]
	return status
}

func (w *Watchdog) checkAndRecover() {
	w.checkTunnel("panel", "portix-panel-tunnel")
	w.checkTunnel("apps", "portix-apps-tunnel")
}

// recoveryLevel decides which watchdog escalation tier applies for a given failure count.
// Counts 1-2 wait for transient blips (~90s grace); 3 = Level 1 restart; 4-5 = Level 2 regen+restart; 6+ = Level 3 API repair.
func recoveryLevel(failCount int) int {
	switch {
	case failCount < 3:
		return 0
	case failCount <= 3:
		return 1
	case failCount <= 5:
		return 2
	default:
		return 3
	}
}

func (w *Watchdog) checkTunnel(tunnelType, serviceName string) {
	mgr := svc.Default()
	if mgr.Mode() == "supervisor" && !mgr.IsEnabled(serviceName) {
		// Tunnel has not been configured/started yet — do not trigger recovery loops.
		return
	}
	active, status := mgr.IsActive(serviceName)
	healthErr := checkTunnelServiceHealth(serviceName)

	isHealthy := status == "active" && healthErr == ""
	if mgr.Mode() == "supervisor" && active && healthErr == "" {
		// Prefer cloudflared's /ready HTTP endpoint; allow startup grace before counting failures.
		if !checkTunnelReadyHTTP(serviceName) {
			isHealthy = false
			healthErr = "metrics /ready probe did not return 200"
		}
	}

	w.mu.Lock()
	defer w.mu.Unlock()

	var failCount *int
	var lastRepair *time.Time
	if tunnelType == "panel" {
		failCount = &w.panelFailCount
		lastRepair = &w.lastPanelRepair
	} else {
		failCount = &w.appsFailCount
		lastRepair = &w.lastAppsRepair
	}

	if isHealthy {
		*failCount = 0
		return
	}

	*failCount++
	reason := fmt.Sprintf("status=%s", status)
	if healthErr != "" {
		reason += ", error: " + healthErr
	}

	log.Printf("[watchdog] %s tunnel unhealthy (count=%d): %s", tunnelType, *failCount, reason)

	level := recoveryLevel(*failCount)
	if level == 0 {
		return
	}

	// Cooldown: don't repair more than once every 5 minutes
	if !lastRepair.IsZero() && time.Since(*lastRepair) < 5*time.Minute {
		log.Printf("[watchdog] %s tunnel: in cooldown period, skipping recovery", tunnelType)
		return
	}

	var success bool

	switch level {
	case 1:
		// Level 1: Simple restart
		log.Printf("[watchdog] %s tunnel: Level 1 recovery — restarting service", tunnelType)
		err := svc.Default().Restart(serviceName)
		success = err == nil
		if err != nil {
			log.Printf("[watchdog] %s tunnel: restart failed: %v", tunnelType, err)
		}

	case 2:
		// Level 2: Regenerate config + restart
		log.Printf("[watchdog] %s tunnel: Level 2 recovery — regenerating config", tunnelType)
		if tunnelType == "apps" {
			// Must release lock to call manager methods that acquire lock
			w.mu.Unlock()
			w.manager.mu.Lock()
			err := w.manager.regenerateConfig()
			w.manager.mu.Unlock()
			w.mu.Lock()
			if err != nil {
				log.Printf("[watchdog] %s tunnel: config regen failed: %v", tunnelType, err)
			}
		}
		err := svc.Default().Restart(serviceName)
		success = err == nil

	default:
		// Level 3: Full repair via Cloudflare API
		level = 3
		log.Printf("[watchdog] %s tunnel: Level 3 recovery — full tunnel repair", tunnelType)
		w.mu.Unlock()
		err := w.manager.RepairTunnel(tunnelType)
		w.mu.Lock()
		success = err == nil
		if err != nil {
			log.Printf("[watchdog] %s tunnel: repair failed: %v", tunnelType, err)
		} else {
			*failCount = 0
		}
	}

	*lastRepair = time.Now()

	event := RecoveryEvent{
		TunnelType: tunnelType,
		Level:      level,
		Reason:     reason,
		Success:    success,
		Timestamp:  time.Now(),
	}
	w.recoveryLog = append(w.recoveryLog, event)

	// Keep only last 100 events
	if len(w.recoveryLog) > 100 {
		w.recoveryLog = w.recoveryLog[len(w.recoveryLog)-100:]
	}

	// Log to database
	if database.DB() != nil {
		database.DB().Exec(
			"INSERT INTO tunnel_recovery_log (tunnel_type, recovery_level, reason, success) VALUES (?, ?, ?, ?)",
			tunnelType, level, reason, success,
		)
	}
}
