package alerts

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Muhammedhashirm009/portix/internal/config"
)

const (
	maxQueuedAlerts = 10
	maxQueuedAge    = 6 * time.Hour
	maxRecentEvents = 10
	recoveryHold    = 30 * time.Second
)

var (
	nowFunc       = time.Now
	sendMailFunc  = sendSMTP
	powerReadFunc = readSystemPowerSample

	globalMgr  *Manager
	globalOnce sync.Mutex
)

// PowerSample captures battery/thermal telemetry (aware of Smart Battery Care slate hold).
type PowerSample struct {
	OK      bool
	CapPct  int
	TempC   float64
	Plugged bool
	Slate   bool
	Status  string
}

// AlertRecord is a non-secret history entry persisted and exported to portixos-ui.
type AlertRecord struct {
	Event     string    `json:"event"`
	Subject   string    `json:"subject"`
	OK        bool      `json:"ok"`
	Error     string    `json:"error,omitempty"`
	Timestamp time.Time `json:"timestamp"`
}

// StatusSnapshot is the public non-secret status written to /run/portix-alerts-status.json.
type StatusSnapshot struct {
	Enabled        bool          `json:"enabled"`
	Configured     bool          `json:"configured"`
	RecipientEmail string        `json:"recipient_email,omitempty"`
	LastSentAt     *time.Time    `json:"last_sent_at,omitempty"`
	LastEvent      string        `json:"last_event,omitempty"`
	LastError      string        `json:"last_error,omitempty"`
	QueuedCount    int           `json:"queued_count"`
	Recent         []AlertRecord `json:"recent"`
	UpdatedAt      time.Time     `json:"updated_at"`
}

type queuedAlert struct {
	key       string
	event     string
	subject   string
	body      string
	createdAt time.Time
}

type persistedState struct {
	BatLowAlerted   bool                 `json:"bat_low_alerted"`
	BatCritAlerted  bool                 `json:"bat_crit_alerted"`
	TempHighAlerted bool                 `json:"temp_high_alerted"`
	LastSent        map[string]time.Time `json:"last_sent"`
	LastSentAt      *time.Time           `json:"last_sent_at,omitempty"`
	LastEvent       string               `json:"last_event,omitempty"`
	LastError       string               `json:"last_error,omitempty"`
	Recent          []AlertRecord        `json:"recent"`
}

type tunnelTrack struct {
	lastState   string
	downSince   time.Time
	upSince     time.Time
	alertedDown bool
	lastDetail  string
}

// UpdateRequest updates alert settings via the Web Panel API.
type UpdateRequest struct {
	Enabled        *bool   `json:"enabled"`
	SMTPHost       *string `json:"smtp_host"`
	SMTPPort       *int    `json:"smtp_port"`
	GmailAddress   *string `json:"gmail_address"`
	AppPassword    *string `json:"app_password"`
	ClearPassword  bool    `json:"clear_password"`
	RecipientEmail *string `json:"recipient_email"`
	LowBatPct      *int    `json:"low_bat_pct"`
	CritBatPct     *int    `json:"crit_bat_pct"`
	HighTempC      *int    `json:"high_temp_c"`
	TunnelGraceSec *int    `json:"tunnel_grace_sec"`
	CooldownMin    *int    `json:"cooldown_min"`
	NotifyLowBat   *bool   `json:"notify_low_bat"`
	NotifyTunnel   *bool   `json:"notify_tunnel"`
	NotifyRecovery *bool   `json:"notify_recovery"`
	NotifyThermal  *bool   `json:"notify_thermal"`
}

// Manager monitors battery/thermal telemetry and tunnel transitions and dispatches Gmail alerts.
type Manager struct {
	dataDir    string
	configPath string
	statePath  string
	statusPath string
	key        []byte
	interval   time.Duration
	isAndroid  bool
	hostname   string

	stopCh chan struct{}
	wg     sync.WaitGroup

	mu       sync.Mutex
	cfg      Config
	state    persistedState
	queue    []queuedAlert
	tunnels  map[string]*tunnelTrack
	flushing bool
}

// Init initializes the global alerts manager singleton.
func Init(cfg *config.Config) *Manager {
	globalOnce.Lock()
	defer globalOnce.Unlock()
	if globalMgr != nil {
		return globalMgr
	}
	dataDir := config.DefaultDataDir
	jwtSecret := ""
	isAndroid := false
	if cfg != nil {
		if cfg.DataDir != "" {
			dataDir = cfg.DataDir
		}
		jwtSecret = cfg.JWTSecret
		isAndroid = cfg.Mode == config.ModeAndroid
	}
	statusPath := DefaultStatusPath
	if isAndroid {
		statusPath = filepath.Join(dataDir, "alerts-status.json")
	}
	mgr, err := NewManager(dataDir, jwtSecret, statusPath, isAndroid)
	if err != nil {
		log.Printf("[alerts] init warning: %v", err)
		return nil
	}
	globalMgr = mgr
	return globalMgr
}

// Get returns the active singleton manager (may be nil in isolated handler tests).
func Get() *Manager {
	globalOnce.Lock()
	defer globalOnce.Unlock()
	return globalMgr
}

// NewManager creates an alerts Manager bound to a specific data directory (test-friendly).
func NewManager(dataDir, jwtSecret, statusPath string, isAndroid bool) (*Manager, error) {
	key, err := deriveAlertKey(dataDir, jwtSecret)
	if err != nil {
		return nil, err
	}
	cfgPath := filepath.Join(dataDir, "alerts.json")
	statePath := filepath.Join(dataDir, ".alerts-state")
	cfg, err := loadConfigFile(cfgPath)
	if err != nil {
		return nil, err
	}
	st := persistedState{LastSent: map[string]time.Time{}}
	if b, err := os.ReadFile(statePath); err == nil {
		_ = json.Unmarshal(b, &st)
		if st.LastSent == nil {
			st.LastSent = map[string]time.Time{}
		}
	}
	host := "portixos"
	if h, err := os.Hostname(); err == nil && strings.TrimSpace(h) != "" {
		host = strings.TrimSpace(h)
	}
	m := &Manager{
		dataDir:    dataDir,
		configPath: cfgPath,
		statePath:  statePath,
		statusPath: statusPath,
		key:        key,
		interval:   30 * time.Second,
		isAndroid:  isAndroid,
		hostname:   host,
		stopCh:     make(chan struct{}),
		cfg:        cfg,
		state:      st,
		tunnels:    map[string]*tunnelTrack{},
	}
	m.writeStatusLocked()
	return m, nil
}

func (m *Manager) Start() {
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		log.Println("[alerts] Alert monitor started (Gmail SMTP)")
		ticker := time.NewTicker(m.interval)
		defer ticker.Stop()
		m.pollOnce()
		for {
			select {
			case <-ticker.C:
				m.pollOnce()
			case <-m.stopCh:
				log.Println("[alerts] Alert monitor stopped")
				return
			}
		}
	}()
}

func (m *Manager) Stop() {
	select {
	case <-m.stopCh:
	default:
		close(m.stopCh)
	}
	m.wg.Wait()
}

func (m *Manager) GetConfigView() ConfigView {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.cfg.Sanitized()
}

func (m *Manager) GetStatus() StatusSnapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.buildStatusLocked()
}

func (m *Manager) buildStatusLocked() StatusSnapshot {
	recent := make([]AlertRecord, len(m.state.Recent))
	copy(recent, m.state.Recent)
	var lastSent *time.Time
	if m.state.LastSentAt != nil {
		t := *m.state.LastSentAt
		lastSent = &t
	}
	return StatusSnapshot{
		Enabled:        m.cfg.Enabled,
		Configured:     m.cfg.GmailAddress != "" && m.cfg.RecipientEmail != "" && m.cfg.AppPasswordEnc != "",
		RecipientEmail: m.cfg.RecipientEmail,
		LastSentAt:     lastSent,
		LastEvent:      m.state.LastEvent,
		LastError:      m.state.LastError,
		QueuedCount:    len(m.queue),
		Recent:         recent,
		UpdatedAt:      nowFunc().UTC(),
	}
}

func (m *Manager) writeStatusLocked() {
	if m.statusPath == "" {
		return
	}
	snap := m.buildStatusLocked()
	if b, err := json.Marshal(snap); err == nil {
		_ = writeFileAtomic(m.statusPath, b, 0644)
	}
}

func (m *Manager) saveStateLocked() {
	if m.statePath == "" {
		return
	}
	if b, err := json.MarshalIndent(m.state, "", "  "); err == nil {
		_ = writeFileAtomic(m.statePath, append(b, '\n'), 0644)
	}
	m.writeStatusLocked()
}

func (m *Manager) recordResultLocked(event, subject string, ok bool, errMsg string) {
	now := nowFunc().UTC()
	rec := AlertRecord{
		Event:     event,
		Subject:   subject,
		OK:        ok,
		Error:     errMsg,
		Timestamp: now,
	}
	m.state.Recent = append([]AlertRecord{rec}, m.state.Recent...)
	if len(m.state.Recent) > maxRecentEvents {
		m.state.Recent = m.state.Recent[:maxRecentEvents]
	}
	m.state.LastEvent = event
	if ok {
		m.state.LastSentAt = &now
		m.state.LastError = ""
	} else {
		m.state.LastError = errMsg
	}
	m.saveStateLocked()
}

func (m *Manager) UpdateConfig(req UpdateRequest) (ConfigView, error) {
	m.mu.Lock()
	next := m.cfg
	if req.Enabled != nil {
		next.Enabled = *req.Enabled
	}
	if req.SMTPHost != nil {
		next.SMTPHost = *req.SMTPHost
	}
	if req.SMTPPort != nil {
		next.SMTPPort = *req.SMTPPort
	}
	if req.GmailAddress != nil {
		next.GmailAddress = *req.GmailAddress
	}
	if req.RecipientEmail != nil {
		next.RecipientEmail = *req.RecipientEmail
	}
	if req.ClearPassword {
		next.AppPasswordEnc = ""
	} else if req.AppPassword != nil {
		cleaned := StripWhitespace(*req.AppPassword)
		if cleaned != "" {
			enc, err := EncryptSecret(m.key, cleaned)
			if err != nil {
				m.mu.Unlock()
				return ConfigView{}, err
			}
			next.AppPasswordEnc = enc
		}
	}
	if req.LowBatPct != nil {
		next.LowBatPct = *req.LowBatPct
	}
	if req.CritBatPct != nil {
		next.CritBatPct = *req.CritBatPct
	}
	if req.HighTempC != nil {
		next.HighTempC = *req.HighTempC
	}
	if req.TunnelGraceSec != nil {
		next.TunnelGraceSec = *req.TunnelGraceSec
	}
	if req.CooldownMin != nil {
		next.CooldownMin = *req.CooldownMin
	}
	if req.NotifyLowBat != nil {
		next.NotifyLowBat = *req.NotifyLowBat
	}
	if req.NotifyTunnel != nil {
		next.NotifyTunnel = *req.NotifyTunnel
	}
	if req.NotifyRecovery != nil {
		next.NotifyRecovery = *req.NotifyRecovery
	}
	if req.NotifyThermal != nil {
		next.NotifyThermal = *req.NotifyThermal
	}
	m.mu.Unlock()

	if err := next.Validate(); err != nil {
		return ConfigView{}, err
	}
	if err := saveConfigFile(m.configPath, next); err != nil {
		return ConfigView{}, err
	}

	m.mu.Lock()
	m.cfg = next
	m.writeStatusLocked()
	view := m.cfg.Sanitized()
	m.mu.Unlock()
	return view, nil
}

// SendTest sends an immediate verification email using current saved credentials.
func (m *Manager) SendTest() error {
	m.mu.Lock()
	cfg := m.cfg
	key := m.key
	m.mu.Unlock()

	if cfg.GmailAddress == "" || cfg.RecipientEmail == "" || cfg.AppPasswordEnc == "" {
		return fmt.Errorf("save your Gmail address, recipient email, and App Password first")
	}
	pass, err := DecryptSecret(key, cfg.AppPasswordEnc)
	if err != nil {
		m.mu.Lock()
		m.recordResultLocked("test", "Test email failed", false, err.Error())
		m.mu.Unlock()
		return err
	}
	now := nowFunc().Format(time.RFC1123)
	subj := fmt.Sprintf("[PortixOS] Test alert from %s", m.hostname)
	body := fmt.Sprintf("Gmail SMTP alerts are working on %s.\n\nLow battery threshold: <= %d%% (critical <= %d%%)\nTunnel down grace: %ds\nCooldown: %d min\nHigh temp threshold: >= %d°C\nSent at: %s\n",
		m.hostname, cfg.LowBatPct, cfg.CritBatPct, cfg.TunnelGraceSec, cfg.CooldownMin, cfg.HighTempC, now)

	err = sendMailFunc(cfg, pass, subj, body)
	m.mu.Lock()
	if err != nil {
		m.recordResultLocked("test", subj, false, err.Error())
	} else {
		m.recordResultLocked("test", subj, true, "")
	}
	m.mu.Unlock()
	return err
}

func (m *Manager) cooldownOKLocked(key string, cooldown time.Duration, now time.Time) bool {
	last, ok := m.state.LastSent[key]
	if !ok || last.IsZero() {
		return true
	}
	return now.Sub(last) >= cooldown
}

func (m *Manager) enqueueLocked(key, event, subject, body string, now time.Time) {
	if !m.cfg.Enabled || m.cfg.AppPasswordEnc == "" || m.cfg.GmailAddress == "" || m.cfg.RecipientEmail == "" {
		return
	}
	// Replace any older queued event with the same key so retries stay fresh.
	for i := range m.queue {
		if m.queue[i].key == key {
			m.queue[i] = queuedAlert{key: key, event: event, subject: subject, body: body, createdAt: now}
			m.writeStatusLocked()
			return
		}
	}
	if len(m.queue) >= maxQueuedAlerts {
		m.queue = m.queue[1:]
	}
	m.queue = append(m.queue, queuedAlert{key: key, event: event, subject: subject, body: body, createdAt: now})
	m.writeStatusLocked()
}

func (m *Manager) pollOnce() {
	if !m.isAndroid {
		m.checkPower(powerReadFunc())
	}
	m.flushQueue()
}

func (m *Manager) checkPower(p PowerSample) {
	if !p.OK {
		return
	}
	now := nowFunc()
	m.mu.Lock()
	cfg := m.cfg
	cool := time.Duration(cfg.CooldownMin) * time.Minute
	critCool := cool / 2
	if critCool < 10*time.Minute {
		critCool = 10 * time.Minute
	}
	dirty := false
	shouldFlush := false

	// Low & critical battery hysteresis (only when genuinely unplugged; slate=1 is treated as plugged!).
	if p.Plugged || p.CapPct >= cfg.LowBatPct+5 {
		if m.state.BatLowAlerted {
			m.state.BatLowAlerted = false
			dirty = true
		}
	}
	if p.Plugged || p.CapPct >= cfg.CritBatPct+5 {
		if m.state.BatCritAlerted {
			m.state.BatCritAlerted = false
			dirty = true
		}
	}
	if cfg.Enabled && cfg.NotifyLowBat && !p.Plugged {
		if p.CapPct <= cfg.CritBatPct && !m.state.BatCritAlerted && m.cooldownOKLocked("battery_critical", critCool, now) {
			m.state.BatCritAlerted = true
			m.state.BatLowAlerted = true
			m.state.LastSent["battery_critical"] = now
			m.state.LastSent["battery_low"] = now
			dirty = true
			subj := fmt.Sprintf("[PortixOS] CRITICAL battery %d%% on %s", p.CapPct, m.hostname)
			body := fmt.Sprintf("Critical battery warning on %s.\n\nBattery: %d%% (unplugged, %.1f°C)\nThreshold: <= %d%%\nPlug in a charger immediately to avoid an unexpected shutdown.\nTime: %s\n",
				m.hostname, p.CapPct, p.TempC, cfg.CritBatPct, now.Format(time.RFC1123))
			m.enqueueLocked("battery_critical", "battery_critical", subj, body, now)
			shouldFlush = true
		} else if p.CapPct <= cfg.LowBatPct && !m.state.BatLowAlerted && m.cooldownOKLocked("battery_low", cool, now) {
			m.state.BatLowAlerted = true
			m.state.LastSent["battery_low"] = now
			dirty = true
			subj := fmt.Sprintf("[PortixOS] Low battery %d%% on %s", p.CapPct, m.hostname)
			body := fmt.Sprintf("Low battery warning on %s.\n\nBattery: %d%% (unplugged, %.1f°C)\nThreshold: <= %d%%\nTime: %s\n",
				m.hostname, p.CapPct, p.TempC, cfg.LowBatPct, now.Format(time.RFC1123))
			m.enqueueLocked("battery_low", "battery_low", subj, body, now)
			shouldFlush = true
		}
	}

	// High battery temperature warning.
	if p.TempC > 0 && p.TempC <= float64(cfg.HighTempC-3) {
		if m.state.TempHighAlerted {
			m.state.TempHighAlerted = false
			dirty = true
		}
	} else if cfg.Enabled && cfg.NotifyThermal && p.TempC >= float64(cfg.HighTempC) && !m.state.TempHighAlerted && m.cooldownOKLocked("thermal_high", cool, now) {
		m.state.TempHighAlerted = true
		m.state.LastSent["thermal_high"] = now
		dirty = true
		subj := fmt.Sprintf("[PortixOS] High battery temp %.1f°C on %s", p.TempC, m.hostname)
		body := fmt.Sprintf("Battery temperature warning on %s.\n\nBattery temp: %.1f°C (threshold >= %d°C)\nCharge level: %d%% (plugged=%v)\nNote: Thermal Guard pauses Docker at 46°C.\nTime: %s\n",
			m.hostname, p.TempC, cfg.HighTempC, p.CapPct, p.Plugged, now.Format(time.RFC1123))
		m.enqueueLocked("thermal_high", "thermal_high", subj, body, now)
		shouldFlush = true
	}

	if dirty {
		m.saveStateLocked()
	}
	m.mu.Unlock()
	if shouldFlush {
		m.flushQueue()
	}
}

// OnTunnelState receives state updates from tunnel.Watchdog (outside watchdog.mu).
func (m *Manager) OnTunnelState(tunnelType, state, detail string) {
	if m == nil || tunnelType == "" {
		return
	}
	now := nowFunc()
	m.mu.Lock()
	cfg := m.cfg
	tr, ok := m.tunnels[tunnelType]
	if !ok {
		tr = &tunnelTrack{}
		m.tunnels[tunnelType] = tr
	}
	tr.lastState = state
	tr.lastDetail = detail
	grace := time.Duration(cfg.TunnelGraceSec) * time.Second
	cool := time.Duration(cfg.CooldownMin) * time.Minute
	keyDown := "tunnel_down:" + tunnelType
	keyRec := "tunnel_recovered:" + tunnelType
	shouldFlush := false

	switch state {
	case "unconfigured", "paused", "clock_unsynced":
		tr.downSince = time.Time{}
		tr.upSince = time.Time{}
	case "connected":
		tr.downSince = time.Time{}
		if tr.upSince.IsZero() {
			tr.upSince = now
		}
		if tr.alertedDown && now.Sub(tr.upSince) >= recoveryHold {
			tr.alertedDown = false
			if cfg.Enabled && cfg.NotifyTunnel && cfg.NotifyRecovery {
				subj := fmt.Sprintf("[PortixOS] %s tunnel recovered on %s", strings.ToUpper(tunnelType), m.hostname)
				body := fmt.Sprintf("Cloudflare %s tunnel on %s is connected again.\n\nRecovered at: %s\n",
					tunnelType, m.hostname, now.Format(time.RFC1123))
				m.enqueueLocked(keyRec, "tunnel_recovered", subj, body, now)
				shouldFlush = true
			}
		}
	case "recovering", "offline", "needs_repair":
		tr.upSince = time.Time{}
		if tr.downSince.IsZero() {
			tr.downSince = now
		}
		if cfg.Enabled && cfg.NotifyTunnel && !tr.alertedDown && now.Sub(tr.downSince) >= grace && m.cooldownOKLocked(keyDown, cool, now) {
			tr.alertedDown = true
			m.state.LastSent[keyDown] = now
			m.saveStateLocked()
			dur := now.Sub(tr.downSince).Round(time.Second)
			subj := fmt.Sprintf("[PortixOS] %s tunnel DOWN (%s) on %s", strings.ToUpper(tunnelType), state, m.hostname)
			body := fmt.Sprintf("Cloudflare %s tunnel on %s has been unhealthy for %s.\n\nState: %s\nDetails: %s\nDetected at: %s\n(If internet was down during the outage, this email was delivered as soon as connectivity returned.)\n",
				tunnelType, m.hostname, dur, state, detail, now.Format(time.RFC1123))
			m.enqueueLocked(keyDown, "tunnel_down", subj, body, now)
			shouldFlush = true
		}
	}
	m.mu.Unlock()

	if shouldFlush {
		go m.flushQueue()
	}
}

func (m *Manager) flushQueue() {
	m.mu.Lock()
	if m.flushing || len(m.queue) == 0 {
		m.mu.Unlock()
		return
	}
	cfg := m.cfg
	if !cfg.Enabled || cfg.AppPasswordEnc == "" || cfg.GmailAddress == "" || cfg.RecipientEmail == "" {
		m.mu.Unlock()
		return
	}
	key := m.key
	now := nowFunc()
	// Drop stale queued events before sending.
	kept := m.queue[:0]
	for _, q := range m.queue {
		if now.Sub(q.createdAt) <= maxQueuedAge {
			kept = append(kept, q)
		}
	}
	m.queue = kept
	if len(m.queue) == 0 {
		m.writeStatusLocked()
		m.mu.Unlock()
		return
	}
	m.flushing = true
	m.mu.Unlock()

	defer func() {
		m.mu.Lock()
		m.flushing = false
		m.mu.Unlock()
	}()

	pass, err := DecryptSecret(key, cfg.AppPasswordEnc)
	if err != nil {
		m.mu.Lock()
		m.recordResultLocked("smtp_error", "Decrypt App Password failed", false, err.Error())
		m.mu.Unlock()
		return
	}

	for {
		m.mu.Lock()
		if len(m.queue) == 0 {
			m.mu.Unlock()
			return
		}
		item := m.queue[0]
		m.mu.Unlock()

		body := item.body
		if age := nowFunc().Sub(item.createdAt); age > 2*time.Minute {
			body += fmt.Sprintf("\nQueued originally at: %s (delayed %s)\n", item.createdAt.Format(time.RFC1123), age.Round(time.Second))
		}
		if err := sendMailFunc(cfg, pass, item.subject, body); err != nil {
			m.mu.Lock()
			m.recordResultLocked(item.event, item.subject, false, err.Error())
			m.mu.Unlock()
			return // Keep queued for next reconnect/poll cycle.
		}
		m.mu.Lock()
		if len(m.queue) > 0 && m.queue[0].key == item.key {
			m.queue = m.queue[1:]
		}
		m.recordResultLocked(item.event, item.subject, true, "")
		m.mu.Unlock()
	}
}

func readTrimmedFile(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func readSystemPowerSample() PowerSample {
	// Prefer /run/portixos-power-state from portixos-powerd (already compensates for batt_slate_mode=1!).
	if raw := readTrimmedFile("/run/portixos-power-state"); raw != "" {
		ps := PowerSample{OK: false}
		for _, tok := range strings.Split(raw, "|") {
			kv := strings.SplitN(tok, "=", 2)
			if len(kv) != 2 {
				continue
			}
			switch kv[0] {
			case "plugged":
				ps.Plugged = kv[1] == "1"
			case "slate":
				ps.Slate = kv[1] == "1"
			case "cap":
				if n, err := strconv.Atoi(kv[1]); err == nil {
					ps.CapPct = n
					ps.OK = true
				}
			case "bat":
				if v, err := strconv.ParseFloat(kv[1], 64); err == nil {
					ps.TempC = v
				}
			}
		}
		if ps.OK {
			ps.Status = readTrimmedFile("/sys/class/power_supply/battery/status")
			return ps
		}
	}

	// Fallback: read Samsung power_supply sysfs directly.
	capStr := readTrimmedFile("/sys/class/power_supply/battery/capacity")
	if capStr == "" {
		return PowerSample{OK: false}
	}
	capPct, err := strconv.Atoi(capStr)
	if err != nil {
		return PowerSample{OK: false}
	}
	ps := PowerSample{
		OK:     true,
		CapPct: capPct,
		Status: readTrimmedFile("/sys/class/power_supply/battery/status"),
	}
	if ts := readTrimmedFile("/sys/class/power_supply/battery/temp"); ts != "" {
		if rawT, err := strconv.ParseFloat(ts, 64); err == nil {
			ps.TempC = rawT / 10.0
		}
	}
	slate := readTrimmedFile("/sys/class/power_supply/battery/batt_slate_mode") == "1"
	ps.Slate = slate
	wire := readTrimmedFile("/sys/class/power_supply/battery/batt_charging_source")
	if wireN, err := strconv.Atoi(wire); err == nil && wireN > 1 {
		ps.Plugged = true
	} else if readTrimmedFile("/sys/class/power_supply/s2mpu06-charger/online") == "1" || strings.EqualFold(ps.Status, "Charging") || strings.EqualFold(ps.Status, "Full") || slate {
		ps.Plugged = true
	}
	return ps
}
