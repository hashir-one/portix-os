package main

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	hudLockConfPath  = "/etc/portix/hud-lock.conf"
	hudLockStatePath = "/run/portixos-lock-state"
	alertsStatusPath = "/run/portix-alerts-status.json"
	pinPBKDF2Iters   = 100000
	pinKeyLen        = 32
)

// LockConfig holds persisted HUD Kiosk Lock settings (stored 0600, never leaked in OTA/TWRP).
type LockConfig struct {
	Enabled       bool
	PinSaltHex    string
	PinHashHex    string
	PinLen        int
	AutoLockSec   int
	LockOnSleep   bool
	MaskEndpoints bool
}

// LockRuntimeState tracks brute-force failure counts and lockout across restarts.
type LockRuntimeState struct {
	FailCount    int   `json:"fail_count"`
	LockoutUntil int64 `json:"lockout_until"`
}

// AlertsSnapshot is the read-only non-secret status exported by the portix panel daemon.
type AlertsSnapshot struct {
	Enabled        bool       `json:"enabled"`
	Configured     bool       `json:"configured"`
	RecipientEmail string     `json:"recipient_email"`
	LastSentAt     *time.Time `json:"last_sent_at"`
	LastEvent      string     `json:"last_event"`
	LastError      string     `json:"last_error"`
	QueuedCount    int        `json:"queued_count"`
}

func DefaultLockConfig() LockConfig {
	return LockConfig{
		Enabled:       false,
		PinLen:        6,
		AutoLockSec:   180,
		LockOnSleep:   true,
		MaskEndpoints: true,
	}
}

func pbkdf2SHA256(password, salt []byte, iter, keyLen int) []byte {
	hashLen := sha256.Size
	numBlocks := (keyLen + hashLen - 1) / hashLen
	var dk []byte
	var buf [4]byte
	for block := 1; block <= numBlocks; block++ {
		mac := hmac.New(sha256.New, password)
		mac.Write(salt)
		binary.BigEndian.PutUint32(buf[:], uint32(block))
		mac.Write(buf[:])
		u := mac.Sum(nil)
		t := make([]byte, len(u))
		copy(t, u)
		for i := 1; i < iter; i++ {
			mac.Reset()
			mac.Write(u)
			u = mac.Sum(nil)
			for j := range t {
				t[j] ^= u[j]
			}
		}
		dk = append(dk, t...)
	}
	return dk[:keyLen]
}

func isValidPIN(pin string) bool {
	if len(pin) < 4 || len(pin) > 8 {
		return false
	}
	for i := 0; i < len(pin); i++ {
		if pin[i] < '0' || pin[i] > '9' {
			return false
		}
	}
	return true
}

func HashPIN(pin string) (saltHex, hashHex string, err error) {
	if !isValidPIN(pin) {
		return "", "", fmt.Errorf("PIN must be 4-8 digits")
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", "", err
	}
	dk := pbkdf2SHA256([]byte(pin), salt, pinPBKDF2Iters, pinKeyLen)
	return hex.EncodeToString(salt), hex.EncodeToString(dk), nil
}

func VerifyPIN(cfg LockConfig, pin string) bool {
	if cfg.PinSaltHex == "" || cfg.PinHashHex == "" || !isValidPIN(pin) {
		return false
	}
	salt, err := hex.DecodeString(cfg.PinSaltHex)
	if err != nil || len(salt) == 0 {
		return false
	}
	want, err := hex.DecodeString(cfg.PinHashHex)
	if err != nil || len(want) != pinKeyLen {
		return false
	}
	got := pbkdf2SHA256([]byte(pin), salt, pinPBKDF2Iters, pinKeyLen)
	return subtle.ConstantTimeCompare(got, want) == 1
}

func LoadLockConfigFrom(path string) LockConfig {
	cfg := DefaultLockConfig()
	b, err := os.ReadFile(path)
	if err != nil {
		return cfg
	}
	for _, raw := range strings.Split(string(b), "\n") {
		kv := strings.SplitN(strings.TrimSpace(raw), "=", 2)
		if len(kv) != 2 {
			continue
		}
		k, v := strings.TrimSpace(kv[0]), strings.TrimSpace(kv[1])
		switch k {
		case "ENABLED":
			cfg.Enabled = v == "1"
		case "PIN_SALT":
			cfg.PinSaltHex = v
		case "PIN_HASH":
			cfg.PinHashHex = v
		case "PIN_LEN":
			if n, err := strconv.Atoi(v); err == nil && n >= 4 && n <= 8 {
				cfg.PinLen = n
			}
		case "AUTO_LOCK_SEC":
			if n, err := strconv.Atoi(v); err == nil && n >= 0 && n <= 3600 {
				cfg.AutoLockSec = n
			}
		case "LOCK_ON_SLEEP":
			cfg.LockOnSleep = v != "0"
		case "MASK_ENDPOINTS":
			cfg.MaskEndpoints = v != "0"
		}
	}
	if cfg.PinHashHex == "" || cfg.PinSaltHex == "" {
		cfg.Enabled = false
	}
	return cfg
}

func LoadLockConfig() LockConfig {
	return LoadLockConfigFrom(hudLockConfPath)
}

func SaveLockConfigTo(path string, cfg LockConfig) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	en := 0
	if cfg.Enabled && cfg.PinHashHex != "" && cfg.PinSaltHex != "" {
		en = 1
	}
	ls := 0
	if cfg.LockOnSleep {
		ls = 1
	}
	me := 0
	if cfg.MaskEndpoints {
		me = 1
	}
	if cfg.PinLen < 4 || cfg.PinLen > 8 {
		cfg.PinLen = 6
	}
	body := fmt.Sprintf("ENABLED=%d\nPIN_SALT=%s\nPIN_HASH=%s\nPIN_LEN=%d\nAUTO_LOCK_SEC=%d\nLOCK_ON_SLEEP=%d\nMASK_ENDPOINTS=%d\n",
		en, cfg.PinSaltHex, cfg.PinHashHex, cfg.PinLen, cfg.AutoLockSec, ls, me)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(body), 0600); err != nil {
		return err
	}
	_ = os.Chmod(tmp, 0600)
	return os.Rename(tmp, path)
}

func SaveLockConfig(cfg LockConfig) error {
	return SaveLockConfigTo(hudLockConfPath, cfg)
}

func ResetHUDLockConfigAt(confPath, statePath string) error {
	if err := os.Remove(confPath); err != nil && !os.IsNotExist(err) {
		return err
	}
	_ = os.Remove(statePath)
	return nil
}

func ResetHUDLockConfig() error {
	return ResetHUDLockConfigAt(hudLockConfPath, hudLockStatePath)
}

func LoadLockRuntimeStateFrom(path string) LockRuntimeState {
	var st LockRuntimeState
	if b, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(b, &st)
	}
	return st
}

func SaveLockRuntimeStateTo(path string, st LockRuntimeState) {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return
	}
	if b, err := json.Marshal(st); err == nil {
		tmp := path + ".tmp"
		if os.WriteFile(tmp, b, 0600) == nil {
			_ = os.Chmod(tmp, 0600)
			_ = os.Rename(tmp, path)
		}
	}
}

func lockoutDurationForFails(fails int) time.Duration {
	switch {
	case fails >= 10:
		return 5 * time.Minute
	case fails >= 8:
		return 2 * time.Minute
	case fails >= 5:
		return 30 * time.Second
	default:
		return 0
	}
}

func ReadAlertsSnapshotFrom(path string) AlertsSnapshot {
	var s AlertsSnapshot
	if b, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(b, &s)
	}
	return s
}

func ReadAlertsSnapshot() AlertsSnapshot {
	return ReadAlertsSnapshotFrom(alertsStatusPath)
}

func maskDomain(host string) string {
	h := strings.TrimSpace(host)
	if h == "" {
		return "—"
	}
	if idx := strings.IndexByte(h, '.'); idx > 0 && idx < len(h)-1 {
		return "••••" + h[idx:]
	}
	return "••••••"
}

func maskIP(ip string) string {
	s := strings.TrimSpace(ip)
	if s == "" {
		return "—"
	}
	return "•••.•••.•••.•••"
}

// drawPadlockIcon draws a crisp pure-Go vector padlock (zero font/emoji dependency).
func drawPadlockIcon(dst *image.RGBA, cx, cy int, col color.RGBA, locked bool) {
	// Shackle arc above body
	sy := float64(cy - 3)
	if !locked {
		sy -= 2.5
		drawArcFast(dst, float64(cx+3), sy, 4.5, 1.8, -3.14159, 3.14159*0.85, col)
	} else {
		drawArcFast(dst, float64(cx), sy, 4.5, 1.8, -3.14159, 3.14159, col)
		drawSegAA(dst, float64(cx)-4.5, sy, float64(cx)-4.5, float64(cy+1), 1.0, col)
		drawSegAA(dst, float64(cx)+4.5, sy, float64(cx)+4.5, float64(cy+1), 1.0, col)
	}
	FillRoundRect(dst, cx-7, cy, 14, 11, 3, col)
	drawDotAA(dst, float64(cx), float64(cy+5), 1.8, color.RGBA{9, 14, 24, 255})
}

func (a *App) isHUDLocked() bool {
	a.mu.Lock()
	locked := a.lockCfg.Enabled && a.hudLocked
	a.mu.Unlock()
	return locked
}

func (a *App) lockHUDNow() {
	a.mu.Lock()
	if !a.lockCfg.Enabled {
		a.mu.Unlock()
		return
	}
	a.hudLocked = true
	a.modal.open = false
	a.pinModalOpen = false
	a.page = PageHUD
	a.dirty = true
	a.setToastLocked("HUD locked", false)
	a.mu.Unlock()
	a.kickRender()
}

func (a *App) openPinModal(mode, title, sub string, pinLen int, onOK func(pin string)) {
	if pinLen < 4 || pinLen > 8 {
		pinLen = 6
	}
	a.mu.Lock()
	a.modal.open = false
	a.pinModalOpen = true
	a.pinMode = mode
	a.pinTitle = title
	a.pinSub = sub
	a.pinLen = pinLen
	a.pinBuf = ""
	a.pinFirst = ""
	a.pinErr = ""
	a.pinOnSuccess = onOK
	a.dirty = true
	a.mu.Unlock()
	a.kickRender()
}

// requireUnlock runs fn immediately if unlocked, or opens the PIN pad and runs fn after valid unlock.
func (a *App) requireUnlock(fn func()) {
	if !a.isHUDLocked() {
		if fn != nil {
			fn()
		}
		return
	}
	a.mu.Lock()
	pinLen := a.lockCfg.PinLen
	if pinLen < 4 || pinLen > 8 {
		pinLen = 6
	}
	a.mu.Unlock()
	a.openPinModal("unlock", "HUD Locked", "Enter PIN to unlock controls", pinLen, func(string) {
		a.mu.Lock()
		a.hudLocked = false
		a.lastAct = time.Now()
		a.dirty = true
		a.mu.Unlock()
		if fn != nil {
			fn()
		}
		a.kickRender()
	})
}

func (a *App) openSecurityLockPage() {
	cfg := LoadLockConfig()
	snap := ReadAlertsSnapshot()
	a.mu.Lock()
	a.lockCfg = cfg
	a.alertsSnap = snap
	a.prevPage = PageSystem
	a.page = PageSecurityLock
	a.dirty = true
	a.mu.Unlock()
	a.kickRender()
}

func (a *App) handlePinDigit(d string) {
	a.mu.Lock()
	if !a.pinModalOpen {
		a.mu.Unlock()
		return
	}
	now := time.Now()
	if (a.pinMode == "unlock" || a.pinMode == "verify_disable" || a.pinMode == "verify_change") && !a.lockoutUntil.IsZero() && now.Before(a.lockoutUntil) {
		rem := int(a.lockoutUntil.Sub(now).Seconds()) + 1
		a.pinErr = fmt.Sprintf("Locked out — try again in %ds", rem)
		a.dirty = true
		a.mu.Unlock()
		return
	}
	if len(a.pinBuf) >= a.pinLen {
		a.mu.Unlock()
		return
	}
	a.pinBuf += d
	a.pinErr = ""
	a.dirty = true
	ready := len(a.pinBuf) == a.pinLen
	a.mu.Unlock()
	if ready {
		a.submitPin()
	}
}

func (a *App) submitPin() {
	a.mu.Lock()
	mode := a.pinMode
	buf := a.pinBuf
	first := a.pinFirst
	pinLen := a.pinLen
	cfg := a.lockCfg
	onOK := a.pinOnSuccess
	a.mu.Unlock()

	if mode == "setup_new" {
		if !isValidPIN(buf) {
			a.mu.Lock()
			a.pinErr = "PIN must be 4–8 digits"
			a.pinBuf = ""
			a.dirty = true
			a.mu.Unlock()
			return
		}
		a.mu.Lock()
		a.pinMode = "setup_confirm"
		a.pinTitle = "Confirm PIN"
		a.pinSub = "Re-enter your new PIN"
		a.pinFirst = buf
		a.pinBuf = ""
		a.pinErr = ""
		a.dirty = true
		a.mu.Unlock()
		return
	}

	if mode == "setup_confirm" {
		if buf != first {
			a.mu.Lock()
			a.pinMode = "setup_new"
			a.pinTitle = "Set New PIN"
			a.pinSub = fmt.Sprintf("PINs did not match — choose %d digits", pinLen)
			a.pinFirst = ""
			a.pinBuf = ""
			a.pinErr = "Mismatch — try again"
			a.dirty = true
			a.mu.Unlock()
			return
		}
		salt, hash, err := HashPIN(buf)
		if err != nil {
			a.mu.Lock()
			a.pinErr = err.Error()
			a.pinBuf = ""
			a.dirty = true
			a.mu.Unlock()
			return
		}
		cfg.Enabled = true
		cfg.PinSaltHex = salt
		cfg.PinHashHex = hash
		cfg.PinLen = len(buf)
		if cfg.AutoLockSec < 0 {
			cfg.AutoLockSec = 180
		}
		if err := SaveLockConfig(cfg); err != nil {
			a.mu.Lock()
			a.pinErr = "Save failed: " + err.Error()
			a.pinBuf = ""
			a.dirty = true
			a.mu.Unlock()
			return
		}
		SaveLockRuntimeStateTo(hudLockStatePath, LockRuntimeState{})
		a.mu.Lock()
		a.lockCfg = cfg
		a.lockFailCount = 0
		a.lockoutUntil = time.Time{}
		a.pinModalOpen = false
		a.pinBuf = ""
		a.pinFirst = ""
		a.setToastLocked("HUD Lock PIN saved", false)
		a.dirty = true
		a.mu.Unlock()
		if onOK != nil {
			onOK(buf)
		}
		return
	}

	// Verify existing PIN (unlock / verify_disable / verify_change)
	if VerifyPIN(cfg, buf) {
		SaveLockRuntimeStateTo(hudLockStatePath, LockRuntimeState{})
		a.mu.Lock()
		a.lockFailCount = 0
		a.lockoutUntil = time.Time{}
		a.pinModalOpen = false
		a.pinBuf = ""
		a.pinErr = ""
		a.dirty = true
		a.mu.Unlock()
		if onOK != nil {
			onOK(buf)
		}
		return
	}

	a.mu.Lock()
	a.lockFailCount++
	fails := a.lockFailCount
	dur := lockoutDurationForFails(fails)
	var until int64
	if dur > 0 {
		t := time.Now().Add(dur)
		a.lockoutUntil = t
		until = t.Unix()
		a.pinErr = fmt.Sprintf("Wrong PIN (%d fails) — wait %ds", fails, int(dur.Seconds()))
	} else {
		a.pinErr = fmt.Sprintf("Wrong PIN (%d/5 before cooldown)", fails)
	}
	a.pinBuf = ""
	a.dirty = true
	a.mu.Unlock()
	SaveLockRuntimeStateTo(hudLockStatePath, LockRuntimeState{FailCount: fails, LockoutUntil: until})
}

func (a *App) drawPinModal() {
	c := a.fb.Canvas
	FillDimOverlay(c, 218)
	// Swallow all background taps so locked controls underneath cannot be hit.
	a.addHit(Rect{0, 0, a.fb.Width, a.fb.Height}, func() {})

	mw, mh := 560, 760
	mx := (a.fb.Width - mw) / 2
	my := (a.fb.Height - mh) / 2
	DrawGlassCard(c, mx, my, mw, mh, 32, color.RGBA{10, 16, 28, 250}, color.RGBA{56, 189, 248, 92})

	a.mu.Lock()
	mode := a.pinMode
	title := a.pinTitle
	sub := a.pinSub
	pinLen := a.pinLen
	bufLen := len(a.pinBuf)
	errMsg := a.pinErr
	lockUntil := a.lockoutUntil
	a.mu.Unlock()

	if !lockUntil.IsZero() && time.Now().Before(lockUntil) && (mode == "unlock" || mode == "verify_disable" || mode == "verify_change") {
		rem := int(lockUntil.Sub(time.Now()).Seconds()) + 1
		errMsg = fmt.Sprintf("Too many attempts — wait %ds", rem)
	}

	cx := mx + mw/2
	iconCol := bootCyan
	if errMsg != "" {
		iconCol = ColRose
	}
	FillRoundRect(c, cx-28, my+28, 56, 56, 18, color.RGBA{iconCol.R, iconCol.G, iconCol.B, 28})
	drawPadlockIcon(c, cx, my+55, iconCol, true)
	DrawTextCenter(c, cx, my+120, title, 28, true, ColText)
	DrawTextCenter(c, cx, my+152, truncateText(sub, mw-56, 16, false), 16, false, ColMuted)

	// Allow choosing 4 / 6 / 8 digits while creating a new PIN.
	dotY := my + 206
	if mode == "setup_new" {
		opts := []int{4, 6, 8}
		ox := cx - 126
		for _, n := range opts {
			r := Rect{ox, my + 166, 74, 34}
			act := pinLen == n
			fill, bd, fg := color.RGBA{255, 255, 255, 10}, ogCardBorder, ColMuted
			if act {
				fill, bd, fg = ogAccentFill, ogAccentBd, bootCyan
			}
			DrawGlassCard(c, r.X, r.Y, r.W, r.H, 12, fill, bd)
			DrawTextCenter(c, r.X+r.W/2, r.Y+23, fmt.Sprintf("%d dig", n), 14, act, fg)
			nn := n
			a.addHit(r, func() {
				a.mu.Lock()
				a.pinLen = nn
				a.pinBuf = ""
				a.pinErr = ""
				a.dirty = true
				a.mu.Unlock()
			})
			ox += 88
		}
		dotY = my + 228
	}

	// Masked PIN indicator dots
	spacing := 44
	startX := cx - (pinLen-1)*spacing/2
	for i := 0; i < pinLen; i++ {
		dx := float64(startX + i*spacing)
		if i < bufLen {
			drawDotAA(c, dx, float64(dotY), 9.5, bootCyan)
		} else {
			col := color.RGBA{148, 163, 184, 96}
			if errMsg != "" {
				col = color.RGBA{244, 63, 94, 145}
			}
			drawArcFast(c, dx, float64(dotY), 8.5, 2.0, 0, 6.283185, col)
		}
	}

	if errMsg != "" {
		DrawTextCenter(c, cx, dotY+38, truncateText(errMsg, mw-52, 15, true), 15, true, ColRose)
	}

	// 3x4 large touch keypad
	keys := []string{"1", "2", "3", "4", "5", "6", "7", "8", "9", "CLR", "0", "DEL"}
	bw, bh, gx, gy := 148, 78, 18, 16
	gridW := bw*3 + gx*2
	sx := cx - gridW/2
	sy := my + 286
	for idx, k := range keys {
		row := idx / 3
		col := idx % 3
		r := Rect{sx + col*(bw+gx), sy + row*(bh+gy), bw, bh}
		fill, bd, fg := color.RGBA{18, 28, 46, 235}, color.RGBA{255, 255, 255, 22}, ColText
		lbl := k
		sz := 28
		if k == "CLR" || k == "DEL" {
			fill, fg = color.RGBA{14, 22, 36, 210}, ColMuted
			sz = 19
		}
		DrawGlassCard(c, r.X, r.Y, r.W, r.H, 20, fill, bd)
		DrawTextCenter(c, r.X+r.W/2, r.Y+r.H/2+sz/3, lbl, sz, true, fg)
		keyVal := k
		a.addHit(r, func() {
			switch keyVal {
			case "CLR":
				a.mu.Lock()
				a.pinBuf = ""
				a.pinErr = ""
				a.dirty = true
				a.mu.Unlock()
			case "DEL":
				a.mu.Lock()
				if len(a.pinBuf) > 0 {
					a.pinBuf = a.pinBuf[:len(a.pinBuf)-1]
				}
				a.pinErr = ""
				a.dirty = true
				a.mu.Unlock()
			default:
				a.handlePinDigit(keyVal)
			}
		})
	}

	cancelBtn := Rect{mx + 44, my + mh - 86, mw - 88, 60}
	DrawGlassCard(c, cancelBtn.X, cancelBtn.Y, cancelBtn.W, cancelBtn.H, 18, color.RGBA{255, 255, 255, 10}, ogCardBorder)
	DrawTextCenter(c, cx, cancelBtn.Y+38, "Cancel", 20, true, ColMuted)
	a.addHit(cancelBtn, func() {
		a.mu.Lock()
		a.pinModalOpen = false
		a.pinBuf = ""
		a.pinErr = ""
		a.pinOnSuccess = nil
		a.dirty = true
		a.mu.Unlock()
	})
}

func (a *App) drawSecurityLockPage() {
	c := a.fb.Canvas
	backBtn := Rect{X: 32, Y: 78, W: 112, H: 46}
	DrawGlassCard(c, backBtn.X, backBtn.Y, backBtn.W, backBtn.H, 16, ogCardFill, ogCardBorder)
	DrawTextCenter(c, backBtn.X+backBtn.W/2, backBtn.Y+30, "‹ Back", 18, true, ColText)
	a.addHit(backBtn, func() {
		a.mu.Lock()
		a.page = PageSystem
		a.dirty = true
		a.mu.Unlock()
		a.kickRender()
	})
	DrawText(c, 162, 112, "Security & Lock", 28, true, ColText)
	DrawText(c, 36, 150, "Unattended HUD kiosk lock & Gmail alert status", 17, false, ColMuted)

	cfg := a.lockCfg
	// === Card 1: Kiosk Lock ===
	DrawGlassCard(c, 32, 174, a.fb.Width-64, 214, 26, ogAccentFill, ogAccentBd)
	drawPadlockIcon(c, 68, 218, boolLabelCol(cfg.Enabled, bootEmerald, ColMuted), cfg.Enabled)
	DrawText(c, 92, 224, "HUD Kiosk Lock", 23, true, ColText)
	stLbl, stCol, stBg := "OFF", ColMuted, color.RGBA{148, 163, 184, 24}
	if cfg.Enabled {
		stLbl, stCol, stBg = fmt.Sprintf("PIN · %d DIG", cfg.PinLen), bootEmerald, color.RGBA{16, 185, 129, 32}
	}
	sw := MeasureText(stLbl, 12, true) + 24
	DrawPill(c, a.fb.Width-58-sw, 200, stLbl, 12, stCol, stBg, color.RGBA{stCol.R, stCol.G, stCol.B, 96})
	DrawText(c, 58, 266, "Locks Services, Logs, System, Power Menu & TWRP behind PIN.", 15, false, ColMuted)
	DrawText(c, 58, 288, "Only the read-only HUD and Screen Sleep stay accessible.", 15, false, ColDim)

	if !cfg.Enabled {
		enBtn := Rect{58, 308, a.fb.Width - 116, 58}
		DrawButton(c, enBtn, "Enable HUD Lock (Set PIN)", 19, true, false)
		a.addHit(enBtn, func() {
			a.openPinModal("setup_new", "Set New PIN", "Choose a 4–8 digit PIN to lock controls", 6, nil)
		})
	} else {
		bw := (a.fb.Width - 136) / 3
		lockNow := Rect{58, 308, bw, 58}
		chgPin := Rect{58 + bw + 10, 308, bw, 58}
		disBtn := Rect{58 + 2*(bw+10), 308, bw, 58}
		DrawButton(c, lockNow, "Lock Now", 18, true, false)
		DrawGlassCard(c, chgPin.X, chgPin.Y, chgPin.W, chgPin.H, 18, ColSurfaceHi, ColBorderDim)
		DrawTextCenter(c, chgPin.X+chgPin.W/2, chgPin.Y+37, "Change PIN", 17, true, ColText)
		DrawButton(c, disBtn, "Disable", 17, false, true)
		a.addHit(lockNow, func() { a.lockHUDNow() })
		a.addHit(chgPin, func() {
			a.openPinModal("verify_change", "Current PIN", "Verify current PIN to set a new one", cfg.PinLen, func(string) {
				a.openPinModal("setup_new", "Set New PIN", "Choose a new 4–8 digit PIN", cfg.PinLen, nil)
			})
		})
		a.addHit(disBtn, func() {
			a.openPinModal("verify_disable", "Disable Lock", "Enter current PIN to turn off lock", cfg.PinLen, func(string) {
				cur := LoadLockConfig()
				cur.Enabled = false
				cur.PinSaltHex = ""
				cur.PinHashHex = ""
				_ = SaveLockConfig(cur)
				SaveLockRuntimeStateTo(hudLockStatePath, LockRuntimeState{})
				a.mu.Lock()
				a.lockCfg = cur
				a.hudLocked = false
				a.setToastLocked("HUD Lock disabled", false)
				a.dirty = true
				a.mu.Unlock()
				a.kickRender()
			})
		})
	}

	// === Card 2: Lock Options ===
	DrawGlassCard(c, 32, 406, a.fb.Width-64, 196, 26, ogCardFill, ogCardBorder)
	DrawText(c, 58, 442, "KIOSK OPTIONS", 13, true, ColMuted)
	halfW := (a.fb.Width - 132) / 2
	lsBtn := Rect{58, 456, halfW, 56}
	mkBtn := Rect{58 + halfW + 16, 456, halfW, 56}
	drawOptToggle := func(r Rect, lbl string, on bool, fn func()) {
		fill, bd, fg := color.RGBA{255, 255, 255, 10}, ogCardBorder, ColMuted
		st := "OFF"
		if on {
			fill, bd, fg = color.RGBA{16, 185, 129, 28}, color.RGBA{52, 211, 153, 110}, bootEmerald
			st = "ON"
		}
		DrawGlassCard(c, r.X, r.Y, r.W, r.H, 16, fill, bd)
		DrawText(c, r.X+18, r.Y+35, lbl, 16, true, ColText)
		DrawText(c, r.X+r.W-18-MeasureText(st, 14, true), r.Y+35, st, 14, true, fg)
		a.addHit(r, fn)
	}
	drawOptToggle(lsBtn, "Lock on Sleep", cfg.LockOnSleep, func() {
		a.mu.Lock()
		next := a.lockCfg
		next.LockOnSleep = !next.LockOnSleep
		a.lockCfg = next
		a.dirty = true
		a.mu.Unlock()
		_ = SaveLockConfig(next)
	})
	drawOptToggle(mkBtn, "Mask IPs/Domains", cfg.MaskEndpoints, func() {
		a.mu.Lock()
		next := a.lockCfg
		next.MaskEndpoints = !next.MaskEndpoints
		a.lockCfg = next
		a.dirty = true
		a.mu.Unlock()
		_ = SaveLockConfig(next)
	})

	DrawText(c, 58, 536, "AUTO-LOCK IDLE", 12, true, ColDim)
	alOpts := []struct {
		sec int
		lbl string
	}{{60, "1m"}, {180, "3m"}, {300, "5m"}, {600, "10m"}, {0, "Never"}}
	ox := 58
	ow := (a.fb.Width - 116 - 4*10) / 5
	for _, o := range alOpts {
		r := Rect{ox, 548, ow, 40}
		act := cfg.AutoLockSec == o.sec
		fill, bd, fg := color.RGBA{255, 255, 255, 10}, ogCardBorder, ColMuted
		if act {
			fill, bd, fg = ogAccentFill, ogAccentBd, bootCyan
		}
		DrawGlassCard(c, r.X, r.Y, r.W, r.H, 12, fill, bd)
		DrawTextCenter(c, r.X+r.W/2, r.Y+26, o.lbl, 15, act, fg)
		sec := o.sec
		a.addHit(r, func() {
			a.mu.Lock()
			next := a.lockCfg
			next.AutoLockSec = sec
			a.lockCfg = next
			a.dirty = true
			a.mu.Unlock()
			_ = SaveLockConfig(next)
		})
		ox += ow + 10
	}

	// === Card 3: Fingerprint Hardware Status ===
	DrawGlassCard(c, 32, 620, a.fb.Width-64, 108, 24, ogCardFill, ogCardBorder)
	DrawText(c, 58, 658, "Fingerprint Sensor", 19, true, ColText)
	fpW := MeasureText("UNAVAILABLE", 11, true) + 24
	DrawPill(c, a.fb.Width-58-fpW, 636, "UNAVAILABLE", 11, ColAmber, color.RGBA{245, 158, 11, 28}, color.RGBA{245, 158, 11, 96})
	DrawText(c, 58, 688, "EgisTec ET510 is locked to Trustonic TEE in kernel", 14, false, ColMuted)
	DrawText(c, 58, 709, "(ENABLE_SENSORS_FPRINT_SECURE) — PIN auth required.", 14, false, ColDim)

	// === Card 4: Read-only Gmail Alert Status ===
	sn := a.alertsSnap
	DrawGlassCard(c, 32, 746, a.fb.Width-64, 214, 26, ogCardFill, ogCardBorder)
	DrawText(c, 58, 786, "Gmail Email Alerts", 20, true, ColText)
	alLbl, alCol, alBg := "OFF", ColMuted, color.RGBA{148, 163, 184, 24}
	if sn.LastError != "" {
		alLbl, alCol, alBg = "ERROR", ColRose, color.RGBA{244, 63, 94, 38}
	} else if sn.Enabled && sn.Configured {
		if sn.QueuedCount > 0 {
			alLbl, alCol, alBg = fmt.Sprintf("QUEUED %d", sn.QueuedCount), ColAmber, color.RGBA{245, 158, 11, 32}
		} else {
			alLbl, alCol, alBg = "ACTIVE", bootEmerald, color.RGBA{16, 185, 129, 32}
		}
	} else if sn.Configured {
		alLbl, alCol, alBg = "PAUSED", ColAmber, color.RGBA{245, 158, 11, 28}
	}
	aw := MeasureText(alLbl, 12, true) + 24
	DrawPill(c, a.fb.Width-58-aw, 764, alLbl, 12, alCol, alBg, color.RGBA{alCol.R, alCol.G, alCol.B, 96})
	recLine := "Recipient: Not configured"
	if sn.RecipientEmail != "" {
		recLine = "Recipient: " + sn.RecipientEmail
	}
	DrawText(c, 58, 824, truncateText(recLine, a.fb.Width-116, 15, false), 15, false, ColMuted)
	lastLine := "Last sent: None yet"
	if sn.LastError != "" {
		lastLine = "Error: " + sn.LastError
	} else if sn.LastSentAt != nil {
		lastLine = fmt.Sprintf("Last sent: %s (%s)", sn.LastSentAt.Format("02 Jan 15:04"), firstNonEmpty(sn.LastEvent, "alert"))
	}
	lastCol := ColDim
	if sn.LastError != "" {
		lastCol = ColRose
	}
	DrawText(c, 58, 854, truncateText(lastLine, a.fb.Width-116, 15, false), 15, false, lastCol)
	DrawText(c, 58, 896, "Configure Gmail, App Password, thresholds & test email:", 14, false, ColMuted)
	DrawText(c, 58, 922, "Web Panel  →  Settings  →  Email Alerts (Gmail SMTP)", 14, true, bootCyan)

	DrawTextCenter(c, a.fb.Width/2, 1020, "Forgot PIN? SSH rescue: portixos-ui --mode unlock-reset", 14, false, ColDim)
}
