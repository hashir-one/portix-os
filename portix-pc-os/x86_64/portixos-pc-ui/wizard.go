package main

import (
	"fmt"
	"image/color"
	"os"
	"strings"
	"time"
)

type wizHit struct {
	rect   HitRect
	action string
	arg    int
	str    string
}

type wizWifiMsg struct {
	list   []WifiNet
	status WifiStatus
	note   string
}

// WizardState manages the clickable Obsidian Liquid Glass Portable First-Time Setup Wizard.
type WizardState struct {
	Step         int // 0=Network & Wi-Fi, 1=Identity/Password/Time, 2=Laptop Care & Firewall, 3=Ready
	Hostname     string
	Password     string
	ShowPW       bool
	Timezone     string
	Keymap       string
	LidPolicy    string
	IdleBlankSec int
	EnableFW     bool
	ActiveField  int // 0=hostname, 1=password, 2=manualSSID, 3=wifiPass
	WifiList     []WifiNet
	WifiScanning bool
	WifiModal    bool
	HiddenSSID   bool
	WifiSSID     string
	WifiPSK      string
	WifiStatus   string
	StatusMsg    string
	CurX, CurY   int
	ShowCursor   bool
	hits         []wizHit
}

func NewWizardState() *WizardState {
	h, _ := os.Hostname()
	if h == "" {
		h = "toshiba-a505"
	}
	return &WizardState{
		Step:         0,
		Hostname:     h,
		Timezone:     "Asia/Kolkata",
		Keymap:       "us",
		LidPolicy:    "server",
		IdleBlankSec: 300,
		EnableFW:     true,
	}
}

func (ws *WizardState) reg(r HitRect, action string, arg int, str string) {
	ws.hits = append(ws.hits, wizHit{rect: r, action: action, arg: arg, str: str})
}

func (ws *WizardState) hovered(r HitRect) bool {
	return ws.ShowCursor && r.Contains(ws.CurX, ws.CurY)
}

// RenderWizard draws the clickable Obsidian Liquid Glass First-Time Setup Wizard (1366x768 ready!).
func RenderWizard(fb *Framebuffer, ws *WizardState, snap SysSnapshot) {
	dst := fb.Canvas
	w, h := fb.Width, fb.Height
	ws.hits = ws.hits[:0]
	blitAmbientBg(dst)

	cw := min(980, w-48)
	ch := min(620, h-48)
	cx := (w - cw) / 2
	cy := (h - ch) / 2

	drawShadowedWindow(dst, cx, cy, cw, ch, 18, ColContent, ColBorder)
	DrawMiniHexIcon(dst, float64(cx+44), float64(cy+42), 1.65)
	drawText(dst, cx+74, cy+42, "Welcome to PortixOS PC", 21, true, ColText)
	drawText(dst, cx+74, cy+62, "Portable First-Time Setup  •  Mouse & Keyboard Supported", 12, false, ColMuted)
	fillRect(dst, cx+24, cy+80, cw-48, 1, ColDivider)

	steps := []string{"1. Network & Wi-Fi", "2. Identity & Security", "3. Laptop Care", "4. Ready"}
	sx := cx + 28
	for i, s := range steps {
		bg, fg, brd := ColCard, ColMuted, ColBorderDim
		if i == ws.Step {
			bg, fg, brd = ColCyanSoft, ColCyan, ColBorder
		} else if i < ws.Step {
			bg, fg, brd = ColEmeraldBg, ColEmerald, ColEmerald
		}
		sx += drawPill(dst, sx, cy+96, s, 11, bg, fg, brd) + 10
	}

	bx := cx + 28
	bw := cw - 56
	by := cy + 148

	switch ws.Step {
	case 0:
		drawText(dst, bx, by, "Connect Ethernet or Wi-Fi", 18, true, ColText)
		sr := HitRect{X: bx + bw - 266, Y: by - 16, W: 126, H: 32}
		hr := HitRect{X: bx + bw - 130, Y: by - 16, W: 130, H: 32}
		scanLbl := "Scan Wi-Fi"
		if ws.WifiScanning {
			scanLbl = "Scanning…"
		}
		ws.reg(drawButton(dst, sr.X, sr.Y, sr.W, sr.H, scanLbl, "secondary", ws.hovered(sr)), "scan-wifi", 0, "")
		ws.reg(drawButton(dst, hr.X, hr.Y, hr.W, hr.H, "+ Hidden SSID", "secondary", ws.hovered(hr)), "wifi-hidden", 0, "")

		// Connection & diagnostic status card
		ny := by + 26
		netCol, netTxt := ColAmber, "Offline — plug Ethernet or pick a Wi-Fi network below"
		if snap.PrimaryIP != "Offline" && snap.PrimaryIP != "" {
			netCol, netTxt = ColEmerald, fmt.Sprintf("Connected: %s  •  %s  (http://%s:8443)", snap.PrimaryNIC, snap.PrimaryIP, snap.PrimaryIP)
		}
		drawGlassCard(dst, bx, ny, bw, 56, 12, ColCard, ColBorderDim)
		fillRoundRect(dst, bx+18, ny+22, 12, 12, 6, netCol)
		drawText(dst, bx+40, ny+33, netTxt, 13, true, netCol)
		ny += 68

		// Radio / A505 Fn+F8 diagnostic banner
		if snap.Wifi.HardBlocked || snap.Wifi.SoftBlocked || snap.Wifi.Iface == "" {
			bCol, bBg := ColAmber, ColAmberBg
			msg := snap.Wifi.Diag
			if msg == "" {
				msg = "No Wi-Fi interface detected yet. Check firmware (rtl8192se) or plug Ethernet."
			}
			drawGlassCard(dst, bx, ny, bw, 56, 12, bBg, bCol)
			drawText(dst, bx+18, ny+33, truncateText(msg, bw-170, 12, false), 12, true, bCol)
			if snap.Wifi.SoftBlocked || snap.Wifi.Iface != "" {
				ur := HitRect{X: bx + bw - 140, Y: ny + 12, W: 124, H: 32}
				ws.reg(drawButton(dst, ur.X, ur.Y, ur.W, ur.H, "Unblock Radio", "primary", ws.hovered(ur)), "wifi-unblock", 0, "")
			}
			ny += 68
		} else {
			chip := snap.Wifi.Chip
			if chip == "" {
				chip = snap.Wifi.Iface
			}
			drawText(dst, bx, ny+14, fmt.Sprintf("Adapter: %s (%s • %s)", snap.Wifi.Iface, chip, snap.Wifi.Driver), 12, false, ColMuted)
			ny += 26
		}

		if ws.WifiStatus != "" {
			drawText(dst, bx, ny+12, ws.WifiStatus, 12, true, ColCyan)
			ny += 24
		}

		if len(ws.WifiList) == 0 {
			drawGlassCard(dst, bx, ny+8, bw, 96, 12, ColSurfaceHi, ColBorderDim)
			drawText(dst, bx+22, ny+42, "Ready to Scan Nearby Wi-Fi Networks", 14, true, ColText)
			drawText(dst, bx+22, ny+68, "Click 'Scan Wi-Fi' above (or '+ Hidden SSID' for hidden networks). You can also continue offline.", 12, false, ColMuted)
		} else {
			for _, wn := range ws.WifiList {
				if ny+46 > cy+ch-86 {
					break
				}
				wr := HitRect{X: bx, Y: ny, W: bw, H: 44}
				bg, brd := ColCard, ColBorderDim
				if ws.hovered(wr) {
					bg, brd = ColCardHi, ColBorder
				}
				drawGlassCard(dst, wr.X, wr.Y, wr.W, wr.H, 10, bg, brd)
				DrawWifiBars(dst, bx+16, ny+14, wn.SignalDBm, ColCyan)
				drawText(dst, bx+50, ny+27, wn.SSID, 13, true, ColText)
				sec := "Open"
				if wn.Secured {
					sec = "WPA2/3"
				}
				drawTextRight(dst, bx+bw-18, ny+27, fmt.Sprintf("%s  •  %d dBm", sec, wn.SignalDBm), 11, false, ColMuted)
				ws.reg(wr, "wifi-pick", 0, wn.SSID)
				ny += 50
			}
		}

	case 1:
		drawText(dst, bx, by, "Identity, Password & Regional Settings", 18, true, ColText)
		fy := by + 26
		drawText(dst, bx, fy, "HOSTNAME", 10, true, ColMuted)
		hr := HitRect{X: bx, Y: fy + 10, W: bw, H: 42}
		drawGlassCard(dst, hr.X, hr.Y, hr.W, hr.H, 10, ColBg, fieldBorder(ws.ActiveField == 0))
		ht := ws.Hostname
		if ws.ActiveField == 0 {
			ht += "_"
		}
		drawText(dst, hr.X+14, hr.Y+26, ht, 14, true, ColText)
		ws.reg(hr, "field", 0, "")

		py := fy + 70
		drawText(dst, bx, py, "ROOT / SSH PASSWORD  (blank keeps 'portixos')", 10, true, ColMuted)
		pr := HitRect{X: bx, Y: py + 10, W: bw - 104, H: 42}
		drawGlassCard(dst, pr.X, pr.Y, pr.W, pr.H, 10, ColBg, fieldBorder(ws.ActiveField == 1))
		pDisp := strings.Repeat("•", len(ws.Password))
		if ws.ShowPW {
			pDisp = ws.Password
		}
		if ws.ActiveField == 1 {
			pDisp += "_"
		}
		drawText(dst, pr.X+14, pr.Y+26, pDisp, 14, true, ColText)
		ws.reg(pr, "field", 1, "")
		sLbl := "Show"
		if ws.ShowPW {
			sLbl = "Hide"
		}
		sr := HitRect{X: bx + bw - 94, Y: py + 10, W: 94, H: 42}
		ws.reg(drawButton(dst, sr.X, sr.Y, sr.W, sr.H, sLbl, "secondary", ws.hovered(sr)), "toggle-pw", 0, "")
		sc, scLbl := PasswordStrength(ws.Password)
		scCol := []color.RGBA{ColDim, ColRose, ColAmber, ColCyan, ColEmerald}[sc]
		drawProgressBar(dst, bx, py+60, bw-178, 5, float64(sc)/4.0, scCol)
		drawTextRight(dst, bx+bw, py+66, scLbl, 11, true, scCol)

		ty := py + 92
		drawText(dst, bx, ty, "TIMEZONE  (chrony NTP auto-sync)", 10, true, ColMuted)
		tx := bx
		for _, tz := range tzOptions {
			tw := measureText(tz, 12, true) + 26
			tr := HitRect{X: tx, Y: ty + 14, W: tw, H: 36}
			sel := ws.Timezone == tz
			bg, fg, brd := ColCard, ColMuted, ColBorderDim
			if sel {
				bg, fg, brd = ColCyanSoft, ColCyan, color.RGBA{56, 189, 248, 145}
			}
			drawGlassCard(dst, tr.X, tr.Y, tr.W, tr.H, 18, bg, brd)
			drawTextCenter(dst, tr.X+tr.W/2, tr.Y+22, tz, 12, true, fg)
			ws.reg(tr, "tz", 0, tz)
			tx += tw + 10
		}

		ky := ty + 78
		drawText(dst, bx, ky, "KEYBOARD LAYOUT", 10, true, ColMuted)
		kx := bx
		for _, km := range []struct{ c, l string }{{"us", "English (US)"}, {"gb", "English (UK)"}} {
			kw := 160
			kr := HitRect{X: kx, Y: ky + 14, W: kw, H: 36}
			sel := ws.Keymap == km.c
			bg, fg, brd := ColCard, ColMuted, ColBorderDim
			if sel {
				bg, fg, brd = ColCyanSoft, ColCyan, color.RGBA{56, 189, 248, 145}
			}
			drawGlassCard(dst, kr.X, kr.Y, kr.W, kr.H, 18, bg, brd)
			drawTextCenter(dst, kr.X+kr.W/2, kr.Y+22, km.l, 12, true, fg)
			ws.reg(kr, "keymap", 0, km.c)
			kx += kw + 10
		}

	case 2:
		drawText(dst, bx, by, "Laptop Lid Care, Screen Blank & Firewall", 18, true, ColText)
		opts := []struct{ k, t, d string }{
			{"server", "Server Mode (Recommended)", "Never suspend when lid closes; turn LCD backlight OFF (0%) to save heat & power."},
			{"ignore", "Ignore Lid Only", "Keep both server services and screen awake when lid closes."},
			{"suspend", "Traditional Suspend", "Sleep the laptop when lid closes (hosted apps pause)."},
		}
		oy := by + 24
		for _, o := range opts {
			r := HitRect{X: bx, Y: oy, W: bw, H: 60}
			sel := ws.LidPolicy == o.k
			bg, brd := ColCard, ColBorderDim
			if sel {
				bg, brd = ColCyanSoft, color.RGBA{56, 189, 248, 145}
			}
			drawGlassCard(dst, r.X, r.Y, r.W, r.H, 12, bg, brd)
			drawRadioCircle(dst, bx+26, oy+30, 8, sel)
			drawText(dst, bx+48, oy+25, o.t, 14, true, ColText)
			drawText(dst, bx+48, oy+44, o.d, 12, false, ColMuted)
			ws.reg(r, "lid", 0, o.k)
			oy += 70
		}

		drawText(dst, bx, oy+14, "SCREEN IDLE AUTO-BLANK  (wakes on mouse or key)", 10, true, ColMuted)
		ix := bx
		for _, opt := range []struct {
			sec int
			lbl string
		}{{0, "Never"}, {120, "2 min"}, {300, "5 min"}, {900, "15 min"}, {1800, "30 min"}} {
			ir := HitRect{X: ix, Y: oy + 26, W: 92, H: 34}
			sel := ws.IdleBlankSec == opt.sec
			bg, fg, brd := ColCard, ColMuted, ColBorderDim
			if sel {
				bg, fg, brd = ColCyanSoft, ColCyan, color.RGBA{56, 189, 248, 145}
			}
			drawGlassCard(dst, ir.X, ir.Y, ir.W, ir.H, 17, bg, brd)
			drawTextCenter(dst, ir.X+ir.W/2, ir.Y+21, opt.lbl, 12, true, fg)
			ws.reg(ir, "idle", opt.sec, "")
			ix += 102
		}

		fr := HitRect{X: bx, Y: oy + 80, W: bw, H: 58}
		fBg, fBrd := ColCard, ColBorderDim
		if ws.EnableFW {
			fBg, fBrd = ColEmeraldBg, color.RGBA{16, 185, 129, 130}
		}
		drawGlassCard(dst, fr.X, fr.Y, fr.W, fr.H, 12, fBg, fBrd)
		if ws.EnableFW {
			drawCheckCircle(dst, bx+26, fr.Y+29, 9, ColEmeraldBg, ColEmerald)
		} else {
			fillRoundRect(dst, bx+17, fr.Y+20, 18, 18, 5, ColSurfaceHi)
		}
		drawText(dst, bx+48, fr.Y+25, "Enable Multi-NIC Firewall (Default-DROP LAN-only)", 13, true, ColText)
		drawText(dst, bx+48, fr.Y+44, "Allows SSH (:22) & Panel (:8443) from RFC1918 LAN; preserves Docker chains.", 11, false, ColMuted)
		ws.reg(fr, "toggle-fw", 0, "")

	default:
		drawCheckCircle(dst, bx+26, by+22, 20, ColEmeraldBg, ColEmerald)
		drawText(dst, bx+58, by+22, "Ready to Launch PortixOS PC!", 22, true, ColEmerald)
		drawText(dst, bx+58, by+44, "You can adjust Wi-Fi and every setting anytime inside the Server HUD.", 13, false, ColMuted)
		pwTxt := "Default ('portixos') — change in Settings!"
		if ws.Password != "" {
			pwTxt = "Custom root/SSH password set"
		}
		fwTxt := "Enabled"
		if !ws.EnableFW {
			fwTxt = "Disabled"
		}
		rows := [][2]string{
			{"Hostname", ws.Hostname},
			{"Network / IP", snap.PrimaryNIC + "  •  " + snap.PrimaryIP},
			{"Timezone / Keymap", ws.Timezone + "  •  " + strings.ToUpper(ws.Keymap)},
			{"Root Password", pwTxt},
			{"Lid Policy / Auto-Blank", strings.ToUpper(ws.LidPolicy) + fmt.Sprintf("  •  %ds", ws.IdleBlankSec)},
			{"Firewall", fwTxt},
		}
		drawGlassCard(dst, bx, by+74, bw, len(rows)*40+20, 14, ColCard, ColBorderDim)
		ry := by + 104
		for i, rw := range rows {
			drawText(dst, bx+20, ry, rw[0], 13, false, ColMuted)
			drawTextRight(dst, bx+bw-20, ry, rw[1], 13, true, ColText)
			if i < len(rows)-1 {
				fillRect(dst, bx+20, ry+12, bw-40, 1, ColDivider)
			}
			ry += 40
		}
	}

	if ws.StatusMsg != "" {
		drawText(dst, bx, cy+ch-80, ws.StatusMsg, 12, true, ColAmber)
	}

	// Bottom action bar
	barY := cy + ch - 64
	fillRect(dst, cx+1, barY, cw-2, 1, ColDivider)
	if ws.Step > 0 {
		br := HitRect{X: bx, Y: barY + 13, W: 112, H: 38}
		ws.reg(drawButton(dst, br.X, br.Y, br.W, br.H, "< Back", "secondary", ws.hovered(br)), "back", 0, "")
	} else {
		drawText(dst, bx, barY+36, "Tip: On Satellite A505, Fn+F8 toggles Wi-Fi & Fn+F5 toggles touchpad.", 11, false, ColDim)
	}
	nLbl := "Continue >"
	if ws.Step == 3 {
		nLbl = "Save & Open HUD"
	}
	nr := HitRect{X: cx + cw - 196, Y: barY + 13, W: 168, H: 38}
	ws.reg(drawButton(dst, nr.X, nr.Y, nr.W, nr.H, nLbl, "primary", ws.hovered(nr)), "next", 0, "")

	// Wi-Fi Passphrase / Hidden SSID modal
	if ws.WifiModal {
		FillDimOverlay(dst, 175)
		mw, mh := min(480, w-64), 272
		if !ws.HiddenSSID {
			mh = 216
		}
		mx, my := (w-mw)/2, (h-mh)/2
		drawShadowedWindow(dst, mx, my, mw, mh, 16, ColSurface, ColBorder)
		title := "Connect to Wi-Fi"
		if ws.HiddenSSID {
			title = "Join Hidden Wi-Fi Network"
		}
		drawText(dst, mx+26, my+38, title, 17, true, ColText)
		iy := my + 56
		ws.hits = ws.hits[:0]
		if ws.HiddenSSID {
			drawText(dst, mx+26, iy+10, "NETWORK NAME (SSID)", 10, true, ColMuted)
			sr := HitRect{X: mx + 26, Y: iy + 18, W: mw - 52, H: 38}
			drawGlassCard(dst, sr.X, sr.Y, sr.W, sr.H, 9, ColBg, fieldBorder(ws.ActiveField == 2))
			stxt := ws.WifiSSID
			if ws.ActiveField == 2 {
				stxt += "_"
			}
			drawText(dst, sr.X+12, sr.Y+24, stxt, 13, true, ColText)
			ws.reg(sr, "field", 2, "")
			iy += 66
		} else {
			drawText(dst, mx+26, iy+12, ws.WifiSSID, 13, true, ColCyan)
			iy += 24
		}
		drawText(dst, mx+26, iy+10, "PASSWORD (blank for Open)", 10, true, ColMuted)
		pr := HitRect{X: mx + 26, Y: iy + 18, W: mw - 52, H: 38}
		drawGlassCard(dst, pr.X, pr.Y, pr.W, pr.H, 9, ColBg, fieldBorder(ws.ActiveField == 3))
		ptxt := strings.Repeat("•", len(ws.WifiPSK))
		if ws.ShowPW {
			ptxt = ws.WifiPSK
		}
		if ws.ActiveField == 3 {
			ptxt += "_"
		}
		drawText(dst, pr.X+12, pr.Y+24, ptxt, 13, true, ColText)
		ws.reg(pr, "field", 3, "")

		cr := HitRect{X: mx + 26, Y: my + mh - 56, W: 112, H: 36}
		jr := HitRect{X: mx + mw - 146, Y: my + mh - 56, W: 120, H: 36}
		ws.reg(drawButton(dst, cr.X, cr.Y, cr.W, cr.H, "Cancel", "secondary", ws.hovered(cr)), "wifi-cancel", 0, "")
		ws.reg(drawButton(dst, jr.X, jr.Y, jr.W, jr.H, "Connect", "primary", ws.hovered(jr)), "wifi-connect", 0, "")
	}

	if fb.mem == nil && ws.ShowCursor {
		drawCursor(dst, ws.CurX, ws.CurY)
	}
}

func (ws *WizardState) ApplyAndFinish() error {
	_ = os.MkdirAll("/etc/portix", 0755)
	if h := strings.TrimSpace(ws.Hostname); h != "" {
		_ = CtlSysSet("hostname", h)
	}
	if ws.Password != "" {
		_ = CtlPasswd(ws.Password)
	}
	_ = CtlSysSet("tz", ws.Timezone)
	_ = CtlSysSet("keymap", ws.Keymap)
	_ = CtlSysSet("lid", ws.LidPolicy)
	_ = CtlSysSet("idle-blank", fmt.Sprintf("%d", ws.IdleBlankSec))
	if ws.EnableFW {
		_ = CtlSysSet("firewall", "on")
	} else {
		_ = CtlSysSet("firewall", "off")
	}
	SetLidPolicy(ws.LidPolicy)
	return os.WriteFile(setupDoneFile, []byte("done\n"), 0644)
}

// RunSetupWizard runs the clickable, async-Wi-Fi Setup Wizard and transitions cleanly to HUD.
func RunSetupWizard(fb *Framebuffer, in *InputManager) {
	ws := NewWizardState()
	ws.CurX, ws.CurY = fb.Width/2, fb.Height/2
	ws.ShowCursor = true
	snap := CollectSnapshot()
	if snap.Settings.Hostname != "" {
		ws.Hostname = snap.Settings.Hostname
	}
	if snap.Settings.Timezone != "" {
		ws.Timezone = snap.Settings.Timezone
	}
	fb.SetCursorState(ws.CurX, ws.CurY, true)
	RenderWizard(fb, ws, snap)
	fb.Present()

	wifiCh := make(chan wizWifiMsg, 2)
	hitIndex := func(x, y int) int {
		for i := len(ws.hits) - 1; i >= 0; i-- {
			if ws.hits[i].rect.Contains(x, y) {
				return i
			}
		}
		return -1
	}
	hoverSig := -1

	for {
		needFull := false
		select {
		case m := <-wifiCh:
			ws.WifiScanning = false
			if m.list != nil {
				ws.WifiList = m.list
			}
			if m.status.Iface != "" || m.status.Chip != "" || m.status.Diag != "" {
				snap.Wifi = m.status
			}
			if m.note != "" {
				ws.WifiStatus = m.note
			}
			snap.PrimaryNIC, snap.PrimaryIP = readPrimaryIP()
			needFull = true

		case ev := <-in.Events:
			switch ev.Kind {
			case "move":
				ws.CurX, ws.CurY = ev.X, ev.Y
				ws.ShowCursor = true
				idx := hitIndex(ev.X, ev.Y)
				if idx != hoverSig {
					hoverSig = idx
					needFull = true
				} else {
					fb.MoveCursorFast(ev.X, ev.Y)
					continue
				}

			case "click":
				ws.CurX, ws.CurY = ev.X, ev.Y
				ws.ShowCursor = true
				if idx := hitIndex(ev.X, ev.Y); idx >= 0 {
					h := ws.hits[idx]
					ws.StatusMsg = ""
					switch h.action {
					case "scan-wifi":
						ws.WifiScanning = true
						ws.WifiStatus = "Scanning nearby networks..."
						go func() {
							st := CollectWifiStatus()
							list := ScanWifiNetworks()
							note := fmt.Sprintf("Found %d Wi-Fi network(s).", len(list))
							if len(list) == 0 && st.Diag != "" {
								note = st.Diag
							}
							wifiCh <- wizWifiMsg{list: list, status: st, note: note}
						}()
					case "wifi-unblock":
						ws.WifiStatus = "Unblocking Wi-Fi radio..."
						go func() {
							_ = CtlWifiUnblock()
							time.Sleep(500 * time.Millisecond)
							st := CollectWifiStatus()
							wifiCh <- wizWifiMsg{status: st, note: "Radio unblocked — click Scan Wi-Fi."}
						}()
					case "wifi-hidden":
						ws.WifiModal = true
						ws.HiddenSSID = true
						ws.WifiSSID, ws.WifiPSK = "", ""
						ws.ActiveField = 2
					case "wifi-pick":
						ws.WifiModal = true
						ws.HiddenSSID = false
						ws.WifiSSID, ws.WifiPSK = h.str, ""
						ws.ActiveField = 3
					case "wifi-cancel":
						ws.WifiModal = false
						ws.ActiveField = 0
					case "wifi-connect":
						ssid, psk, hid := strings.TrimSpace(ws.WifiSSID), ws.WifiPSK, ws.HiddenSSID
						ws.WifiModal = false
						ws.WifiStatus = "Connecting to " + ssid + "..."
						go func() {
							if err := ConnectWifiHidden(ssid, psk, hid); err != nil {
								wifiCh <- wizWifiMsg{note: "Wi-Fi error: " + err.Error()}
								return
							}
							time.Sleep(2500 * time.Millisecond)
							st := CollectWifiStatus()
							wifiCh <- wizWifiMsg{status: st, note: "Connected to " + ssid + " (" + st.IP + ")"}
						}()
					case "field":
						ws.ActiveField = h.arg
					case "toggle-pw":
						ws.ShowPW = !ws.ShowPW
					case "tz":
						ws.Timezone = h.str
					case "keymap":
						ws.Keymap = h.str
					case "lid":
						ws.LidPolicy = h.str
					case "idle":
						ws.IdleBlankSec = h.arg
					case "toggle-fw":
						ws.EnableFW = !ws.EnableFW
					case "back":
						if ws.Step > 0 {
							ws.Step--
						}
					case "next":
						if ws.Step < 3 {
							if ws.Step == 1 && ws.Password != "" && len(ws.Password) < 6 {
								ws.StatusMsg = "Password must be at least 6 characters (or leave blank)."
							} else {
								ws.Step++
							}
						} else {
							_ = ws.ApplyAndFinish()
							return
						}
					}
				}
				needFull = true

			case "key":
				if ws.WifiModal {
					switch ev.Key {
					case "esc":
						ws.WifiModal = false
					case "tab":
						if ws.HiddenSSID {
							if ws.ActiveField == 2 {
								ws.ActiveField = 3
							} else {
								ws.ActiveField = 2
							}
						}
					case "enter":
						ssid, psk, hid := strings.TrimSpace(ws.WifiSSID), ws.WifiPSK, ws.HiddenSSID
						ws.WifiModal = false
						ws.WifiStatus = "Connecting to " + ssid + "..."
						go func() {
							if err := ConnectWifiHidden(ssid, psk, hid); err != nil {
								wifiCh <- wizWifiMsg{note: "Wi-Fi error: " + err.Error()}
								return
							}
							time.Sleep(2500 * time.Millisecond)
							st := CollectWifiStatus()
							wifiCh <- wizWifiMsg{status: st, note: "Connected to " + ssid + " (" + st.IP + ")"}
						}()
					case "backspace":
						if ws.ActiveField == 2 && len(ws.WifiSSID) > 0 {
							ws.WifiSSID = ws.WifiSSID[:len(ws.WifiSSID)-1]
						} else if ws.ActiveField == 3 && len(ws.WifiPSK) > 0 {
							ws.WifiPSK = ws.WifiPSK[:len(ws.WifiPSK)-1]
						}
					default:
						if len(ev.Key) == 1 && ev.Key[0] >= 32 && ev.Key[0] <= 126 {
							if ws.ActiveField == 2 && len(ws.WifiSSID) < 32 {
								ws.WifiSSID += ev.Key
							} else if ws.ActiveField == 3 && len(ws.WifiPSK) < 64 {
								ws.WifiPSK += ev.Key
							}
						}
					}
					needFull = true
					break
				}
				switch ev.Key {
				case "esc":
					if ws.Step > 0 {
						ws.Step--
					}
				case "enter":
					if ws.Step < 3 {
						ws.Step++
					} else {
						_ = ws.ApplyAndFinish()
						return
					}
				case "tab":
					if ws.Step == 1 {
						ws.ActiveField = (ws.ActiveField + 1) % 2
					}
				case "backspace":
					if ws.Step == 1 {
						if ws.ActiveField == 0 && len(ws.Hostname) > 0 {
							ws.Hostname = ws.Hostname[:len(ws.Hostname)-1]
						} else if ws.ActiveField == 1 && len(ws.Password) > 0 {
							ws.Password = ws.Password[:len(ws.Password)-1]
						}
					}
				default:
					if ws.Step == 1 && len(ev.Key) == 1 {
						ch := ev.Key[0]
						if ws.ActiveField == 0 && len(ws.Hostname) < 32 && ((ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '-') {
							ws.Hostname += strings.ToLower(ev.Key)
						} else if ws.ActiveField == 1 && len(ws.Password) < 64 && ch >= 32 && ch <= 126 {
							ws.Password += ev.Key
						}
					}
				}
				needFull = true
			}
		}

		if needFull {
			fb.SetCursorState(ws.CurX, ws.CurY, ws.ShowCursor)
			RenderWizard(fb, ws, snap)
			fb.Present()
		}
	}
}
