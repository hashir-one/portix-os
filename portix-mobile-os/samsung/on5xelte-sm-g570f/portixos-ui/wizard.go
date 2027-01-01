package main

import (
	"fmt"
	"image"
	"image/color"
	"math"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"
)

const setupDoneFile = "/etc/portix/.setup-done"

type Page int

const (
	PageWelcome Page = iota
	PageWifiList
	PageWifiPass
	PageSecurity
	PageStack
	PageSummary
	PageHUD
	PageServices
	PageLogs
	PageSystem
	PageBatteryCare
	PageStorage
	PageUpdates
	PageNetwork
	PageSecurityLock
)

type hitBox struct {
	rect   Rect
	action func()
}

type modalAction struct {
	label   string
	primary bool
	danger  bool
	fn      func()
}

type modalState struct {
	open    bool
	title   string
	body    string
	actions []modalAction
}

type App struct {
	fb         *Framebuffer
	in         *InputManager
	bg         *imageRGBAWrap
	mu         sync.Mutex
	page       Page
	prevPage   Page
	wizardMode bool // true ONLY during first-time setup / --mode setup
	hits       []hitBox
	dirty      bool
	awake      bool
	lastAct    time.Time
	prefs      UIPrefs
	startEpoch time.Time

	// Pre-baked glow sprites for fast zero-sqrt HUD animation
	glowEmerald *glowSprite
	glowAmber   *glowSprite
	glowRose    *glowSprite
	glowCyan    *glowSprite

	// Instant tap-to-render wakeup channel
	wakeCh chan struct{}

	// Cached offscreen chrome for smooth 30fps transitions & low idle CPU
	hudStaticKey int
	hudStaticBg  *image.RGBA
	navStaticBar *image.RGBA
	clockKey     string
	clockImg     *image.RGBA
	clockHHW     int
	clockColW    int

	// Smoothly interpolated UI animation state
	navPos         float64
	modalSlide     float64
	entryFade      float64
	entryFadeStart time.Time
	otaPulseT      float64
	dispCPU        float64
	dispRAM    float64
	dispZRAM   float64
	dispDisk   float64
	dispSD     float64
	dispHealth float64

	// Cached system data + rolling sparkline history (18 samples)
	info    SysInfo
	cpuHist []float64
	ramHist []float64

	// Wi-Fi state
	networks     []WifiNetwork
	savedWifis   []SavedWifi
	wifiTab      int // 0 = Nearby scan, 1 = Saved AP profiles
	wifiPassMode int // 0 = connect+save, 1 = save-only, 2 = manual SSID entry
	wifiStatus   string
	wifiPage     int
	scanning     bool
	selSSID      string
	passInput    string
	showPass     bool
	shift        bool
	symbols      bool
	connecting   bool
	wifiErr      string

	// Network (IPv6 & Cellular/SIM WAN) state (PageNetwork)
	netSnap NetworkSnapshot
	netBusy bool
	netMsg  string

	// Security page
	newRootPass string
	passSaved   bool
	secMsg      string

	// Stack installer page
	stackBusy bool
	stackMsg  string

	// Logs & diagnostics
	logSource  string
	logLines   []string
	logWrapped []wrappedLogLine
	logLoading bool
	diagRows   []DiagRow
	diagBusy   bool

	// Action / confirmation bottom-sheet modal
	modal modalState

	// Battery Care draft config (edited on PageBatteryCare)
	bcDraft BatteryCareConf

	// Selectable Storage / SD Card state (PageStorage)
	stStatus  StorageStatus
	stDevices []SDDeviceInfo
	stBusy    bool
	stMsg     string

	// In-place OTA Updater state (PageUpdates)
	otaStatus     OTAStatus
	otaProg       OTAProgress
	otaLogs       []string
	otaBusy       bool
	otaPollActive bool
	otaMsg        string

	// Set while preview Boot Anim goroutine owns fb.Canvas
	animBusy bool

	// HUD Kiosk Lock & read-only Gmail Alerts status
	lockCfg       LockConfig
	hudLocked     bool
	lockFailCount int
	lockoutUntil  time.Time
	pinModalOpen  bool
	pinMode       string
	pinTitle      string
	pinSub        string
	pinLen        int
	pinBuf        string
	pinFirst      string
	pinErr        string
	pinOnSuccess  func(pin string)
	alertsSnap    AlertsSnapshot

	// Transient toast
	toast    string
	toastErr bool
	toastEnd time.Time
}

type imageRGBAWrap struct {
	pix []byte
}

func NewApp(fb *Framebuffer, in *InputManager, startPage Page, wizardMode bool) *App {
	baked := BakeObsidianBg(fb.Width, fb.Height)
	prefs := LoadUIPrefs()
	fb.SetBrightness(prefs.Brightness)
	info := ReadSysInfo()
	cpuInit := make([]float64, 18)
	ramInit := make([]float64, 18)
	ramPct := float64(info.MemUsedMB) / float64(max(1, info.MemTotalMB)) * 100
	for i := range cpuInit {
		cpuInit[i] = math.Max(4, info.CPUPct)
		ramInit[i] = ramPct
	}
	zramPct := float64(info.SwapUsedMB) / float64(max(1, info.SwapTotMB)) * 100
	dkPct := info.DiskUsedGB / maxF(1, info.DiskTotGB) * 100
	sdPct := 0.0
	if info.SDMounted && info.SDTotGB > 0 {
		sdPct = info.SDUsedGB / info.SDTotGB * 100
	}
	healthPct := float64(info.ActiveCount) / float64(max(1, info.TotalSvcs))

	app := &App{
		fb:          fb,
		in:          in,
		bg:          &imageRGBAWrap{pix: baked.Pix},
		page:        startPage,
		prevPage:    PageHUD,
		wizardMode:  wizardMode,
		dirty:       true,
		awake:       true,
		lastAct:     time.Now(),
		prefs:       prefs,
		startEpoch:  time.Now(),
		wakeCh:      make(chan struct{}, 1),
		glowEmerald: makeGlowSprite(96, bootEmerald),
		glowAmber:   makeGlowSprite(96, ColAmber),
		glowRose:    makeGlowSprite(96, ColRose),
		glowCyan:    makeGlowSprite(40, bootCyan),
		navPos:      float64(pageNavIndex(startPage)),
		dispCPU:     info.CPUPct,
		dispRAM:     ramPct,
		dispZRAM:    zramPct,
		dispDisk:    dkPct,
		dispSD:      sdPct,
		dispHealth:  healthPct,
		hudStaticKey: -1,
		info:        info,
		cpuHist:     cpuInit,
		ramHist:     ramInit,
		logSource:   "portix",
	}
	initLogs := ReadLogTail("portix", 18)
	app.setLogsLocked("portix", initLogs)
	lockCfg := LoadLockConfig()
	app.lockCfg = lockCfg
	app.hudLocked = lockCfg.Enabled && lockCfg.PinHashHex != ""
	rt := LoadLockRuntimeStateFrom(hudLockStatePath)
	app.lockFailCount = rt.FailCount
	if rt.LockoutUntil > time.Now().Unix() {
		app.lockoutUntil = time.Unix(rt.LockoutUntil, 0)
	}
	app.alertsSnap = ReadAlertsSnapshot()
	return app
}

func pageNavIndex(p Page) int {
	switch p {
	case PageServices:
		return 1
	case PageLogs:
		return 2
	case PageSystem, PageBatteryCare, PageStorage, PageUpdates, PageNetwork, PageWifiList, PageSecurityLock:
		return 3
	default:
		return 0
	}
}

func (a *App) triggerEntryFade() {
	a.mu.Lock()
	a.entryFade = 1.0
	a.entryFadeStart = time.Now()
	a.dirty = true
	a.mu.Unlock()
}

func (a *App) setToast(msg string, isErr bool) {
	a.mu.Lock()
	a.setToastLocked(msg, isErr)
	a.dirty = true
	a.mu.Unlock()
}

func (a *App) setToastLocked(msg string, isErr bool) {
	a.toast = msg
	a.toastErr = isErr
	a.toastEnd = time.Now().Add(2600 * time.Millisecond)
}

func (a *App) kickRender() {
	if a.wakeCh == nil {
		return
	}
	select {
	case a.wakeCh <- struct{}{}:
	default:
	}
}

func (a *App) markDirty() {
	a.mu.Lock()
	a.dirty = true
	a.mu.Unlock()
	a.kickRender()
}

func (a *App) showConfirm(title, body string, confirmLabel string, danger bool, onConfirm func()) {
	a.mu.Lock()
	a.modal = modalState{
		open:  true,
		title: title,
		body:  body,
		actions: []modalAction{
			{label: confirmLabel, primary: !danger, danger: danger, fn: onConfirm},
			{label: "Cancel", fn: func() {}},
		},
	}
	a.modalSlide = 0.0
	a.dirty = true
	a.mu.Unlock()
}

func (a *App) showModal(title, body string, actions []modalAction) {
	a.mu.Lock()
	a.modal = modalState{open: true, title: title, body: body, actions: actions}
	a.modalSlide = 0.0
	a.dirty = true
	a.mu.Unlock()
}

func (a *App) triggerWifiScan() {
	a.mu.Lock()
	if a.scanning {
		a.mu.Unlock()
		return
	}
	a.scanning = true
	a.wifiStatus = "Scanning 2.4 GHz networks..."
	a.wifiPage = 0
	a.savedWifis = LoadSavedWifis(wpaConfPath)
	a.dirty = true
	a.mu.Unlock()

	go func() {
		nets, err := ScanWifi()
		saved := LoadSavedWifis(wpaConfPath)
		a.mu.Lock()
		a.scanning = false
		a.savedWifis = saved
		a.info.SavedWifiCount = len(saved)
		if err != nil {
			a.wifiStatus = "Scan error: " + err.Error()
		} else {
			a.networks = nets
			a.wifiStatus = fmt.Sprintf("Found %d nearby · %d saved", len(nets), len(saved))
		}
		a.dirty = true
		a.mu.Unlock()
	}()
}

func (a *App) connectSelectedWifi() {
	a.mu.Lock()
	if a.connecting {
		a.mu.Unlock()
		return
	}
	if a.wifiPassMode == 2 {
		ssid := strings.TrimSpace(a.passInput)
		if ssid == "" {
			a.wifiErr = "Enter a network name (SSID)"
			a.dirty = true
			a.mu.Unlock()
			return
		}
		a.selSSID = ssid
		a.passInput = ""
		a.wifiPassMode = 1
		a.wifiErr = ""
		a.dirty = true
		a.mu.Unlock()
		return
	}
	if a.selSSID == "" {
		a.mu.Unlock()
		return
	}
	ssid := a.selSSID
	pass := a.passInput
	isWiz := a.wizardMode
	saveOnly := a.wifiPassMode == 1
	a.connecting = true
	if saveOnly {
		a.wifiErr = "Saving " + ssid + "..."
	} else {
		a.wifiErr = "Connecting to " + ssid + "..."
	}
	a.dirty = true
	prevInfo := a.info
	a.mu.Unlock()

	if saveOnly {
		go func() {
			err := SaveWifiOnly(ssid, pass, true)
			saved := LoadSavedWifis(wpaConfPath)
			a.mu.Lock()
			a.connecting = false
			a.savedWifis = saved
			a.info.SavedWifiCount = len(saved)
			if err != nil {
				a.wifiErr = err.Error()
				a.dirty = true
				a.mu.Unlock()
				a.kickRender()
				return
			}
			a.wifiErr = ""
			a.passInput = ""
			a.showPass = false
			a.wifiPassMode = 0
			a.wifiTab = 1
			a.wifiPage = 0
			a.page = PageWifiList
			a.setToastLocked("Saved backup AP: "+ssid, false)
			a.dirty = true
			a.mu.Unlock()
			a.kickRender()
		}()
		return
	}

	go func() {
		ip, err := ConnectWifi(ssid, pass)
		saved := LoadSavedWifis(wpaConfPath)
		info := RefreshSlowSysInfo(prevInfo)
		info.SavedWifiCount = len(saved)
		a.mu.Lock()
		a.connecting = false
		a.savedWifis = saved
		if err != nil {
			a.wifiErr = err.Error()
			a.dirty = true
			a.mu.Unlock()
			a.kickRender()
			return
		}
		a.wifiErr = ""
		a.passInput = ""
		a.showPass = false
		a.wifiPassMode = 0
		a.info = info
		a.setToastLocked("Connected! IP "+ip, false)
		if isWiz {
			a.page = PageSecurity
		} else {
			a.page = PageHUD
		}
		a.dirty = true
		a.mu.Unlock()
		a.kickRender()
	}()
}

func (a *App) connectSavedWifiAsync(ssid string) {
	a.mu.Lock()
	if a.connecting {
		a.mu.Unlock()
		return
	}
	a.connecting = true
	a.setToastLocked("Connecting to "+ssid+"...", false)
	prevInfo := a.info
	isWiz := a.wizardMode
	a.mu.Unlock()
	go func() {
		ip, err := ConnectSavedWifi(ssid)
		saved := LoadSavedWifis(wpaConfPath)
		info := RefreshSlowSysInfo(prevInfo)
		info.SavedWifiCount = len(saved)
		a.mu.Lock()
		a.connecting = false
		a.savedWifis = saved
		if err != nil {
			a.setToastLocked(err.Error(), true)
		} else {
			a.info = info
			a.setToastLocked("Connected! IP "+ip, false)
			if isWiz {
				a.page = PageSecurity
			} else {
				a.page = PageHUD
			}
		}
		a.dirty = true
		a.mu.Unlock()
		a.kickRender()
	}()
}

func (a *App) saveOnlySelectedWifi() {
	a.mu.Lock()
	if a.connecting || a.selSSID == "" {
		a.mu.Unlock()
		return
	}
	a.wifiPassMode = 1
	a.mu.Unlock()
	a.connectSelectedWifi()
}

func (a *App) startTelemetryLoop() {
	go func() {
		tick := 0
		for {
			a.mu.Lock()
			awake := a.awake
			page := a.page
			prev := a.info
			a.mu.Unlock()

			sleepDur := 2 * time.Second
			if !awake {
				sleepDur = 15 * time.Second
			}
			time.Sleep(sleepDur)
			tick++

			var next SysInfo
			if awake && (tick%5 == 0 || page == PageServices) {
				next = RefreshSlowSysInfo(prev)
			} else {
				next = ReadFastSysInfo(prev)
			}
			ramPct := float64(next.MemUsedMB) / float64(max(1, next.MemTotalMB)) * 100
			a.mu.Lock()
			a.info = next
			a.cpuHist = append(a.cpuHist, next.CPUPct)
			if len(a.cpuHist) > 18 {
				a.cpuHist = a.cpuHist[len(a.cpuHist)-18:]
			}
			a.ramHist = append(a.ramHist, ramPct)
			if len(a.ramHist) > 18 {
				a.ramHist = a.ramHist[len(a.ramHist)-18:]
			}
			shouldKick := a.awake && (a.page == PageHUD || a.page == PageServices || a.page == PageSummary || a.page == PageSystem || a.page == PageBatteryCare || a.page == PageStorage || a.page == PageUpdates || a.page == PageNetwork || a.page == PageSecurityLock || a.page == PageStack)
			refreshNet := a.awake && a.page == PageNetwork && !a.netBusy
			refreshAlerts := a.awake && a.page == PageSecurityLock
			if shouldKick {
				a.dirty = true
			}
			a.mu.Unlock()
			if refreshAlerts {
				snap := ReadAlertsSnapshot()
				a.mu.Lock()
				a.alertsSnap = snap
				a.mu.Unlock()
			}
			if refreshNet {
				snap := ReadFastNetworkSnapshot()
				a.mu.Lock()
				if !a.netBusy {
					a.netSnap = snap
				}
				a.mu.Unlock()
			}
			if shouldKick {
				a.kickRender()
			}
		}
	}()
}

func (a *App) Run() {
	a.fb.Wake(a.prefs.Brightness)
	if a.page == PageWifiList {
		a.triggerWifiScan()
	}
	a.startTelemetryLoop()

	// 33ms base ticker gives butter-smooth 30fps transitions; ambient HUD throttles to ~16fps,
	// non-HUD static tabs run at 0fps (event-driven), and sleep runs at 0fps.
	ticker := time.NewTicker(33 * time.Millisecond)
	defer ticker.Stop()
	lastFrame := time.Now()
	lastHUDDraw := time.Time{}

	stepAndRender := func(now time.Time, forceImmediate bool) {
		dt := now.Sub(lastFrame).Seconds()
		lastFrame = now
		if dt < 0.005 {
			dt = 0.005
		} else if dt > 0.10 {
			dt = 0.10
		}

		a.mu.Lock()
		if a.toast != "" && now.After(a.toastEnd) {
			a.toast = ""
			a.dirty = true
		}
		timeoutSec := a.prefs.AutoSleepSec
		if a.wizardMode && (timeoutSec == 0 || timeoutSec < 120) {
			timeoutSec = 120
		}
		if a.awake && !a.animBusy && timeoutSec > 0 && time.Since(a.lastAct) > time.Duration(timeoutSec)*time.Second {
			a.awake = false
			if a.lockCfg.Enabled && a.lockCfg.LockOnSleep {
				a.hudLocked = true
				a.modal.open = false
				a.pinModalOpen = false
				a.page = PageHUD
			}
			a.fb.Sleep()
		}
		if a.awake && !a.animBusy && a.lockCfg.Enabled && !a.hudLocked && a.lockCfg.AutoLockSec > 0 && !a.pinModalOpen && !a.connecting && !a.stackBusy && !a.otaBusy && !a.stBusy && time.Since(a.lastAct) > time.Duration(a.lockCfg.AutoLockSec)*time.Second {
			a.hudLocked = true
			a.modal.open = false
			a.page = PageHUD
			a.dirty = true
		}

		transitioning := false
		hudAmbient := false
		if a.awake {
			// Time-based exponential nav pill slider (consistent speed regardless of frame time)
			targetNav := float64(pageNavIndex(a.page))
			if math.Abs(a.navPos-targetNav) > 0.004 {
				k := 1.0 - math.Exp(-14.0*dt)
				a.navPos += (targetNav - a.navPos) * k
				if math.Abs(a.navPos-targetNav) <= 0.004 {
					a.navPos = targetNav
				}
				transitioning = true
			} else {
				a.navPos = targetNav
			}
			// Smooth 450ms fade-in after boot/post-update/preview animation
			if a.entryFade > 0 {
				el := now.Sub(a.entryFadeStart).Seconds()
				if el >= 0.45 {
					a.entryFade = 0
				} else {
					a.entryFade = 1.0 - cubicEaseOut(el/0.45)
					transitioning = true
				}
			}
			// Lightweight traveling highlight while Updates page is actively checking/verifying/restarting
			if a.page == PageUpdates && (a.otaBusy || a.otaProg.Active) {
				ph := a.otaProg.Phase
				if ph == "" || ph == "checking" || ph == "verifying" || ph == "verifying_sha" || ph == "extracting" || ph == "restarting" {
					a.otaPulseT += dt * 1.15
					if a.otaPulseT > 1.6 {
						a.otaPulseT -= 1.6
					}
					transitioning = true
				}
			}
			// Time-based bottom-sheet modal slide-in
			if a.modal.open && a.modalSlide < 0.996 {
				k := 1.0 - math.Exp(-16.0*dt)
				a.modalSlide += (1.0 - a.modalSlide) * k
				if a.modalSlide > 0.996 {
					a.modalSlide = 1.0
				}
				transitioning = true
			}
			// Time-based smooth gauge interpolation on live HUD
			if a.page == PageHUD {
				ramPct := float64(a.info.MemUsedMB) / float64(max(1, a.info.MemTotalMB)) * 100
				zramPct := float64(a.info.SwapUsedMB) / float64(max(1, a.info.SwapTotMB)) * 100
				dkPct := a.info.DiskUsedGB / maxF(1, a.info.DiskTotGB) * 100
				sdPct := 0.0
				if a.info.SDMounted && a.info.SDTotGB > 0 {
					sdPct = a.info.SDUsedGB / a.info.SDTotGB * 100
				}
				hPct := float64(a.info.ActiveCount) / float64(max(1, a.info.TotalSvcs))
				gk := 1.0 - math.Exp(-7.0*dt)
				a.dispCPU += (a.info.CPUPct - a.dispCPU) * gk
				a.dispRAM += (ramPct - a.dispRAM) * gk
				a.dispZRAM += (zramPct - a.dispZRAM) * gk
				a.dispDisk += (dkPct - a.dispDisk) * gk
				a.dispSD += (sdPct - a.dispSD) * gk
				a.dispHealth += (hPct - a.dispHealth) * gk
				hudAmbient = true
			}
		}

		wantAmbient := hudAmbient && (lastHUDDraw.IsZero() || now.Sub(lastHUDDraw) >= 60*time.Millisecond)
		shouldRender := a.awake && !a.animBusy && (a.dirty || forceImmediate || transitioning || wantAmbient)
		if shouldRender {
			a.dirty = false
			if a.page == PageHUD {
				lastHUDDraw = now
			}
		}
		a.mu.Unlock()
		touchUIHeartbeat()

		if shouldRender {
			a.render()
		}
	}

	for {
		select {
		case ev := <-a.in.Events:
			a.handleEvent(ev)
		case <-a.wakeCh:
			stepAndRender(time.Now(), false)
		case now := <-ticker.C:
			stepAndRender(now, false)
		}
	}
}

func (a *App) adjustBrightness(delta int) {
	next := a.fb.SetBrightness(a.fb.Brightness() + delta)
	a.prefs.Brightness = next
	SaveUIPrefs(a.prefs)
	pct := next * 100 / 255
	a.setToastLocked(fmt.Sprintf("Brightness %d%%", pct), false)
	a.dirty = true
}

func triggerPowerAction(mode string) {
	if _, err := os.Stat("/usr/local/bin/portixos-shutdown"); err == nil {
		cmd := exec.Command("/usr/local/bin/portixos-shutdown", mode)
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		_ = cmd.Start()
		return
	}
	switch mode {
	case "poweroff":
		_ = exec.Command("poweroff").Run()
	case "recovery":
		_ = rebootWithArg("recovery")
	default:
		_ = exec.Command("reboot").Run()
	}
}

func (a *App) openPowerMenu() {
	a.showModal("Power Options", "Choose a graceful action.\nServices, Docker & MariaDB stop cleanly before halt.\nNote: Cold Power Off needs the hardware power button to turn back on.", []modalAction{
		{label: "Sleep Screen", primary: true, fn: func() {
			a.mu.Lock()
			a.awake = false
			if a.lockCfg.Enabled && a.lockCfg.LockOnSleep {
				a.hudLocked = true
				a.modal.open = false
				a.pinModalOpen = false
				a.page = PageHUD
			}
			a.fb.Sleep()
			a.mu.Unlock()
		}},
		{label: "Restart PortixOS", fn: func() { go triggerPowerAction("reboot") }},
		{label: "Power Off", danger: true, fn: func() { go triggerPowerAction("poweroff") }},
		{label: "Boot to TWRP", fn: func() { go triggerPowerAction("recovery") }},
		{label: "Cancel", fn: func() {}},
	})
}

func (a *App) handleEvent(ev InputEvent) {
	a.mu.Lock()
	if !a.awake {
		if ev.Kind == EventKeyPower || ev.Kind == EventKeyPowerLong || ev.Kind == EventKeyHome || ev.Kind == EventKeyHomeLong || ev.Kind == EventKeyBackLong || ev.Kind == EventKeyVolUp || ev.Kind == EventKeyVolDown || ev.Kind == EventTap {
			a.awake = true
			a.lastAct = time.Now()
			a.fb.Wake(a.prefs.Brightness)
			a.dirty = true
		}
		locked := a.lockCfg.Enabled && a.hudLocked
		a.mu.Unlock()
		if ev.Kind == EventKeyPowerLong || ev.Kind == EventKeyHomeLong {
			if locked {
				a.requireUnlock(func() { a.openPowerMenu() })
			} else {
				a.openPowerMenu()
			}
			a.kickRender()
		}
		return
	}

	a.lastAct = time.Now()
	if a.animBusy {
		a.mu.Unlock()
		return
	}
	locked := a.lockCfg.Enabled && a.hudLocked
	switch ev.Kind {
	case EventKeyPower, EventKeyBackLong:
		if !a.connecting && !a.stackBusy && !a.otaBusy && !a.stBusy {
			a.awake = false
			if a.lockCfg.Enabled && a.lockCfg.LockOnSleep {
				a.hudLocked = true
				a.modal.open = false
				a.pinModalOpen = false
				a.page = PageHUD
			}
			a.fb.Sleep()
		}
		a.mu.Unlock()
		return
	case EventKeyPowerLong, EventKeyHomeLong:
		a.mu.Unlock()
		if locked {
			a.requireUnlock(func() { a.openPowerMenu() })
		} else {
			a.openPowerMenu()
		}
		a.kickRender()
		return
	case EventKeyVolUp:
		if !locked {
			a.adjustBrightness(28)
		}
		a.mu.Unlock()
		return
	case EventKeyVolDown:
		if !locked {
			a.adjustBrightness(-28)
		}
		a.mu.Unlock()
		return
	case EventKeyHome:
		if a.pinModalOpen {
			a.pinModalOpen = false
			a.pinBuf = ""
			a.pinErr = ""
			a.pinOnSuccess = nil
		} else if a.modal.open {
			a.modal.open = false
		} else if !a.wizardMode {
			a.page = PageHUD
		}
		a.dirty = true
		a.mu.Unlock()
		return
	case EventKeyBack:
		if a.pinModalOpen {
			a.pinModalOpen = false
			a.pinBuf = ""
			a.pinErr = ""
			a.pinOnSuccess = nil
		} else if a.modal.open {
			a.modal.open = false
		} else if locked {
			a.page = PageHUD
		} else if a.page == PageWifiPass && !a.connecting {
			a.page = PageWifiList
		} else if a.page == PageBatteryCare || a.page == PageStorage || a.page == PageUpdates || a.page == PageNetwork || a.page == PageSecurityLock {
			a.page = PageSystem
		} else if !a.wizardMode && (a.page == PageWifiList || a.page == PageStack) {
			a.page = a.prevPage
		}
		a.dirty = true
		a.mu.Unlock()
		return
	case EventTap:
		var fn func()
		for i := len(a.hits) - 1; i >= 0; i-- {
			if a.hits[i].rect.Contains(ev.X, ev.Y) {
				fn = a.hits[i].action
				break
			}
		}
		a.mu.Unlock()
		if fn != nil {
			fn()
			a.markDirty()
		}
		return
	}
	a.mu.Unlock()
}

func (a *App) addHit(r Rect, fn func()) {
	a.hits = append(a.hits, hitBox{rect: r, action: fn})
}

func (a *App) render() {
	a.mu.Lock()
	a.hits = a.hits[:0]
	if a.page == PageHUD {
		// drawHUD copies the pre-baked hudStaticBg (including bg, PORTIX header, and static glass cards)
		a.drawHUD()
		a.drawStatusBarRight()
		a.drawNavBar()
	} else {
		copy(a.fb.Canvas.Pix, a.bg.pix)
		a.drawStatusBar()

		switch a.page {
		case PageWelcome:
			a.drawWelcome()
		case PageWifiList:
			a.drawWifiList()
			if !a.wizardMode {
				a.drawNavBar()
			}
		case PageWifiPass:
			a.drawWifiPassword()
		case PageSecurity:
			a.drawSecurity()
		case PageStack:
			a.drawStack()
		case PageSummary:
			a.drawSummary()
		case PageServices:
			a.drawServicesPage()
			a.drawNavBar()
		case PageLogs:
			a.drawLogsPage()
			a.drawNavBar()
		case PageSystem:
			a.drawSystemPage()
			a.drawNavBar()
		case PageBatteryCare:
			a.drawBatteryCarePage()
			a.drawNavBar()
		case PageStorage:
			a.drawStoragePage()
			a.drawNavBar()
		case PageUpdates:
			a.drawUpdatesPage()
			a.drawNavBar()
		case PageNetwork:
			a.drawNetworkPage()
			a.drawNavBar()
		case PageSecurityLock:
			a.drawSecurityLockPage()
			a.drawNavBar()
		}
	}

	if a.modal.open {
		a.drawModal()
	}

	pinOpen := a.pinModalOpen
	if pinOpen {
		a.mu.Unlock()
		a.drawPinModal()
		a.mu.Lock()
	}

	if a.toast != "" && time.Now().Before(a.toastEnd) {
		r := Rect{X: 60, Y: a.fb.Height - 190, W: a.fb.Width - 120, H: 54}
		if a.wizardMode || a.page == PageWifiPass {
			r.Y = a.fb.Height - 115
		}
		bg := color.RGBA{10, 42, 34, 244}
		bd := color.RGBA{52, 211, 153, 160}
		fg := color.RGBA{167, 243, 208, 255}
		if a.toastErr {
			bg = color.RGBA{52, 12, 24, 244}
			bd = color.RGBA{244, 63, 94, 165}
			fg = color.RGBA{254, 205, 211, 255}
		}
		DrawGlassCard(a.fb.Canvas, r.X, r.Y, r.W, r.H, 18, bg, bd)
		DrawTextCenter(a.fb.Canvas, a.fb.Width/2, r.Y+34, truncateText(a.toast, r.W-32, 18, true), 18, true, fg)
	}
	if a.entryFade > 0.005 {
		FillDimOverlay(a.fb.Canvas, uint8(math.Min(1, a.entryFade)*255))
	}
	a.mu.Unlock()
	a.fb.Present()
}

// drawModal renders a sleek mobile bottom-sheet modal with eased slide-up animation.
func (a *App) drawModal() {
	c := a.fb.Canvas
	slide := cubicEaseOut(a.modalSlide)
	FillDimOverlay(c, uint8(185*slide))
	a.addHit(Rect{0, 0, a.fb.Width, a.fb.Height}, func() {
		a.mu.Lock()
		a.modal.open = false
		a.mu.Unlock()
	})
	mw := a.fb.Width - 36
	btnH := 70
	gap := 14
	bodyLines := wrapText(a.modal.body, mw-68, 19, false, 8)
	// Clamp modal height so bottom sheet always fits cleanly inside viewport height.
	maxBodyLines := (a.fb.Height - 210 - len(a.modal.actions)*(btnH+gap)) / 30
	if maxBodyLines < 1 {
		maxBodyLines = 1
	}
	if len(bodyLines) > maxBodyLines {
		bodyLines = wrapText(a.modal.body, mw-68, 19, false, maxBodyLines)
	}
	mh := 152 + len(bodyLines)*30 + len(a.modal.actions)*(btnH+gap)
	if mh > a.fb.Height-36 {
		mh = a.fb.Height - 36
	}
	mx := 18
	targetY := a.fb.Height - mh - 20
	my := targetY + int((1.0-slide)*float64(mh+40))

	DrawGlassCard(c, mx, my, mw, mh, 34, color.RGBA{10, 16, 28, 252}, color.RGBA{255, 255, 255, 28})
	a.addHit(Rect{mx, my, mw, mh}, func() {})

	// Grab handle pill
	FillRoundRect(c, a.fb.Width/2-34, my+16, 68, 6, 3, color.RGBA{255, 255, 255, 42})

	DrawTextCenter(c, a.fb.Width/2, my+68, truncateText(a.modal.title, mw-52, 26, true), 26, true, ColText)
	ly := my + 108
	for _, ln := range bodyLines {
		DrawTextCenter(c, a.fb.Width/2, ly, ln, 19, false, ColMuted)
		ly += 30
	}
	by := ly + 18
	for _, act := range a.modal.actions {
		br := Rect{X: mx + 30, Y: by, W: mw - 60, H: btnH}
		if act.primary {
			FillRoundRect(c, br.X, br.Y, br.W, br.H, 20, bootCyan)
			DrawTextCenter(c, br.X+br.W/2, br.Y+br.H/2+7, act.label, 21, true, color.RGBA{5, 7, 12, 255})
		} else if act.danger {
			DrawGlassCard(c, br.X, br.Y, br.W, br.H, 20, color.RGBA{48, 12, 24, 240}, color.RGBA{244, 63, 94, 120})
			DrawTextCenter(c, br.X+br.W/2, br.Y+br.H/2+7, act.label, 21, true, color.RGBA{253, 164, 175, 255})
		} else {
			DrawGlassCard(c, br.X, br.Y, br.W, br.H, 20, color.RGBA{18, 26, 42, 240}, color.RGBA{255, 255, 255, 22})
			DrawTextCenter(c, br.X+br.W/2, br.Y+br.H/2+7, act.label, 20, false, ColText)
		}
		fn := act.fn
		a.addHit(br, func() {
			a.mu.Lock()
			a.modal.open = false
			a.mu.Unlock()
			fn()
		})
		by += btnH + gap
	}
}

func (a *App) drawStatusBar() {
	c := a.fb.Canvas
	// Mini Hexagon Gateway icon + crisp wordmark
	DrawMiniHexIcon(c, 42, 31, 1.15)
	DrawText(c, 64, 38, "PORTIX", 18, true, color.RGBA{226, 232, 240, 255})
	FillRoundRect(c, 0, 58, a.fb.Width, 1, 0, color.RGBA{255, 255, 255, 13})
	a.drawStatusBarRight()
}

func (a *App) drawStatusBarRight() {
	c := a.fb.Canvas
	// Optional compact kiosk lock pill right after PORTIX logo (only when lock is enabled)
	if a.lockCfg.Enabled {
		isLocked := a.hudLocked
		lbl := "UNLOCKED"
		fg, bg, bd := bootEmerald, color.RGBA{16, 185, 129, 28}, color.RGBA{52, 211, 153, 96}
		if isLocked {
			lbl = "LOCKED"
			fg, bg, bd = ColAmber, color.RGBA{245, 158, 11, 30}, color.RGBA{245, 158, 11, 108}
		}
		pw := MeasureText(lbl, 11, true) + 42
		pr := Rect{X: 162, Y: 16, W: pw, H: 30}
		DrawGlassCard(c, pr.X, pr.Y, pr.W, pr.H, 12, bg, bd)
		drawPadlockIcon(c, pr.X+18, pr.Y+13, fg, isLocked)
		DrawText(c, pr.X+31, pr.Y+20, lbl, 11, true, fg)
		a.addHit(Rect{pr.X - 6, 4, pr.W + 12, 52}, func() {
			if isLocked {
				a.requireUnlock(nil)
			} else {
				a.lockHUDNow()
			}
		})
	}
	// Right: battery pill + temp + Wi-Fi bars
	chg := ""
	batBg := color.RGBA{16, 185, 129, 32}
	batBd := color.RGBA{52, 211, 153, 75}
	batFg := color.RGBA{110, 231, 183, 255}
	if a.info.BCSlate {
		chg = "▪"
		batBg = color.RGBA{34, 211, 238, 30}
		batBd = color.RGBA{34, 211, 238, 86}
		batFg = bootCyan
	} else if strings.EqualFold(a.info.BatStatus, "Charging") {
		chg = "+"
	}
	batStr := fmt.Sprintf("%d%%%s", a.info.BatPct, chg)
	batW := MeasureText(batStr, 15, true) + 22
	batX := a.fb.Width - 26 - batW
	DrawGlassCard(c, batX, 16, batW, 30, 10, batBg, batBd)
	DrawTextCenter(c, batX+batW/2, 36, batStr, 15, true, batFg)

	tCol := ColMuted
	if a.info.TempC >= 46 {
		tCol = ColRose
	} else if a.info.TempC >= 43 {
		tCol = ColAmber
	}
	tStr := fmt.Sprintf("%.1f°", a.info.TempC)
	tw := MeasureText(tStr, 16, false)
	DrawText(c, batX-16-tw, 37, tStr, 16, false, tCol)

	wx := batX - 16 - tw - 48
	if a.info.WifiIP != "" || a.info.IPv6Global != "" {
		wCol := bootEmerald
		if a.info.NetChecked && !a.info.InternetOK {
			wCol = ColAmber
		} else if a.info.WifiSignal < -72 {
			wCol = ColAmber
		} else if a.info.WifiSignal < -60 {
			wCol = ColCyan
		}
		DrawWifiBars(c, wx, 17, a.info.WifiSignal, wCol)
	} else {
		// Dimmed offline bar indicator with diagonal slash so no-Wi-Fi state is unmistakable.
		DrawWifiBars(c, wx, 17, -100, color.RGBA{244, 63, 94, 170})
		drawDotAA(c, float64(wx+29), 22, 4.0, ColRose)
	}
}

func (a *App) drawWelcome() {
	c := a.fb.Canvas
	cx := a.fb.Width / 2
	a.glowCyan.blitAdd(c, cx, 265, 0.35)
	DrawPortixEmblem(c, cx, 265, 144)

	DrawTextCenter(c, cx, 400, "Welcome to PortixOS", 42, true, ColText)
	welcomeSub := "First-Time Server Setup Wizard"
	if a.info.OSCodename != "" {
		welcomeSub = formatVersionWithCodename(a.info.OSVersion, a.info.OSCodename) + "  •  Setup Wizard"
	}
	DrawTextCenter(c, cx, 444, truncateText(welcomeSub, a.fb.Width-80, 22, false), 22, false, ColMuted)

	specs := [][2]string{
		{"Device", "Samsung SM-G570F  (Exynos 7570 • 4c)"},
		{"Kernel", "Linux " + a.info.Kernel + "  •  aarch64"},
		{"Memory", fmt.Sprintf("%d MB RAM  +  %d MB zram swap", a.info.MemTotalMB, a.info.SwapTotMB)},
		{"Storage", fmt.Sprintf("%.1f GB free of %.1f GB", math.Max(0, a.info.DiskTotGB-a.info.DiskUsedGB), a.info.DiskTotGB)},
		{"Containers", "Native Docker (cgroup v1)"},
	}
	DrawGlassCard(c, 40, 500, a.fb.Width-80, 310, 24, ColSurface, ColBorder)
	for i, sp := range specs {
		ry := 552 + i*54
		DrawText(c, 72, ry, sp[0], 19, false, ColMuted)
		lblW := MeasureText(sp[0], 19, false)
		valDisp := truncateText(sp[1], max(80, a.fb.Width-144-lblW-16), 19, true)
		vw := MeasureText(valDisp, 19, true)
		DrawText(c, a.fb.Width-72-vw, ry, valDisp, 19, true, ColText)
		if i < len(specs)-1 {
			FillRoundRect(c, 72, ry+18, a.fb.Width-144, 1, 0, color.RGBA{255, 255, 255, 16})
		}
	}

	startBtn := Rect{X: 48, Y: 900, W: a.fb.Width - 96, H: 84}
	DrawButton(c, startBtn, "Get Started  →", 26, true, false)
	DrawTextCenter(c, cx, 1086, "Built by Muhammed Hashir M  •  hashir.one", 16, false, ColMuted)
	DrawTextCenter(c, cx, 1114, "Cloud, AI & Systems Engineer  •  Kerala, India", 14, false, ColDim)
	a.addHit(startBtn, func() {
		a.mu.Lock()
		a.wizardMode = true
		a.page = PageWifiList
		a.mu.Unlock()
		a.triggerWifiScan()
	})

	hudBtn := Rect{X: 48, Y: 1004, W: a.fb.Width - 96, H: 66}
	DrawButton(c, hudBtn, "Skip Setup → Open Status HUD", 21, false, false)
	a.addHit(hudBtn, func() {
		a.mu.Lock()
		a.wizardMode = false
		a.page = PageHUD
		a.mu.Unlock()
	})

	DrawTextCenter(c, cx, 1140, "USB Rescue SSH: root@172.16.42.1", 17, false, ColDim)
}

func (a *App) drawWifiList() {
	c := a.fb.Canvas
	if a.wizardMode {
		DrawText(c, 40, 114, "Step 1 of 3  •  Wi-Fi Network", 27, true, ColText)
	} else {
		backBtn := Rect{X: 32, Y: 78, W: 112, H: 46}
		DrawGlassCard(c, backBtn.X, backBtn.Y, backBtn.W, backBtn.H, 16, ogCardFill, ogCardBorder)
		DrawTextCenter(c, backBtn.X+backBtn.W/2, backBtn.Y+30, "‹ Back", 18, true, ColText)
		a.addHit(backBtn, func() {
			a.mu.Lock()
			dest := a.prevPage
			if dest == PageWifiList || dest == PageWifiPass {
				dest = PageSystem
			}
			a.page = dest
			a.dirty = true
			a.mu.Unlock()
			a.kickRender()
		})
		DrawText(c, 162, 112, "Wi-Fi & Saved APs", 28, true, ColText)
	}
	DrawText(c, 40, 148, truncateText(a.wifiStatus, a.fb.Width-250, 17, false), 17, false, ColMuted)

	scanBtn := Rect{X: a.fb.Width - 186, Y: 78, W: 146, H: 46}
	scanLbl := "Rescan"
	if a.scanning {
		scanLbl = "Scanning..."
	}
	DrawButton(c, scanBtn, scanLbl, 18, false, false)
	a.addHit(scanBtn, func() { a.triggerWifiScan() })

	// Nearby / Saved tabs + Add Manual AP button
	nearbyTab := Rect{X: 40, Y: 168, W: 204, H: 48}
	savedTab := Rect{X: 256, Y: 168, W: 224, H: 48}
	addBtn := Rect{X: 492, Y: 168, W: 188, H: 48}
	nFill, nBd, nFg := ogCardFill, ogCardBorder, ColMuted
	sFill, sBd, sFg := ogCardFill, ogCardBorder, ColMuted
	if a.wifiTab == 0 {
		nFill, nBd, nFg = ogAccentFill, ogAccentBd, bootCyan
	} else {
		sFill, sBd, sFg = ogAccentFill, ogAccentBd, bootCyan
	}
	DrawGlassCard(c, nearbyTab.X, nearbyTab.Y, nearbyTab.W, nearbyTab.H, 14, nFill, nBd)
	DrawTextCenter(c, nearbyTab.X+nearbyTab.W/2, nearbyTab.Y+31, fmt.Sprintf("Nearby (%d)", len(a.networks)), 17, a.wifiTab == 0, nFg)
	a.addHit(nearbyTab, func() {
		a.mu.Lock()
		a.wifiTab = 0
		a.wifiPage = 0
		a.dirty = true
		a.mu.Unlock()
	})
	DrawGlassCard(c, savedTab.X, savedTab.Y, savedTab.W, savedTab.H, 14, sFill, sBd)
	DrawTextCenter(c, savedTab.X+savedTab.W/2, savedTab.Y+31, fmt.Sprintf("Saved (%d)", len(a.savedWifis)), 17, a.wifiTab == 1, sFg)
	a.addHit(savedTab, func() {
		saved := LoadSavedWifis(wpaConfPath)
		a.mu.Lock()
		a.savedWifis = saved
		a.info.SavedWifiCount = len(saved)
		a.wifiTab = 1
		a.wifiPage = 0
		a.dirty = true
		a.mu.Unlock()
	})
	DrawGlassCard(c, addBtn.X, addBtn.Y, addBtn.W, addBtn.H, 14, color.RGBA{16, 185, 129, 28}, color.RGBA{52, 211, 153, 110})
	DrawTextCenter(c, addBtn.X+addBtn.W/2, addBtn.Y+31, "+ Save AP", 17, true, bootEmerald)
	a.addHit(addBtn, func() {
		a.mu.Lock()
		a.selSSID = ""
		a.passInput = ""
		a.showPass = true
		a.shift = false
		a.symbols = false
		a.wifiErr = ""
		a.wifiPassMode = 2
		a.page = PageWifiPass
		a.dirty = true
		a.mu.Unlock()
	})

	y := 232
	perPage := 5
	itemCount := len(a.networks)
	if a.wifiTab == 1 {
		itemCount = len(a.savedWifis)
	}
	totalPages := max(1, (itemCount+perPage-1)/perPage)
	if a.wifiPage >= totalPages {
		a.wifiPage = totalPages - 1
	}
	startIdx := a.wifiPage * perPage

	if a.wifiTab == 1 {
		if len(a.savedWifis) == 0 {
			DrawGlassCard(c, 40, y, a.fb.Width-80, 120, 20, ColSurface, ColBorderDim)
			DrawTextCenter(c, a.fb.Width/2, y+68, "No saved APs — tap + Save AP or connect", 20, false, ColMuted)
		}
		for i := startIdx; i < len(a.savedWifis) && i < startIdx+perPage; i++ {
			sw := a.savedWifis[i]
			r := Rect{X: 40, Y: y, W: a.fb.Width - 80, H: 102}
			isCurr := sw.SSID == a.info.WifiSSID && sw.SSID != ""
			border := color.RGBA{255, 255, 255, 18}
			if isCurr {
				border = color.RGBA{52, 211, 153, 120}
			}
			DrawGlassCard(c, r.X, r.Y, r.W, r.H, 20, color.RGBA{12, 18, 30, 205}, border)
			prioLbl := fmt.Sprintf("#%d", i+1)
			prioCol := ColMuted
			if i == 0 {
				prioLbl = "#1 PRI"
				prioCol = bootCyan
			}
			DrawPill(c, r.X+18, r.Y+33, prioLbl, 12, prioCol, color.RGBA{prioCol.R, prioCol.G, prioCol.B, 28}, color.RGBA{prioCol.R, prioCol.G, prioCol.B, 96})
			DrawText(c, r.X+104, r.Y+45, truncateText(sw.SSID, 270, 22, true), 22, true, ColText)
			secLbl := "WPA2"
			if sw.PSK == "" && sw.KeyMgmt == "NONE" {
				secLbl = "Open"
			}
			sub := secLbl + "  •  Tap to connect"
			if isCurr {
				sub = "Connected  •  " + firstNonEmpty(a.info.WifiIP, "no IP")
			} else if sw.ScanSSID {
				sub = secLbl + "  •  Hidden/Manual"
			}
			DrawText(c, r.X+104, r.Y+76, truncateText(sub, 270, 15, false), 15, false, ColMuted)

			if i > 0 {
				topHit := Rect{r.X + r.W - 216, r.Y + 22, 82, 58}
				DrawPill(c, topHit.X+2, r.Y+33, "↑ Top", 13, bootCyan, color.RGBA{34, 211, 238, 24}, color.RGBA{34, 211, 238, 96})
				ssidCopy := sw.SSID
				a.addHit(topHit, func() {
					go func() {
						if err := PromoteWifi(ssidCopy); err != nil {
							a.setToast(err.Error(), true)
						} else {
							saved := LoadSavedWifis(wpaConfPath)
							a.mu.Lock()
							a.savedWifis = saved
							a.setToastLocked(ssidCopy+" set as Primary (#1)", false)
							a.dirty = true
							a.mu.Unlock()
						}
						a.kickRender()
					}()
				})
			}
			forgetHit := Rect{r.X + r.W - 126, r.Y + 22, 110, 58}
			DrawPill(c, forgetHit.X+2, r.Y+33, "Forget", 14, ColRose, color.RGBA{48, 12, 24, 220}, color.RGBA{244, 63, 94, 120})
			ssidCopy := sw.SSID
			a.addHit(forgetHit, func() {
				a.showConfirm("Forget "+ssidCopy+"?", "Removes only this AP. Other saved backup APs stay ready for auto-failover.", "Forget", true, func() {
					a.mu.Lock()
					prev := a.info
					a.mu.Unlock()
					go func() {
						_ = ForgetWifi(ssidCopy)
						saved := LoadSavedWifis(wpaConfPath)
						info := RefreshSlowSysInfo(prev)
						info.SavedWifiCount = len(saved)
						a.mu.Lock()
						a.savedWifis = saved
						a.info = info
						a.setToastLocked("Removed "+ssidCopy, false)
						a.dirty = true
						a.mu.Unlock()
						a.kickRender()
					}()
				})
			})
			if !isCurr {
				tapRow := Rect{r.X, r.Y, r.W - 224, r.H}
				a.addHit(tapRow, func() { a.connectSavedWifiAsync(ssidCopy) })
			}
			y += 116
		}
		DrawTextCenter(c, a.fb.Width/2, 912, "Auto-failover: drops reconnect to the next saved AP automatically", 15, false, ColDim)
	} else {
		if len(a.networks) == 0 {
			DrawGlassCard(c, 40, y, a.fb.Width-80, 120, 20, ColSurface, ColBorderDim)
			emptyMsg := "No networks yet — tap Rescan"
			if a.scanning {
				emptyMsg = "Scanning 2.4 GHz networks..."
			}
			DrawTextCenter(c, a.fb.Width/2, y+68, emptyMsg, 21, false, ColMuted)
		}
		for i := startIdx; i < len(a.networks) && i < startIdx+perPage; i++ {
			netw := a.networks[i]
			r := Rect{X: 40, Y: y, W: a.fb.Width - 80, H: 102}
			isCurr := netw.SSID == a.info.WifiSSID && netw.SSID != ""
			isSaved := IsSavedWifi(a.savedWifis, netw.SSID)
			border := color.RGBA{255, 255, 255, 18}
			barCol := ColCyan
			if netw.Signal >= -62 {
				barCol = bootEmerald
			} else if netw.Signal < -78 {
				barCol = ColAmber
			}
			if isCurr {
				border = color.RGBA{52, 211, 153, 120}
			}
			DrawGlassCard(c, r.X, r.Y, r.W, r.H, 20, color.RGBA{12, 18, 30, 205}, border)
			DrawWifiBars(c, r.X+24, r.Y+38, netw.Signal, barCol)
			DrawText(c, r.X+74, r.Y+45, truncateText(netw.SSID, 330, 22, true), 22, true, ColText)
			sub := fmt.Sprintf("%d dBm", netw.Signal)
			if netw.Secure {
				sub += "  •  WPA2"
			} else {
				sub += "  •  Open"
			}
			if isCurr {
				sub = "Connected  •  " + firstNonEmpty(a.info.WifiIP, "no IP")
			} else if isSaved {
				sub += "  •  Tap to switch"
			}
			DrawText(c, r.X+74, r.Y+76, sub, 15, false, ColMuted)
			ssidCopy := netw.SSID
			if isCurr {
				// Keep Forget inside the Saved tab so accidental taps on Nearby never drop the live link.
				DrawPill(c, r.X+r.W-120, r.Y+33, "ACTIVE", 12, bootEmerald, color.RGBA{16, 185, 129, 32}, color.RGBA{52, 211, 153, 120})
			} else if isSaved {
				DrawPill(c, r.X+r.W-116, r.Y+33, "SAVED", 12, bootEmerald, color.RGBA{16, 185, 129, 28}, color.RGBA{52, 211, 153, 110})
				a.addHit(r, func() { a.connectSavedWifiAsync(ssidCopy) })
			} else {
				DrawText(c, r.X+r.W-46, r.Y+58, "›", 32, false, ColDim)
				a.addHit(r, func() {
					a.mu.Lock()
					a.selSSID = ssidCopy
					a.passInput = ""
					a.showPass = false
					a.shift = false
					a.symbols = false
					a.wifiErr = ""
					a.wifiPassMode = 0
					a.page = PageWifiPass
					a.mu.Unlock()
				})
			}
			y += 116
		}
	}

	if totalPages > 1 {
		py := 824
		prevB := Rect{X: 40, Y: py, W: 150, H: 52}
		if a.wifiPage > 0 {
			DrawButton(c, prevB, "← Prev", 18, false, false)
			a.addHit(prevB, func() {
				a.mu.Lock()
				if a.wifiPage > 0 {
					a.wifiPage--
					a.dirty = true
				}
				a.mu.Unlock()
			})
		} else {
			DrawGlassCard(c, prevB.X, prevB.Y, prevB.W, prevB.H, prevB.H/3, ColSurface, ColBorderDim)
			DrawTextCenter(c, prevB.X+prevB.W/2, prevB.Y+prevB.H/2+6, "← Prev", 18, false, ColDim)
		}
		DrawTextCenter(c, a.fb.Width/2, py+34, fmt.Sprintf("Page %d / %d", a.wifiPage+1, totalPages), 18, false, ColMuted)
		nextB := Rect{X: a.fb.Width - 190, Y: py, W: 150, H: 52}
		if a.wifiPage < totalPages-1 {
			DrawButton(c, nextB, "Next →", 18, false, false)
			a.addHit(nextB, func() {
				a.mu.Lock()
				if a.wifiPage < totalPages-1 {
					a.wifiPage++
					a.dirty = true
				}
				a.mu.Unlock()
			})
		} else {
			DrawGlassCard(c, nextB.X, nextB.Y, nextB.W, nextB.H, nextB.H/3, ColSurface, ColBorderDim)
			DrawTextCenter(c, nextB.X+nextB.W/2, nextB.Y+nextB.H/2+6, "Next →", 18, false, ColDim)
		}
	}

	if a.wizardMode {
		backBtn := Rect{X: 40, Y: a.fb.Height - 108, W: (a.fb.Width - 100) / 2, H: 70}
		DrawButton(c, backBtn, "← Back", 21, false, false)
		a.addHit(backBtn, func() {
			a.mu.Lock()
			a.page = PageWelcome
			a.dirty = true
			a.mu.Unlock()
		})

		nextBtn := Rect{X: backBtn.X + backBtn.W + 20, Y: a.fb.Height - 108, W: backBtn.W, H: 70}
		DrawButton(c, nextBtn, "Skip / Next →", 21, true, false)
		a.addHit(nextBtn, func() {
			a.mu.Lock()
			a.page = PageSecurity
			a.dirty = true
			a.mu.Unlock()
		})
	}
}

func (a *App) drawWifiPassword() {
	c := a.fb.Canvas
	if a.wifiPassMode == 2 {
		DrawText(c, 40, 114, "Add Saved Wi-Fi AP", 28, true, ColText)
		DrawText(c, 40, 152, "Step 1: Enter Network Name (SSID)", 20, false, ColCyan)
	} else if a.wifiPassMode == 1 {
		DrawText(c, 40, 114, "Save Backup Wi-Fi AP", 28, true, ColText)
		DrawText(c, 40, 152, truncateText(a.selSSID, a.fb.Width-80, 22, true), 22, true, ColCyan)
	} else {
		DrawText(c, 40, 114, "Connect to Wi-Fi", 28, true, ColText)
		DrawText(c, 40, 152, truncateText(a.selSSID, a.fb.Width-80, 22, true), 22, true, ColCyan)
	}

	box := Rect{X: 40, Y: 185, W: a.fb.Width - 180, H: 78}
	DrawGlassCard(c, box.X, box.Y, box.W, box.H, 16, ColSurfaceHi, ColBorder)
	shown := a.passInput
	if a.wifiPassMode != 2 && !a.showPass {
		shown = strings.Repeat("•", len([]rune(a.passInput)))
	}
	if shown == "" {
		hint := "Tap keys below (blank for open)"
		if a.wifiPassMode == 2 {
			hint = "e.g. HomeFiber_5G"
		}
		DrawText(c, box.X+22, box.Y+48, hint, 19, false, ColDim)
	} else {
		DrawText(c, box.X+22, box.Y+48, truncateText(shown, box.W-40, 24, false), 24, false, ColText)
	}

	if a.wifiPassMode != 2 {
		eyeBtn := Rect{X: box.X + box.W + 14, Y: 185, W: 86, H: 78}
		eyeLbl := "Show"
		if a.showPass {
			eyeLbl = "Hide"
		}
		DrawButton(c, eyeBtn, eyeLbl, 18, false, false)
		a.addHit(eyeBtn, func() {
			a.mu.Lock()
			a.showPass = !a.showPass
			a.dirty = true
			a.mu.Unlock()
		})
	}

	if a.wifiErr != "" {
		col := ColRose
		if a.connecting {
			col = ColCyan
		}
		DrawText(c, 42, 304, truncateText(a.wifiErr, a.fb.Width-84, 18, false), 18, false, col)
	}

	if a.wifiPassMode == 2 {
		cancelBtn := Rect{X: 40, Y: 332, W: 210, H: 66}
		DrawButton(c, cancelBtn, "← Back", 20, false, false)
		a.addHit(cancelBtn, func() {
			a.mu.Lock()
			a.wifiPassMode = 0
			a.page = PageWifiList
			a.dirty = true
			a.mu.Unlock()
		})
		nextBtn := Rect{X: 270, Y: 332, W: a.fb.Width - 310, H: 66}
		DrawButton(c, nextBtn, "Next: Password →", 21, true, false)
		a.addHit(nextBtn, func() { a.connectSelectedWifi() })
	} else {
		cancelBtn := Rect{X: 40, Y: 332, W: 168, H: 66}
		DrawButton(c, cancelBtn, "← Back", 19, false, false)
		a.addHit(cancelBtn, func() {
			a.mu.Lock()
			if !a.connecting {
				a.wifiPassMode = 0
				a.page = PageWifiList
				a.dirty = true
			}
			a.mu.Unlock()
		})

		saveBtn := Rect{X: 222, Y: 332, W: 196, H: 66}
		DrawButton(c, saveBtn, "Save Only", 19, false, false)
		a.addHit(saveBtn, func() { a.saveOnlySelectedWifi() })

		connBtn := Rect{X: 432, Y: 332, W: a.fb.Width - 472, H: 66}
		lbl := "Connect"
		if a.connecting {
			lbl = "Working..."
		}
		DrawButton(c, connBtn, lbl, 21, true, false)
		a.addHit(connBtn, func() {
			a.mu.Lock()
			a.wifiPassMode = 0
			a.mu.Unlock()
			a.connectSelectedWifi()
		})
	}

	a.drawKeyboard(435)
}

func (a *App) drawKeyboard(startY int) {
	c := a.fb.Canvas
	var rows [][]string
	if a.symbols {
		rows = [][]string{
			{"1", "2", "3", "4", "5", "6", "7", "8", "9", "0"},
			{"@", "#", "$", "%", "&", "-", "_", "+", "(", ")"},
			{"!", "\"", "'", ":", ";", "/", "?", ".", ",", "="},
			{"ABC", "*", "\\", "~", "^", "{", "}", "[", "]", "DEL"},
		}
	} else if a.shift {
		rows = [][]string{
			{"Q", "W", "E", "R", "T", "Y", "U", "I", "O", "P"},
			{"A", "S", "D", "F", "G", "H", "J", "K", "L", "@"},
			{"abc", "Z", "X", "C", "V", "B", "N", "M", "_", "DEL"},
			{"123", "-", ".", "!", "#", "$", "%", "&", "?", "/"},
		}
	} else {
		rows = [][]string{
			{"q", "w", "e", "r", "t", "y", "u", "i", "o", "p"},
			{"a", "s", "d", "f", "g", "h", "j", "k", "l", "@"},
			{"ABC", "z", "x", "c", "v", "b", "n", "m", "_", "DEL"},
			{"123", "-", ".", "!", "#", "$", "%", "&", "?", "/"},
		}
	}

	DrawGlassCard(c, 12, startY-16, a.fb.Width-24, 520, 22, color.RGBA{9, 14, 24, 245}, ColBorderDim)
	padX := 20
	gap := 6
	keyH := 86
	for ri, row := range rows {
		kw := (a.fb.Width - padX*2 - gap*(len(row)-1)) / len(row)
		ky := startY + ri*(keyH+10)
		for ki, label := range row {
			r := Rect{X: padX + ki*(kw+gap), Y: ky, W: kw, H: keyH}
			isSpec := label == "ABC" || label == "abc" || label == "123" || label == "DEL"
			fill := ColSurfaceHi
			col := ColText
			if isSpec {
				fill = color.RGBA{26, 40, 66, 240}
				col = ColCyan
			}
			DrawGlassCard(c, r.X, r.Y, r.W, r.H, 12, fill, ColBorderDim)
			fs := 23
			if len(label) > 1 {
				fs = 16
			}
			DrawTextCenter(c, r.X+r.W/2, r.Y+r.H/2+fs/3, label, fs, isSpec, col)
			k := label
			a.addHit(r, func() {
				a.mu.Lock()
				if a.connecting {
					a.mu.Unlock()
					return
				}
				switch k {
				case "DEL":
					runes := []rune(a.passInput)
					if len(runes) > 0 {
						a.passInput = string(runes[:len(runes)-1])
					}
				case "ABC":
					a.symbols = false
					a.shift = true
				case "abc":
					a.symbols = false
					a.shift = false
				case "123":
					a.symbols = true
				default:
					a.passInput += k
				}
				a.dirty = true
				a.mu.Unlock()
			})
		}
	}
	by := startY + 4*(keyH+10)
	clearBtn := Rect{X: 20, Y: by, W: 140, H: 84}
	DrawButton(c, clearBtn, "Clear", 20, false, true)
	a.addHit(clearBtn, func() {
		a.mu.Lock()
		if !a.connecting {
			a.passInput = ""
			a.dirty = true
		}
		a.mu.Unlock()
	})

	spaceBtn := Rect{X: 170, Y: by, W: 370, H: 84}
	DrawButton(c, spaceBtn, "Space", 20, false, false)
	a.addHit(spaceBtn, func() {
		a.mu.Lock()
		if !a.connecting {
			a.passInput += " "
			a.dirty = true
		}
		a.mu.Unlock()
	})

	okBtn := Rect{X: 550, Y: by, W: 150, H: 84}
	DrawButton(c, okBtn, "Done", 21, true, false)
	a.addHit(okBtn, func() { a.connectSelectedWifi() })
}

func (a *App) drawSecurity() {
	c := a.fb.Canvas
	DrawText(c, 40, 120, "Step 2 of 3  •  Security & SSH", 28, true, ColText)
	DrawText(c, 40, 156, "Protect root SSH before going online 24/7", 19, false, ColMuted)

	DrawGlassCard(c, 40, 210, a.fb.Width-80, 250, 22, ColSurface, ColBorder)
	DrawText(c, 70, 260, "Hostname:", 20, false, ColMuted)
	DrawText(c, 220, 260, a.info.Hostname, 22, true, ColText)

	DrawText(c, 70, 322, "Root Password:", 20, false, ColMuted)
	passDisplay := "Not changed yet (use generator)"
	pcol := ColAmber
	if a.newRootPass != "" {
		passDisplay = a.newRootPass
		pcol = bootEmerald
	} else if a.info.PassChanged {
		passDisplay = "Custom password set (hidden)"
		pcol = bootEmerald
	}
	DrawText(c, 70, 370, truncateText(passDisplay, a.fb.Width-140, 26, true), 26, true, pcol)
	if a.secMsg != "" {
		DrawText(c, 70, 422, truncateText(a.secMsg, a.fb.Width-140, 18, false), 18, false, bootEmerald)
	}

	genBtn := Rect{X: 40, Y: 500, W: a.fb.Width - 80, H: 78}
	DrawButton(c, genBtn, "Generate Strong Random Password", 22, false, false)
	a.addHit(genBtn, func() {
		pw := GenerateStrongPassword(12)
		err := SetRootPassword(pw)
		a.mu.Lock()
		if err == nil {
			a.newRootPass = pw
			a.passSaved = true
			a.info.PassChanged = true
			a.secMsg = "✓ Saved — write it down!"
		} else {
			a.secMsg = "Error: " + err.Error()
		}
		a.dirty = true
		a.mu.Unlock()
	})

	DrawGlassCard(c, 40, 616, a.fb.Width-80, 180, 20, ColSurface, ColBorderDim)
	DrawText(c, 70, 668, "Tip: Change later anytime via SSH", 20, true, ColText)
	DrawText(c, 70, 708, "ssh root@"+firstNonEmpty(a.info.WifiIP, a.info.USBIP, "172.16.42.1"), 19, false, ColCyan)
	DrawText(c, 70, 748, "and run: passwd", 19, false, ColMuted)

	backBtn := Rect{X: 40, Y: a.fb.Height - 108, W: (a.fb.Width - 100) / 2, H: 70}
	DrawButton(c, backBtn, "← Back", 21, false, false)
	a.addHit(backBtn, func() {
		a.mu.Lock()
		a.page = PageWifiList
		a.dirty = true
		a.mu.Unlock()
	})

	nextBtn := Rect{X: backBtn.X + backBtn.W + 20, Y: a.fb.Height - 108, W: backBtn.W, H: 70}
	DrawButton(c, nextBtn, "Next: Services →", 21, true, false)
	a.addHit(nextBtn, func() {
		a.mu.Lock()
		prev := a.info
		a.page = PageStack
		a.dirty = true
		a.mu.Unlock()
		go func() {
			info := RefreshSlowSysInfo(prev)
			a.mu.Lock()
			a.info = info
			a.dirty = true
			a.mu.Unlock()
			a.kickRender()
		}()
	})
}

func (a *App) triggerStack(action, label string) {
	a.mu.Lock()
	if a.stackBusy {
		a.mu.Unlock()
		return
	}
	prev := a.info
	a.stackBusy = true
	a.stackMsg = label + "..."
	a.dirty = true
	a.mu.Unlock()

	go func() {
		err := RunStackAction(action)
		info := RefreshSlowSysInfo(prev)
		a.mu.Lock()
		a.stackBusy = false
		if err != nil {
			a.stackMsg = "Error: " + truncateText(err.Error(), 460, 18, false)
			a.setToastLocked(label+" failed", true)
		} else {
			a.stackMsg = "✓ " + label + " complete!"
			a.setToastLocked(label+" done!", false)
		}
		a.info = info
		a.dirty = true
		a.mu.Unlock()
		a.kickRender()
	}()
}

func (a *App) drawStack() {
	c := a.fb.Canvas
	title := "Install / Repair Server Stack"
	if a.wizardMode {
		title = "Step 3 of 3  •  Server Stack"
	}
	DrawText(c, 40, 118, title, 27, true, ColText)
	sub := "Install web, PHP & database services"
	if a.stackMsg != "" {
		sub = a.stackMsg
	}
	DrawText(c, 40, 154, truncateText(sub, a.fb.Width-80, 18, false), 18, false, ColCyan)

	si := a.info
	phpTitle := firstNonEmpty(si.PHPLabel, "PHP FPM")
	phpDesc := firstNonEmpty(si.PHPUnit, "php-fpm") + " + Composer"
	items := []struct {
		title  string
		desc   string
		active bool
		action string
	}{
		{"Nginx", "Reverse proxy & PHP vhosts", si.SvcNginx, "install-web"},
		{phpTitle, phpDesc, si.SvcPHP, "install-web"},
		{"MariaDB", "MySQL server (127.0.0.1:3306)", si.SvcMariaDB, "install-db"},
		{"phpMyAdmin", "Web DB manager (/usr/share/phpmyadmin)", si.HasPMA, "install-pma"},
	}

	y := 196
	for _, it := range items {
		r := Rect{X: 40, Y: y, W: a.fb.Width - 80, H: 112}
		bc := color.RGBA{255, 255, 255, 18}
		badge := "Install"
		bcol := ColAmber
		if it.active {
			bc = color.RGBA{52, 211, 153, 115}
			badge = "Ready"
			bcol = bootEmerald
		}
		DrawGlassCard(c, r.X, r.Y, r.W, r.H, 20, color.RGBA{12, 18, 30, 210}, bc)
		FillRoundRect(c, r.X+26, r.Y+46, 18, 18, 9, bcol)
		DrawText(c, r.X+60, r.Y+48, it.title, 24, true, ColText)
		DrawText(c, r.X+60, r.Y+82, it.desc, 17, false, ColMuted)
		bw := MeasureText(badge, 18, true) + 28
		FillRoundRect(c, r.X+r.W-bw-20, r.Y+36, bw, 40, 12, color.RGBA{22, 34, 56, 240})
		DrawTextCenter(c, r.X+r.W-20-bw/2, r.Y+63, badge, 18, true, bcol)

		act, titleCopy, active := it.action, it.title, it.active
		a.addHit(r, func() {
			if !active {
				a.triggerStack(act, "Installing "+titleCopy)
			}
		})
		y += 128
	}

	allBtn := Rect{X: 40, Y: 726, W: a.fb.Width - 80, H: 78}
	allLbl := "Install All Missing Services"
	if a.stackBusy {
		allLbl = "Working... please wait"
		DrawGlassCard(c, allBtn.X, allBtn.Y, allBtn.W, allBtn.H, allBtn.H/3, ColSurface, ColBorderDim)
		DrawTextCenter(c, allBtn.X+allBtn.W/2, allBtn.Y+allBtn.H/2+7, allLbl, 22, false, ColDim)
	} else {
		DrawButton(c, allBtn, allLbl, 22, false, false)
		a.addHit(allBtn, func() { a.triggerStack("install-all", "Full stack setup") })
	}

	if a.wizardMode {
		backBtn := Rect{X: 40, Y: a.fb.Height - 108, W: (a.fb.Width - 100) / 2, H: 70}
		DrawButton(c, backBtn, "← Back", 21, false, false)
		a.addHit(backBtn, func() {
			a.mu.Lock()
			a.page = PageSecurity
			a.dirty = true
			a.mu.Unlock()
		})

		nextBtn := Rect{X: backBtn.X + backBtn.W + 20, Y: a.fb.Height - 108, W: backBtn.W, H: 70}
		DrawButton(c, nextBtn, "Finish Setup →", 22, true, false)
		a.addHit(nextBtn, func() {
			_ = os.MkdirAll("/etc/portix", 0755)
			_ = os.WriteFile(setupDoneFile, []byte(time.Now().Format(time.RFC3339)+"\n"), 0644)
			a.mu.Lock()
			prev := a.info
			a.page = PageSummary
			a.dirty = true
			a.mu.Unlock()
			go func() {
				info := RefreshSlowSysInfo(prev)
				a.mu.Lock()
				a.info = info
				a.dirty = true
				a.mu.Unlock()
				a.kickRender()
			}()
		})
	} else {
		backBtn := Rect{X: 40, Y: a.fb.Height - 108, W: a.fb.Width - 80, H: 70}
		DrawButton(c, backBtn, "← Back to Services", 21, true, false)
		a.addHit(backBtn, func() {
			a.mu.Lock()
			a.page = PageServices
			a.dirty = true
			a.mu.Unlock()
		})
	}
}

func (a *App) drawSummary() {
	c := a.fb.Canvas
	cx := a.fb.Width / 2
	a.glowEmerald.blitAdd(c, cx, 210, 0.35)
	FillRoundRect(c, cx-52, 158, 104, 104, 52, color.RGBA{16, 185, 129, 240})
	DrawTextCenter(c, cx, 228, "✓", 56, true, color.RGBA{6, 9, 15, 255})

	DrawTextCenter(c, cx, 326, "PortixOS Is Ready!", 40, true, ColText)
	sumSub := "Your J5 Prime server is live"
	if a.info.OSCodename != "" {
		sumSub = formatVersionWithCodename(a.info.OSVersion, a.info.OSCodename) + "  •  Server is live"
	}
	DrawTextCenter(c, cx, 366, truncateText(sumSub, a.fb.Width-80, 21, false), 21, false, ColMuted)

	ip := firstNonEmpty(a.info.WifiIP, a.info.USBIP, "172.16.42.1")
	panelURL := "http://" + ip + ":8443/setup"
	if a.info.PanelConfigured {
		if a.info.PanelDomain != "" {
			panelURL = "https://" + a.info.PanelDomain
		} else {
			panelURL = "http://" + ip + ":8443"
		}
	}
	sshStr := "ssh root@" + ip
	if a.info.SSHDomain != "" {
		sshStr = "ssh root@" + a.info.SSHDomain
	}
	rows := [][2]string{
		{"Wi-Fi", firstNonEmpty(a.info.WifiSSID, "Not connected (USB active)")},
		{"Wi-Fi IP", firstNonEmpty(a.info.WifiIP, "—")},
		{"USB IP", firstNonEmpty(a.info.USBIP, "172.16.42.1")},
		{"Web Panel", panelURL},
		{"SSH", sshStr},
		{"Docker", boolLabel(a.info.SvcDocker, "Active", "Stopped")},
	}
	DrawGlassCard(c, 40, 414, a.fb.Width-80, 380, 24, ColSurface, ColBorder)
	for i, rw := range rows {
		ry := 466 + i*58
		DrawText(c, 70, ry, rw[0], 19, false, ColMuted)
		vw := MeasureText(rw[1], 19, true)
		col := ColText
		if i == 3 {
			col = ColCyan
		} else if i == 5 && a.info.SvcDocker {
			col = bootEmerald
		}
		DrawText(c, a.fb.Width-70-vw, ry, truncateText(rw[1], 420, 19, true), 19, true, col)
		if i < len(rows)-1 {
			FillRoundRect(c, 70, ry+20, a.fb.Width-140, 1, 0, color.RGBA{255, 255, 255, 16})
		}
	}

	if a.newRootPass != "" {
		DrawGlassCard(c, 40, 824, a.fb.Width-80, 84, 18, color.RGBA{10, 46, 36, 220}, bootEmerald)
		DrawTextCenter(c, cx, 876, truncateText("Root Pass: "+a.newRootPass, a.fb.Width-120, 24, true), 24, true, bootEmerald)
	}

	hudBtn := Rect{X: 48, Y: 950, W: a.fb.Width - 96, H: 84}
	DrawButton(c, hudBtn, "Open Live Status HUD", 24, true, false)
	a.addHit(hudBtn, func() {
		a.mu.Lock()
		a.wizardMode = false
		a.page = PageHUD
		a.dirty = true
		a.mu.Unlock()
	})

	sleepBtn := Rect{X: 48, Y: 1054, W: a.fb.Width - 96, H: 66}
	DrawButton(c, sleepBtn, "Sleep Screen (Keep Server On)", 20, false, false)
	a.addHit(sleepBtn, func() {
		a.mu.Lock()
		a.wizardMode = false
		a.page = PageHUD
		a.awake = false
		a.fb.Sleep()
		a.mu.Unlock()
	})
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func boolLabel(b bool, t, f string) string {
	if b {
		return t
	}
	return f
}

func maxF(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}
