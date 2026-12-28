package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"math"
	"os"
	"os/exec"
	"strings"
	"time"
)

type hitAction struct {
	rect   HitRect
	action string
	arg    int
	str    string
}

type installMsg struct {
	pct   int
	stage string
	err   string
	line  string
	done  bool
}

type wifiConnMsg struct {
	nics   []NICInfo
	status string
}

type showcaseSlide struct {
	badge string
	title string
	desc  string
	col   color.RGBA
}

var (
	tzOptions  = []string{"Asia/Kolkata", "UTC", "America/New_York", "Europe/London"}
	kbdOptions = []struct{ code, label, sub string }{
		{"us", "English (US)", "Standard QWERTY layout"},
		{"gb", "English (UK)", "British £ / # layout"},
	}
	installSlides = []showcaseSlide{
		{"CONTAINERS", "Native overlay2 Docker Engine", "Deploy containers & Compose stacks directly on bare metal with zero VM overhead.", ColCyan},
		{"HOSTING STACK", "Nginx, PHP 8.3 & MariaDB Built-in", "Pre-tuned for 4 GB laptops with Laravel extensions, Composer & phpMyAdmin ready.", ColBlue},
		{"REMOTE ACCESS", "Zero-Port Cloudflare Tunnels", "Publish websites and SSH safely over HTTPS/QUIC — no router port forwarding needed.", ColEmerald},
		{"LAPTOP CARE", "24/7 Lid-Close Server Protection", "Close your laptop lid to turn the LCD backlight off (0%) while servers stay online.", ColAmber},
	}
)

// InstallerState drives the 8-step Ubuntu 24.04-inspired Obsidian Liquid Glass installer.
// Execution of portix-install runs asynchronously on a background goroutine so the mouse
// cursor stays silky-smooth at 60 Hz throughout the entire disk installation!
type InstallerState struct {
	Step          int // 0=Welcome, 1=Keyboard, 2=Network, 3=Profile&Care, 4=Disk, 5=Account&Time, 6=Review, 7=Installing/Done
	InstallMode   string
	Keymap        string
	KeyTest       string
	Disks         []DiskItem
	NICs          []NICInfo
	WifiList      []WifiNet
	WifiScanning  bool
	WifiModalSSID   string
	WifiPass        string
	WifiStatus      string
	pendingWifiSSID string
	pendingWifiPSK  string
	Profile       string // "full" | "minimal"
	Selected      int
	Scheme        string // "mbr" | "gpt"
	Hostname      string
	Password      string
	PasswordConf  string
	ShowPassword  bool
	ActiveField   int // 0=hostname, 1=password, 2=confirm, 9=keytest, 10=wifipass
	Timezone      string
	LidPolicy     string // "server" | "ignore" | "suspend"
	EnableFW      bool
	ConfirmModal  bool
	ShowDetails   bool
	SlideIdx      int
	Installing    bool
	Done          bool
	Pct           int
	DispPct       float64
	Stage         string
	ErrMsg        string
	Logs          []string
	ValidationErr string
	Firmware      string
	CPUModel      string
	MemTotalMB    uint64
	CurX, CurY    int
	ShowCursor    bool
	AnimPhase     float64
	hits          []hitAction
}

func NewInstallerState(disks []DiskItem) *InstallerState {
	sel := -1
	for i, d := range disks {
		if !d.IsBoot {
			sel = i
			break
		}
	}
	cpu, _ := readCPUInfo()
	mem, _, _ := readMemMB()
	return &InstallerState{
		Step:        0,
		InstallMode: "install",
		Keymap:      "us",
		Disks:       disks,
		NICs:        ListNICs(),
		Profile:     "full",
		Selected:    sel,
		Scheme:      "mbr",
		Hostname:    "portix-pc",
		Timezone:    "Asia/Kolkata",
		LidPolicy:   "server",
		EnableFW:    true,
		Stage:       "Preparing installer...",
		Firmware:    FirmwareMode(),
		CPUModel:    cpu,
		MemTotalMB:  mem,
	}
}

func (st *InstallerState) reg(r HitRect, action string, arg int, str string) {
	st.hits = append(st.hits, hitAction{rect: r, action: action, arg: arg, str: str})
}

func (st *InstallerState) hovered(r HitRect) bool {
	return st.ShowCursor && r.Contains(st.CurX, st.CurY)
}

// RenderInstaller renders the Obsidian Liquid Glass Setup Wizard (cursor drawn via fb dirty-rect!).
func RenderInstaller(fb *Framebuffer, st *InstallerState) {
	dst := fb.Canvas
	w, h := fb.Width, fb.Height
	st.hits = st.hits[:0]

	blitAmbientBg(dst)

	winW := min(1100, w-44)
	winH := min(680, h-44)
	if winW < 760 {
		winW = w - 16
	}
	if winH < 520 {
		winH = h - 16
	}
	wx := (w - winW) / 2
	wy := (h - winH) / 2

	drawShadowedWindow(dst, wx, wy, winW, winH, 20, ColContent, ColBorder)

	// Left Glass Step Rail
	sideW := 240
	if winW < 860 {
		sideW = 196
	}
	fillRoundRect(dst, wx+1, wy+1, sideW, winH-2, 19, ColSidebar)
	fillRect(dst, wx+sideW-18, wy+1, 18, winH-2, ColSidebar)
	fillRect(dst, wx+sideW, wy+1, 1, winH-2, ColDivider)

	DrawMiniHexIcon(dst, float64(wx+38), float64(wy+40), 1.45)
	drawText(dst, wx+64, wy+39, "PORTIX", 16, true, ColText)
	drawText(dst, wx+64, wy+55, "PC Setup Wizard", 11, false, ColMuted)
	fillRect(dst, wx+20, wy+76, sideW-40, 1, ColDivider)

	stepNames := []string{
		"Welcome",
		"Keyboard",
		"Network",
		"Profile & Care",
		"Install Disk",
		"Account & Time",
		"Review",
		"Installing",
	}
	sy := wy + 92
	for i, name := range stepNames {
		isCur := i == st.Step
		isDone := i < st.Step || (i == 7 && st.Done && st.ErrMsg == "")
		rowR := HitRect{X: wx + 12, Y: sy, W: sideW - 24, H: 38}
		if isCur {
			drawGlassCard(dst, rowR.X, rowR.Y, rowR.W, rowR.H, 10, ColCyanSoft, color.RGBA{56, 189, 248, 86})
			fillRoundRect(dst, rowR.X+2, rowR.Y+9, 3, 20, 2, ColCyan)
		}
		if isDone {
			drawCheckCircle(dst, wx+33, sy+19, 9, ColEmeraldBg, ColEmerald)
		} else if isCur {
			fillRoundRect(dst, wx+24, sy+10, 18, 18, 9, ColCyan)
			drawTextCenter(dst, wx+33, sy+23, fmt.Sprintf("%d", i+1), 11, true, ColCyanDark)
		} else {
			fillRoundRect(dst, wx+24, sy+10, 18, 18, 9, color.RGBA{24, 34, 54, 210})
			drawTextCenter(dst, wx+33, sy+23, fmt.Sprintf("%d", i+1), 11, true, ColDim)
		}
		col := ColMuted
		if isCur {
			col = ColText
		} else if isDone {
			col = ColEmerald
		}
		drawText(dst, wx+52, sy+23, name, 12, isCur, col)
		sy += 44
	}

	// Sidebar Footer Chip
	fillRect(dst, wx+20, wy+winH-96, sideW-40, 1, ColDivider)
	drawText(dst, wx+22, wy+winH-74, "FIRMWARE", 10, true, ColDim)
	drawText(dst, wx+22, wy+winH-55, st.Firmware, 12, true, ColCyan)
	drawText(dst, wx+22, wy+winH-34, fmt.Sprintf("%.1f GB RAM • hashir.one", float64(st.MemTotalMB)/1024), 11, false, ColDim)

	// Right Panel
	px := wx + sideW + 34
	pw := winW - sideW - 68
	py := wy + 30

	if st.Step != 7 {
		chip := "PortixOS PC v0.2"
		cw := measureText(chip, 11, true) + 22
		drawPill(dst, wx+winW-cw-24, wy+22, chip, 11, ColCyanSoft, ColCyan, ColBorder)
	}

	switch st.Step {
	case 0:
		renderStepWelcome(dst, st, px, py, pw)
	case 1:
		renderStepKeyboard(dst, st, px, py, pw)
	case 2:
		renderStepNetwork(dst, st, px, py, pw)
	case 3:
		renderStepProfileCare(dst, st, px, py, pw)
	case 4:
		renderStepDisk(dst, st, px, py, pw, wy+winH-82)
	case 5:
		renderStepAccount(dst, st, px, py, pw)
	case 6:
		renderStepReview(dst, st, px, py, pw)
	case 7:
		renderStepInstall(dst, st, px, py, pw, winH-130)
	}

	if st.ValidationErr != "" && st.Step != 7 {
		drawText(dst, px, wy+winH-84, "!  "+st.ValidationErr, 12, true, ColRose)
	}

	// Bottom Glass Action Bar
	barY := wy + winH - 68
	fillRect(dst, wx+sideW+1, barY, winW-sideW-2, 1, ColDivider)
	fillRoundRect(dst, wx+sideW+1, barY+1, winW-sideW-2, 66, 18, color.RGBA{8, 12, 22, 220})
	fillRect(dst, wx+sideW+1, barY+1, winW-sideW-2, 18, color.RGBA{8, 12, 22, 220})

	if st.Step < 7 {
		if st.Step > 0 {
			br := HitRect{X: px, Y: barY + 15, W: 112, H: 38}
			st.reg(drawButton(dst, br.X, br.Y, br.W, br.H, "< Back", "secondary", st.hovered(br)), "back", 0, "")
		} else {
			drawText(dst, px, barY+38, "Smooth Mouse & Keyboard  •  Ctrl+Alt+F2: Root Shell", 11, false, ColDim)
		}
		nextLabel := "Continue >"
		style := "primary"
		if st.Step == 0 && st.InstallMode == "try" {
			nextLabel = "Try Live >"
		} else if st.Step == 6 {
			nextLabel = "Install Now"
			if st.Selected < 0 || st.Selected >= len(st.Disks) || st.Disks[st.Selected].IsBoot {
				style = "disabled"
			}
		} else if st.Step == 4 && (st.Selected < 0 || st.Selected >= len(st.Disks) || st.Disks[st.Selected].IsBoot) {
			style = "disabled"
		}
		nr := HitRect{X: wx + winW - 182, Y: barY + 15, W: 148, H: 38}
		st.reg(drawButton(dst, nr.X, nr.Y, nr.W, nr.H, nextLabel, style, st.hovered(nr) && style != "disabled"), "next", 0, "")
	} else if st.Done {
		if st.ErrMsg != "" {
			br := HitRect{X: px, Y: barY + 15, W: 148, H: 38}
			st.reg(drawButton(dst, br.X, br.Y, br.W, br.H, "< Back to Disk", "secondary", st.hovered(br)), "retry", 0, "")
		}
		lbl := "Restart Now"
		if st.ErrMsg != "" {
			lbl = "Open Live HUD"
		}
		rr := HitRect{X: wx + winW - 190, Y: barY + 15, W: 156, H: 38}
		st.reg(drawButton(dst, rr.X, rr.Y, rr.W, rr.H, lbl, "primary", st.hovered(rr)), "finish", 0, "")
	} else {
		drawText(dst, px, barY+38, "Installing in background — cursor & Details stay live!", 12, false, ColMuted)
	}

	// Wi-Fi Passphrase Modal
	if st.WifiModalSSID != "" {
		FillDimOverlay(dst, 165)
		mw, mh := min(480, w-64), 224
		mx, my := (w-mw)/2, (h-mh)/2
		drawShadowedWindow(dst, mx, my, mw, mh, 16, ColSurface, ColBorder)
		drawText(dst, mx+26, my+40, "Connect to Wi-Fi", 18, true, ColText)
		drawText(dst, mx+26, my+64, st.WifiModalSSID, 13, true, ColCyan)
		ir := HitRect{X: mx + 26, Y: my + 84, W: mw - 52, H: 44}
		drawGlassCard(dst, ir.X, ir.Y, ir.W, ir.H, 10, ColBg, ColCyan)
		drawText(dst, ir.X+14, ir.Y+27, strings.Repeat("•", len(st.WifiPass))+"_", 14, true, ColText)
		st.hits = st.hits[:0]
		cr := HitRect{X: mx + 26, Y: my + mh - 60, W: 112, H: 38}
		jr := HitRect{X: mx + mw - 148, Y: my + mh - 60, W: 122, H: 38}
		st.reg(drawButton(dst, cr.X, cr.Y, cr.W, cr.H, "Cancel", "secondary", st.hovered(cr)), "wifi-cancel", 0, "")
		st.reg(drawButton(dst, jr.X, jr.Y, jr.W, jr.H, "Connect", "primary", st.hovered(jr)), "wifi-connect", 0, "")
	}

	// Confirmation Modal Overlay (Step 6 -> Install)
	if st.ConfirmModal && st.Step == 6 && st.Selected >= 0 && st.Selected < len(st.Disks) {
		FillDimOverlay(dst, 175)
		mw, mh := min(560, w-64), 268
		mx, my := (w-mw)/2, (h-mh)/2
		drawShadowedWindow(dst, mx, my, mw, mh, 16, ColSurface, color.RGBA{244, 63, 94, 150})
		drawText(dst, mx+28, my+42, "Erase disk and install PortixOS PC?", 18, true, ColRose)
		sel := st.Disks[st.Selected]
		szG := float64(sel.SizeBytes) / float64(1<<30)
		drawText(dst, mx+28, my+78, fmt.Sprintf("Drive:    %s  (%s, %.1f GB)", sel.Path, sel.Model, szG), 13, true, ColText)
		drawText(dst, mx+28, my+102, fmt.Sprintf("Layout:   %s  •  Profile: %s  •  Keymap: %s", strings.ToUpper(st.Scheme), strings.ToUpper(st.Profile), strings.ToUpper(st.Keymap)), 13, false, ColMuted)
		drawText(dst, mx+28, my+126, fmt.Sprintf("Account:  %s  •  %s  •  Lid: %s", st.Hostname, st.Timezone, strings.ToUpper(st.LidPolicy)), 13, false, ColMuted)
		drawText(dst, mx+28, my+164, "All data on the selected drive will be permanently erased.", 12, false, ColAmber)

		st.hits = st.hits[:0]
		cr := HitRect{X: mx + 28, Y: my + mh - 62, W: 120, H: 40}
		er := HitRect{X: mx + mw - 208, Y: my + mh - 62, W: 180, H: 40}
		st.reg(drawButton(dst, cr.X, cr.Y, cr.W, cr.H, "Cancel", "secondary", st.hovered(cr)), "modal-cancel", 0, "")
		st.reg(drawButton(dst, er.X, er.Y, er.W, er.H, "Erase & Install", "danger", st.hovered(er)), "modal-confirm", 0, "")
	}

	// Only draw cursor onto Canvas during offscreen PNG tests (real fb0 uses MoveCursorFast!)
	if fb.mem == nil && st.ShowCursor {
		drawCursor(dst, st.CurX, st.CurY)
	}
}

func renderStepWelcome(dst *image.RGBA, st *InstallerState, x, y, w int) {
	DrawMiniHexIcon(dst, float64(x+28), float64(y+30), 2.15)
	drawText(dst, x+68, y+26, "Welcome to PortixOS PC", 26, true, ColText)
	drawText(dst, x+68, y+50, "Turn any laptop or server into a 24/7 Docker & hosting gateway.", 13, false, ColMuted)

	// Two Ubuntu-style radio mode cards
	cy := y + 92
	drawModeCard(dst, st, x, cy, w, 108, "install", "Install PortixOS PC",
		"Guided permanent installation to an internal SSD/HDD or USB drive.",
		"Dual GRUB bootloader: Legacy BIOS/MBR laptops (A505) & modern UEFI.")
	drawModeCard(dst, st, x, cy+124, w, 96, "try", "Try PortixOS PC Live",
		"Explore the Server HUD & Web Control Panel (:8443) without modifying any drive.",
		"")

	fy := cy + 252
	drawText(dst, x, fy, "BUILT INTO PORTIXOS PC", 10, true, ColDim)
	chips := []string{"Docker overlay2", "Nginx + PHP 8.3", "MariaDB", "Cloudflare Tunnels", "Lid Care", "Multi-NIC Firewall"}
	cx, rowY := x, fy+16
	for _, ch := range chips {
		tw := measureText(ch, 11, true) + 22
		if cx+tw > x+w {
			cx = x
			rowY += 32
		}
		drawPill(dst, cx, rowY, ch, 11, ColSurfaceHi, ColMuted, ColBorderDim)
		cx += tw + 8
	}

	drawGlassCard(dst, x, rowY+48, w, 58, 12, ColCard, ColBorderDim)
	drawText(dst, x+18, rowY+74, "DETECTED HARDWARE", 10, true, ColDim)
	drawText(dst, x+18, rowY+94, truncateText(fmt.Sprintf("%s  •  %.1f GB RAM  •  %s", st.CPUModel, float64(st.MemTotalMB)/1024, st.Firmware), w-36, 12, false), 12, true, ColCyan)
}

func drawModeCard(dst *image.RGBA, st *InstallerState, x, y, w, h int, mode, title, desc, sub string) {
	r := HitRect{X: x, Y: y, W: w, H: h}
	sel := st.InstallMode == mode
	bg, brd := ColCard, ColBorderDim
	if sel {
		bg, brd = ColCyanSoft, color.RGBA{56, 189, 248, 145}
	} else if st.hovered(r) {
		bg, brd = ColCardHi, ColBorder
	}
	drawGlassCard(dst, r.X, r.Y, r.W, r.H, 14, bg, brd)
	drawRadioCircle(dst, x+30, y+h/2, 9, sel)
	drawText(dst, x+56, y+38, title, 17, true, ColText)
	drawText(dst, x+56, y+62, desc, 13, false, ColMuted)
	if sub != "" {
		drawText(dst, x+56, y+85, sub, 12, false, ColCyan)
	}
	st.reg(r, "mode", 0, mode)
}

func renderStepKeyboard(dst *image.RGBA, st *InstallerState, x, y, w int) {
	drawText(dst, x, y+22, "Keyboard Layout", 24, true, ColText)
	drawText(dst, x, y+48, "Select your physical keyboard layout and verify keys below.", 13, false, ColMuted)

	ky := y + 84
	for _, k := range kbdOptions {
		r := HitRect{X: x, Y: ky, W: w, H: 74}
		sel := st.Keymap == k.code
		bg, brd := ColCard, ColBorderDim
		if sel {
			bg, brd = ColCyanSoft, color.RGBA{56, 189, 248, 145}
		} else if st.hovered(r) {
			bg, brd = ColCardHi, ColBorder
		}
		drawGlassCard(dst, r.X, r.Y, r.W, r.H, 12, bg, brd)
		drawRadioCircle(dst, x+28, ky+37, 9, sel)
		drawText(dst, x+54, ky+32, k.label, 15, true, ColText)
		drawText(dst, x+54, ky+53, k.sub, 12, false, ColMuted)
		st.reg(r, "keymap", 0, k.code)
		ky += 88
	}

	ty := ky + 18
	drawText(dst, x, ty, "TYPE HERE TO TEST YOUR KEYBOARD", 11, true, ColMuted)
	tr := HitRect{X: x, Y: ty + 12, W: w, H: 48}
	tBrd := ColBorderDim
	if st.ActiveField == 9 {
		tBrd = ColCyan
	}
	drawGlassCard(dst, tr.X, tr.Y, tr.W, tr.H, 10, ColBg, tBrd)
	disp := st.KeyTest
	if st.ActiveField == 9 {
		disp += "_"
	} else if disp == "" {
		disp = "Click here and press a few keys..."
	}
	col := ColText
	if st.KeyTest == "" && st.ActiveField != 9 {
		col = ColDim
	}
	drawText(dst, tr.X+16, tr.Y+29, disp, 14, false, col)
	st.reg(tr, "field", 9, "")
}

func renderStepNetwork(dst *image.RGBA, st *InstallerState, x, y, w int) {
	drawText(dst, x, y+22, "Connect to the Internet", 24, true, ColText)
	drawText(dst, x, y+48, "Ethernet, Wi-Fi, or continue offline — packages are bundled.", 13, false, ColMuted)

	sr := HitRect{X: x + w - 130, Y: y + 28, W: 130, H: 32}
	lbl := "Scan Wi-Fi"
	if st.WifiScanning {
		lbl = "Scanning..."
	}
	st.reg(drawButton(dst, sr.X, sr.Y, sr.W, sr.H, lbl, "secondary", st.hovered(sr)), "scan-wifi", 0, "")

	ny := y + 78
	if len(st.NICs) == 0 {
		drawGlassCard(dst, x, ny, w, 66, 12, ColCard, ColBorderDim)
		drawText(dst, x+22, ny+38, "No wired/wireless adapters detected — you can continue offline.", 13, false, ColAmber)
		ny += 80
	} else {
		for _, nic := range st.NICs {
			if ny > y+220 {
				break
			}
			drawGlassCard(dst, x, ny, w, 62, 12, ColCard, ColBorderDim)
			dot, status := ColAmber, "Not connected"
			if nic.IP != "" {
				dot, status = ColEmerald, "Connected  •  "+nic.IP
			}
			fillRoundRect(dst, x+20, ny+24, 12, 12, 6, dot)
			drawText(dst, x+44, ny+28, nic.Name, 14, true, ColText)
			drawText(dst, x+44, ny+47, status, 12, false, dot)
			if nic.IP != "" {
				drawTextRight(dst, x+w-20, ny+36, "http://"+nic.IP+":8443", 12, true, ColCyan)
			}
			ny += 72
		}
	}

	if st.WifiStatus != "" {
		drawText(dst, x, ny+8, st.WifiStatus, 12, false, ColCyan)
		ny += 24
	}

	if len(st.WifiList) > 0 {
		drawText(dst, x, ny+14, "NEARBY WI-FI NETWORKS", 10, true, ColDim)
		ny += 26
		for _, wn := range st.WifiList {
			if ny > y+470 {
				break
			}
			wr := HitRect{X: x, Y: ny, W: w, H: 48}
			bg, brd := ColCard, ColBorderDim
			if st.hovered(wr) {
				bg, brd = ColCardHi, ColBorder
			}
			drawGlassCard(dst, wr.X, wr.Y, wr.W, wr.H, 10, bg, brd)
			DrawWifiBars(dst, x+18, ny+16, wn.SignalDBm, ColCyan)
			drawText(dst, x+54, ny+29, wn.SSID, 13, true, ColText)
			sec := "Open"
			if wn.Secured {
				sec = "WPA2/3"
			}
			drawTextRight(dst, x+w-18, ny+29, sec, 11, false, ColMuted)
			st.reg(wr, "wifi-pick", 0, wn.SSID)
			ny += 56
		}
	} else {
		drawGlassCard(dst, x, ny+14, w, 80, 12, ColSurfaceHi, ColBorderDim)
		drawText(dst, x+20, ny+44, "Offline-Ready Appliance ISO", 14, true, ColText)
		drawText(dst, x+20, ny+68, "No Wi-Fi needed right now. Click Scan Wi-Fi above if your laptop has wireless.", 12, false, ColMuted)
	}
}

func renderStepProfileCare(dst *image.RGBA, st *InstallerState, x, y, w int) {
	drawText(dst, x, y+22, "System Profile & Laptop Care", 24, true, ColText)
	drawText(dst, x, y+48, "Choose which hosting services start on boot and how laptop lids are handled.", 13, false, ColMuted)

	// Ubuntu-style Full vs Minimal Software Profile cards
	py := y + 78
	drawText(dst, x, py, "SOFTWARE PROFILE", 10, true, ColDim)
	halfW := (w - 14) / 2
	fullR := HitRect{X: x, Y: py + 12, W: halfW, H: 84}
	minR := HitRect{X: x + halfW + 14, Y: py + 12, W: halfW, H: 84}
	drawChoiceTile(dst, st, fullR, st.Profile == "full", "Full Hosting Stack", "Docker, Nginx, PHP 8.3, MariaDB, Tunnels", "profile", "full")
	drawChoiceTile(dst, st, minR, st.Profile == "minimal", "Minimal Core", "Panel, SSH & Firewall only (toggle apps later)", "profile", "minimal")

	// Laptop Lid Protection cards
	ly := py + 120
	drawText(dst, x, ly, "LAPTOP LID-CLOSE PROTECTION", 10, true, ColDim)
	opts := []struct{ k, t, d string }{
		{"server", "Server Mode (Recommended)", "Never suspend when lid closes; turn LCD backlight OFF (0%) to save power & heat."},
		{"ignore", "Ignore Lid Only", "Keep server services and display awake with the lid shut."},
		{"suspend", "Traditional Suspend", "Sleep the laptop when lid closes (hosted apps pause)."},
	}
	oy := ly + 14
	for _, o := range opts {
		r := HitRect{X: x, Y: oy, W: w, H: 66}
		sel := st.LidPolicy == o.k
		bg, brd := ColCard, ColBorderDim
		if sel {
			bg, brd = ColCyanSoft, color.RGBA{56, 189, 248, 145}
		} else if st.hovered(r) {
			bg, brd = ColCardHi, ColBorder
		}
		drawGlassCard(dst, r.X, r.Y, r.W, r.H, 12, bg, brd)
		drawRadioCircle(dst, x+26, oy+33, 8, sel)
		drawText(dst, x+48, oy+27, o.t, 14, true, ColText)
		drawText(dst, x+48, oy+47, o.d, 12, false, ColMuted)
		st.reg(r, "lid", 0, o.k)
		oy += 76
	}

	// Firewall toggle
	fr := HitRect{X: x, Y: oy + 12, W: w, H: 60}
	fBg, fBrd := ColCard, ColBorderDim
	if st.EnableFW {
		fBg, fBrd = ColEmeraldBg, color.RGBA{16, 185, 129, 130}
	}
	drawGlassCard(dst, fr.X, fr.Y, fr.W, fr.H, 12, fBg, fBrd)
	if st.EnableFW {
		drawCheckCircle(dst, x+26, fr.Y+30, 9, ColEmeraldBg, ColEmerald)
	} else {
		fillRoundRect(dst, x+17, fr.Y+21, 18, 18, 5, ColSurfaceHi)
	}
	drawText(dst, x+48, fr.Y+26, "Enable Multi-NIC Firewall (Default-DROP LAN-only)", 13, true, ColText)
	drawText(dst, x+48, fr.Y+45, "Allows SSH (:22) & Panel (:8443) from RFC1918 LAN; preserves Docker chains.", 11, false, ColMuted)
	st.reg(fr, "toggle-fw", 0, "")
}

func drawChoiceTile(dst *image.RGBA, st *InstallerState, r HitRect, sel bool, title, sub, action, val string) {
	bg, brd := ColCard, ColBorderDim
	if sel {
		bg, brd = ColCyanSoft, color.RGBA{56, 189, 248, 145}
	} else if st.hovered(r) {
		bg, brd = ColCardHi, ColBorder
	}
	drawGlassCard(dst, r.X, r.Y, r.W, r.H, 12, bg, brd)
	drawRadioCircle(dst, r.X+22, r.Y+r.H/2, 8, sel)
	drawText(dst, r.X+42, r.Y+34, title, 14, true, ColText)
	drawText(dst, r.X+42, r.Y+56, truncateText(sub, r.W-56, 11, false), 11, false, ColMuted)
	st.reg(r, action, 0, val)
}

func renderStepDisk(dst *image.RGBA, st *InstallerState, x, y, w, bottomY int) {
	drawText(dst, x, y+22, "Disk & Partitioning", 24, true, ColText)
	drawText(dst, x, y+48, "Select the target drive to erase and install PortixOS PC. Boot media is locked.", 13, false, ColMuted)

	dy := y + 76
	if len(st.Disks) == 0 {
		drawGlassCard(dst, x, dy, w, 68, 12, ColRoseBg, ColRose)
		drawText(dst, x+22, dy+39, "No writable disks detected. Attach a SATA/SCSI/NVMe/USB drive.", 13, true, ColRose)
		dy += 80
	} else {
		for i, d := range st.Disks {
			if dy+62 > bottomY-136 {
				break
			}
			r := HitRect{X: x, Y: dy, W: w, H: 60}
			sel := !d.IsBoot && i == st.Selected
			bg, brd := ColCard, ColBorderDim
			if d.IsBoot {
				bg = color.RGBA{12, 16, 26, 175}
			} else if sel {
				bg, brd = ColCyanSoft, color.RGBA{56, 189, 248, 145}
			} else if st.hovered(r) {
				bg, brd = ColCardHi, ColBorder
			}
			drawGlassCard(dst, r.X, r.Y, r.W, r.H, 11, bg, brd)
			if d.IsBoot {
				fillRoundRect(dst, x+17, dy+23, 14, 14, 4, ColRoseBg)
				drawDotAA(dst, float64(x+24), float64(dy+30), 2.5, ColRose)
			} else {
				drawRadioCircle(dst, x+24, dy+30, 8, sel)
			}
			szG := float64(d.SizeBytes) / float64(1<<30)
			model := d.Model
			if model == "" {
				model = "Disk Drive"
			}
			col := ColText
			if d.IsBoot {
				col = ColDim
			}
			drawText(dst, x+46, dy+26, fmt.Sprintf("%s  —  %s", d.Path, model), 14, true, col)
			drawText(dst, x+46, dy+45, fmt.Sprintf("%.1f GB  •  %s", szG, strings.ToUpper(d.Tran)), 12, false, ColMuted)
			if d.IsBoot {
				bw := measureText("LOCKED • BOOT", 10, true) + 22
				drawPill(dst, x+w-bw-16, dy+19, "LOCKED • BOOT", 10, ColRoseBg, ColRose, ColRose)
			} else if sel {
				sw := measureText("SELECTED", 10, true) + 22
				drawPill(dst, x+w-sw-16, dy+19, "SELECTED", 10, ColEmeraldBg, ColEmerald, ColEmerald)
			}
			if !d.IsBoot {
				st.reg(r, "disk", i, "")
			}
			dy += 70
		}
	}

	sy := bottomY - 128
	drawText(dst, x, sy, "PARTITION TABLE & BOOTLOADER", 10, true, ColDim)
	halfW := (w - 14) / 2
	drawChoiceTile(dst, st, HitRect{X: x, Y: sy + 12, W: halfW, H: 60}, st.Scheme == "mbr",
		"MBR (BIOS + UEFI)", "Recommended for Toshiba A505", "scheme", "mbr")
	drawChoiceTile(dst, st, HitRect{X: x + halfW + 14, Y: sy + 12, W: halfW, H: 60}, st.Scheme == "gpt",
		"GPT (BIOS_GRUB + UEFI)", "Modern UEFI + Legacy BIOS fallback", "scheme", "gpt")

	by := sy + 84
	if st.Scheme == "gpt" {
		fillRoundRect(dst, x, by, 54, 28, 6, color.RGBA{245, 158, 11, 75})
		drawTextCenter(dst, x+27, by+18, "BIOS", 10, true, ColText)
		fillRoundRect(dst, x+60, by, (w-60)/5, 28, 6, color.RGBA{56, 189, 248, 85})
		drawTextCenter(dst, x+60+(w-60)/10, by+18, "BOOT 512M", 10, true, ColText)
		rx := x + 66 + (w-60)/5
		fillRoundRect(dst, rx, by, x+w-rx, 28, 6, color.RGBA{16, 185, 129, 80})
		drawTextCenter(dst, rx+(x+w-rx)/2, by+18, "PORTIX_ROOT (ext4)", 10, true, ColText)
	} else {
		p1W := w / 5
		fillRoundRect(dst, x, by, p1W, 28, 6, color.RGBA{56, 189, 248, 85})
		drawTextCenter(dst, x+p1W/2, by+18, "BOOT 512M", 11, true, ColText)
		fillRoundRect(dst, x+p1W+6, by, w-p1W-6, 28, 6, color.RGBA{16, 185, 129, 80})
		drawTextCenter(dst, x+p1W+6+(w-p1W-6)/2, by+18, "PORTIX_ROOT (ext4 • Full Disk)", 11, true, ColText)
	}
}

func renderStepAccount(dst *image.RGBA, st *InstallerState, x, y, w int) {
	drawText(dst, x, y+22, "Identity, Password & Timezone", 24, true, ColText)
	drawText(dst, x, y+48, "Set the server hostname, root/SSH password, and local timezone (NTP auto-sync).", 13, false, ColMuted)

	fy := y + 80
	drawText(dst, x, fy, "COMPUTER NAME (HOSTNAME)", 10, true, ColMuted)
	hr := HitRect{X: x, Y: fy + 10, W: w, H: 42}
	drawGlassCard(dst, hr.X, hr.Y, hr.W, hr.H, 10, ColBg, fieldBorder(st.ActiveField == 0))
	hTxt := st.Hostname
	if st.ActiveField == 0 {
		hTxt += "_"
	}
	drawText(dst, hr.X+14, hr.Y+26, hTxt, 14, true, ColText)
	st.reg(hr, "field", 0, "")

	py := fy + 70
	drawText(dst, x, py, "ROOT / SSH PASSWORD  (blank keeps 'portixos')", 10, true, ColMuted)
	pr := HitRect{X: x, Y: py + 10, W: w - 104, H: 42}
	drawGlassCard(dst, pr.X, pr.Y, pr.W, pr.H, 10, ColBg, fieldBorder(st.ActiveField == 1))
	pDisp := strings.Repeat("•", len(st.Password))
	if st.ShowPassword {
		pDisp = st.Password
	}
	if st.ActiveField == 1 {
		pDisp += "_"
	}
	drawText(dst, pr.X+14, pr.Y+26, pDisp, 14, true, ColText)
	st.reg(pr, "field", 1, "")
	sLbl := "Show"
	if st.ShowPassword {
		sLbl = "Hide"
	}
	sr := HitRect{X: x + w - 94, Y: py + 10, W: 94, H: 42}
	st.reg(drawButton(dst, sr.X, sr.Y, sr.W, sr.H, sLbl, "secondary", st.hovered(sr)), "toggle-pw", 0, "")

	// Live Ubuntu-style password strength meter
	sc, scLbl := PasswordStrength(st.Password)
	scCol := ColDim
	switch sc {
	case 1:
		scCol = ColRose
	case 2:
		scCol = ColAmber
	case 3:
		scCol = ColCyan
	case 4:
		scCol = ColEmerald
	}
	drawProgressBar(dst, x, py+60, w-178, 5, float64(sc)/4.0, scCol)
	drawTextRight(dst, x+w, py+66, scLbl, 11, true, scCol)

	cy := py + 86
	drawText(dst, x, cy, "CONFIRM PASSWORD", 10, true, ColMuted)
	cr := HitRect{X: x, Y: cy + 10, W: w, H: 42}
	drawGlassCard(dst, cr.X, cr.Y, cr.W, cr.H, 10, ColBg, fieldBorder(st.ActiveField == 2))
	cDisp := strings.Repeat("•", len(st.PasswordConf))
	if st.ShowPassword {
		cDisp = st.PasswordConf
	}
	if st.ActiveField == 2 {
		cDisp += "_"
	}
	drawText(dst, cr.X+14, cr.Y+26, cDisp, 14, true, ColText)
	st.reg(cr, "field", 2, "")

	ty := cy + 78
	drawText(dst, x, ty, "TIMEZONE  (chrony NTP auto-sync enabled)", 10, true, ColMuted)
	tx := x
	for _, tz := range tzOptions {
		tw := measureText(tz, 12, true) + 26
		tr := HitRect{X: tx, Y: ty + 14, W: tw, H: 36}
		sel := st.Timezone == tz
		bg, fg, brd := ColCard, ColMuted, ColBorderDim
		if sel {
			bg, fg, brd = ColCyanSoft, ColCyan, color.RGBA{56, 189, 248, 145}
		} else if st.hovered(tr) {
			brd = ColBorder
		}
		drawGlassCard(dst, tr.X, tr.Y, tr.W, tr.H, 18, bg, brd)
		drawTextCenter(dst, tr.X+tr.W/2, tr.Y+22, tz, 12, true, fg)
		st.reg(tr, "tz", 0, tz)
		tx += tw + 10
	}
}

func fieldBorder(active bool) color.RGBA {
	if active {
		return ColCyan
	}
	return ColBorderDim
}

func renderStepReview(dst *image.RGBA, st *InstallerState, x, y, w int) {
	drawText(dst, x, y+22, "Ready to Install", 24, true, ColText)
	drawText(dst, x, y+48, "Review your choices below before clicking Install Now.", 13, false, ColMuted)

	diskTxt := "None selected"
	if st.Selected >= 0 && st.Selected < len(st.Disks) {
		d := st.Disks[st.Selected]
		diskTxt = fmt.Sprintf("%s  —  %s  (%.1f GB)", d.Path, d.Model, float64(d.SizeBytes)/(1<<30))
	}
	pwTxt := "Default ('portixos')"
	if st.Password != "" {
		pwTxt = "Custom password set"
	}
	fwTxt := "Enabled (Default-DROP LAN-only)"
	if !st.EnableFW {
		fwTxt = "Disabled"
	}

	rows := [][2]string{
		{"Target Disk", diskTxt},
		{"Partition Scheme", strings.ToUpper(st.Scheme) + "  (Dual BIOS + UEFI GRUB2)"},
		{"Software Profile", strings.ToUpper(st.Profile)},
		{"Keyboard Layout", strings.ToUpper(st.Keymap)},
		{"Hostname", st.Hostname},
		{"Root / SSH Password", pwTxt},
		{"Timezone", st.Timezone + " (NTP)"},
		{"Laptop Lid Policy", strings.ToUpper(st.LidPolicy)},
		{"Host Firewall", fwTxt},
	}

	drawGlassCard(dst, x, y+76, w, len(rows)*38+24, 14, ColCard, ColBorderDim)
	ry := y + 106
	for i, rw := range rows {
		drawText(dst, x+22, ry, rw[0], 13, false, ColMuted)
		drawTextRight(dst, x+w-22, ry, rw[1], 13, true, ColText)
		if i < len(rows)-1 {
			fillRect(dst, x+22, ry+12, w-44, 1, ColDivider)
		}
		ry += 38
	}
}

func renderStepInstall(dst *image.RGBA, st *InstallerState, x, y, w, availH int) {
	if st.Done && st.ErrMsg == "" {
		drawCheckCircle(dst, x+26, y+30, 22, ColEmeraldBg, ColEmerald)
		drawText(dst, x+64, y+28, "Installation Complete!", 24, true, ColEmerald)
		drawText(dst, x+64, y+52, "Dual BIOS + UEFI GRUB2 installed cleanly. Your PC server is ready.", 13, false, ColMuted)
		drawGlassCard(dst, x, y+88, w, 144, 14, ColCard, color.RGBA{16, 185, 129, 95})
		drawText(dst, x+24, y+120, "Next Steps", 15, true, ColText)
		drawText(dst, x+24, y+148, "1.  Click Restart Now and detach your USB / ISO installer media.", 13, false, ColText)
		drawText(dst, x+24, y+174, "2.  Open the Web Control Panel:  http://"+st.Hostname+".local:8443", 13, true, ColCyan)
		drawText(dst, x+24, y+200, "3.  SSH login:  root@<ip>  (Ctrl+Alt+F2 gives local console anytime)", 13, false, ColMuted)
		return
	}

	if st.Done && st.ErrMsg != "" {
		drawText(dst, x, y+26, "Installation Failed", 24, true, ColRose)
		drawGlassCard(dst, x, y+48, w, 74, 12, ColRoseBg, ColRose)
		drawText(dst, x+20, y+90, truncateText(st.ErrMsg, w-40, 13, true), 13, true, ColRose)
	} else {
		// Ubuntu 24.04-style Rotating Feature Showcase Card!
		slide := installSlides[st.SlideIdx%len(installSlides)]
		drawGlassCard(dst, x, y+6, w, 138, 16, ColSurfaceHi, color.RGBA{slide.col.R, slide.col.G, slide.col.B, 96})
		fillRoundRect(dst, x+24, y+28, 3, 92, 2, slide.col)
		drawPill(dst, x+44, y+26, slide.badge, 10, color.RGBA{slide.col.R, slide.col.G, slide.col.B, 36}, slide.col, slide.col)
		drawText(dst, x+44, y+78, slide.title, 20, true, ColText)
		drawText(dst, x+44, y+104, slide.desc, 13, false, ColMuted)
		// Clickable slide dots
		for i := range installSlides {
			dx := x + w - 92 + i*20
			dy := y + 36
			dr := HitRect{X: dx - 6, Y: dy - 6, W: 14, H: 14}
			dc := color.RGBA{100, 116, 139, 140}
			if i == st.SlideIdx%len(installSlides) {
				dc = slide.col
			}
			drawDotAA(dst, float64(dx), float64(dy), 4.2, dc)
			st.reg(dr, "slide", i, "")
		}

		// Progress bar + animated shimmer
		pctFrac := st.DispPct / 100.0
		if pctFrac < 0.01 && st.Installing {
			pctFrac = 0.03 + 0.02*math.Sin(st.AnimPhase*3)
		}
		drawText(dst, x, y+174, st.Stage, 13, false, ColMuted)
		drawTextRight(dst, x+w, y+174, fmt.Sprintf("%d%%", st.Pct), 14, true, ColCyan)
		drawProgressBar(dst, x, y+186, w, 10, pctFrac, ColCyan)
	}

	my := y + 216
	if st.Done && st.ErrMsg != "" {
		my = y + 148
	}
	milestones := []struct {
		pct  int
		name string
	}{
		{16, "Partition disk (" + strings.ToUpper(st.Scheme) + ")"},
		{28, "Format BOOT (FAT32) & PORTIX_ROOT (ext4)"},
		{50, "Extract PortixOS PC system"},
		{75, "Apply account, timezone & lid care"},
		{86, "Install dual BIOS + UEFI GRUB"},
		{96, "Sync buffers & finalize"},
	}
	for i, m := range milestones {
		colIdx := i % 2
		rowIdx := i / 2
		mx := x + colIdx*(w/2)
		yy := my + rowIdx*28
		if st.Pct >= m.pct {
			drawCheckCircle(dst, mx+10, yy-4, 8, ColEmeraldBg, ColEmerald)
			drawText(dst, mx+26, yy, m.name, 12, true, ColText)
		} else {
			fillRoundRect(dst, mx+2, yy-12, 16, 16, 8, ColSurfaceHi)
			drawText(dst, mx+26, yy, m.name, 12, false, ColDim)
		}
	}

	btnY := my + 90
	dr := HitRect{X: x, Y: btnY, W: 140, H: 32}
	dLbl := "Show Details"
	if st.ShowDetails {
		dLbl = "Hide Details"
	}
	st.reg(drawButton(dst, dr.X, dr.Y, dr.W, dr.H, dLbl, "secondary", st.hovered(dr)), "toggle-details", 0, "")
	if st.ShowDetails {
		ly := dr.Y + 42
		lh := max(68, y+availH-ly+28)
		drawGlassCard(dst, x, ly, w, lh, 10, ColBg, ColBorderDim)
		maxLines := max(2, (lh-16)/18)
		start := 0
		if len(st.Logs) > maxLines {
			start = len(st.Logs) - maxLines
		}
		ty := ly + 22
		for _, ln := range st.Logs[start:] {
			drawText(dst, x+14, ty, truncateText(ln, w-28, 11, false), 11, false, classifyLogColor(ln))
			ty += 18
		}
	}
}

func (st *InstallerState) handleAction(action string, arg int, str string) string {
	st.ValidationErr = ""
	switch action {
	case "mode":
		st.InstallMode = str
	case "keymap":
		st.Keymap = str
	case "scan-wifi":
		st.NICs = ListNICs()
		st.WifiScanning = true
		return "scan-wifi"
	case "wifi-pick":
		st.WifiModalSSID = str
		st.WifiPass = ""
		st.ActiveField = 10
	case "wifi-cancel":
		st.WifiModalSSID = ""
		st.ActiveField = 0
	case "wifi-connect":
		st.pendingWifiSSID = st.WifiModalSSID
		st.pendingWifiPSK = st.WifiPass
		st.WifiModalSSID = ""
		st.WifiStatus = "Connecting to " + st.pendingWifiSSID + "..."
		return "wifi-connect"
	case "profile":
		st.Profile = str
	case "lid":
		st.LidPolicy = str
	case "toggle-fw":
		st.EnableFW = !st.EnableFW
	case "disk":
		if arg >= 0 && arg < len(st.Disks) && !st.Disks[arg].IsBoot {
			st.Selected = arg
		}
	case "scheme":
		st.Scheme = str
	case "field":
		st.ActiveField = arg
	case "toggle-pw":
		st.ShowPassword = !st.ShowPassword
	case "tz":
		st.Timezone = str
	case "slide":
		st.SlideIdx = arg
	case "toggle-details":
		st.ShowDetails = !st.ShowDetails
	case "back":
		if st.Step > 0 && st.Step < 7 {
			st.Step--
		}
	case "next":
		return st.advance()
	case "modal-cancel":
		st.ConfirmModal = false
	case "modal-confirm":
		st.ConfirmModal = false
		st.Step = 7
		st.Installing = true
		st.Pct = 2
		st.DispPct = 2
		st.Stage = "Launching installer backend..."
		return "start-install"
	case "retry":
		st.Done = false
		st.ErrMsg = ""
		st.Step = 4
		st.Pct = 0
		st.DispPct = 0
		st.Logs = nil
	case "finish":
		if st.ErrMsg == "" {
			return "reboot"
		}
		return "try-live"
	}
	return ""
}

func (st *InstallerState) advance() string {
	switch st.Step {
	case 0:
		if st.InstallMode == "try" {
			return "try-live"
		}
		st.Step = 1
	case 1:
		st.Step = 2
	case 2:
		st.Step = 3
	case 3:
		st.Step = 4
	case 4:
		if st.Selected < 0 || st.Selected >= len(st.Disks) || st.Disks[st.Selected].IsBoot {
			st.ValidationErr = "Select a valid target drive first."
			return ""
		}
		st.Step = 5
	case 5:
		h := strings.TrimSpace(st.Hostname)
		if h == "" {
			st.ValidationErr = "Hostname cannot be empty."
			return ""
		}
		if st.Password != "" && st.Password != st.PasswordConf {
			st.ValidationErr = "Passwords do not match."
			return ""
		}
		if st.Password != "" && len(st.Password) < 6 {
			st.ValidationErr = "Password must be at least 6 characters (or leave blank)."
			return ""
		}
		st.Hostname = h
		st.Step = 6
	case 6:
		if st.Selected < 0 || st.Selected >= len(st.Disks) || st.Disks[st.Selected].IsBoot {
			st.ValidationErr = "Select a valid target drive first."
			return ""
		}
		st.ConfirmModal = true
	}
	return ""
}

// ApplyInstallMsg updates InstallerState from an async background install progress message.
func (st *InstallerState) ApplyInstallMsg(m installMsg) {
	if m.line != "" {
		st.Logs = append(st.Logs, m.line)
	}
	if m.stage != "" {
		st.Stage = m.stage
	}
	if m.pct > st.Pct {
		st.Pct = m.pct
	}
	if m.err != "" {
		st.ErrMsg = m.err
	}
	if m.done {
		st.Installing = false
		st.Done = true
	}
}

func startInstallAsync(st *InstallerState) <-chan installMsg {
	ch := make(chan installMsg, 64)
	sel := st.Disks[st.Selected]
	args := []string{
		"--disk", sel.Path,
		"--scheme", st.Scheme,
		"--hostname", st.Hostname,
		"--lid", st.LidPolicy,
		"--tz", st.Timezone,
		"--profile", st.Profile,
		"--keymap", st.Keymap,
	}
	if !st.EnableFW {
		args = append(args, "--no-firewall")
	}
	pw := st.Password
	go func() {
		defer close(ch)
		if pw != "" {
			if f, err := os.CreateTemp("", "portix-pw-*"); err == nil {
				_ = f.Chmod(0600)
				_, _ = f.WriteString(pw)
				_ = f.Close()
				defer os.Remove(f.Name())
				args = append(args, "--password-file", f.Name())
			}
		}
		cmd := exec.Command("/usr/local/bin/portix-install", args...)
		var stderrBuf bytes.Buffer
		cmd.Stderr = &stderrBuf
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			ch <- installMsg{err: err.Error(), done: true}
			return
		}
		if err := cmd.Start(); err != nil {
			ch <- installMsg{err: err.Error(), done: true}
			return
		}
		sc := bufio.NewScanner(stdout)
		lastErr := ""
		for sc.Scan() {
			raw := sc.Text()
			var p struct {
				Pct   int    `json:"pct"`
				Stage string `json:"stage"`
				Error string `json:"error"`
			}
			if json.Unmarshal([]byte(raw), &p) == nil && p.Stage != "" {
				if p.Error != "" {
					lastErr = p.Error
				}
				ch <- installMsg{pct: p.Pct, stage: p.Stage, err: p.Error, line: fmt.Sprintf("[%3d%%] %s", p.Pct, p.Stage)}
			} else {
				ch <- installMsg{line: raw}
			}
		}
		if err := cmd.Wait(); err != nil && lastErr == "" {
			msg := strings.TrimSpace(stderrBuf.String())
			if msg != "" {
				lines := strings.Split(msg, "\n")
				lastErr = lines[len(lines)-1]
			} else {
				lastErr = err.Error()
			}
			ch <- installMsg{err: lastErr, line: "[ERR] " + lastErr, done: true}
			return
		}
		ch <- installMsg{pct: 100, err: lastErr, done: true}
	}()
	return ch
}

// RunInstaller runs the 100% non-blocking Ubuntu 24.04-inspired GUI Setup Wizard.
func RunInstaller(fb *Framebuffer, in *InputManager) {
	st := NewInstallerState(ListBlockDisks())
	st.CurX, st.CurY = fb.Width/2, fb.Height/2
	st.ShowCursor = true
	fb.SetCursorState(st.CurX, st.CurY, true)

	RenderInstaller(fb, st)
	fb.Present()

	var installCh <-chan installMsg
	wifiCh := make(chan []WifiNet, 2)
	wifiStatusCh := make(chan wifiConnMsg, 2)
	ticker := time.NewTicker(40 * time.Millisecond)
	defer ticker.Stop()
	lastSlideAt := time.Now()
	needFull := false
	hoverSig := -1

	hitIndex := func(x, y int) int {
		for i := len(st.hits) - 1; i >= 0; i-- {
			if st.hits[i].rect.Contains(x, y) {
				return i
			}
		}
		return -1
	}

	for {
		select {
		case list := <-wifiCh:
			st.WifiScanning = false
			st.WifiList = list
			if len(list) == 0 {
				st.WifiStatus = "No Wi-Fi networks found (or no wireless adapter)."
			} else {
				st.WifiStatus = fmt.Sprintf("Found %d Wi-Fi network(s).", len(list))
			}
			needFull = true

		case wc := <-wifiStatusCh:
			if len(wc.nics) > 0 {
				st.NICs = wc.nics
			}
			st.WifiStatus = wc.status
			needFull = true

		case msg, ok := <-installCh:
			if !ok {
				installCh = nil
				break
			}
			st.ApplyInstallMsg(msg)
			needFull = true

		case <-ticker.C:
			if st.Installing {
				st.AnimPhase += 0.04
				st.DispPct += (float64(st.Pct) - st.DispPct) * 0.16
				if time.Since(lastSlideAt) >= 4800*time.Millisecond {
					st.SlideIdx = (st.SlideIdx + 1) % len(installSlides)
					lastSlideAt = time.Now()
				}
				needFull = true
			}

		case ev := <-in.Events:
			res := ""
			switch ev.Kind {
			case "move":
				st.CurX, st.CurY = ev.X, ev.Y
				st.ShowCursor = true
				idx := hitIndex(ev.X, ev.Y)
				if idx != hoverSig {
					hoverSig = idx
					needFull = true
				} else {
					// ZERO full-screen redraw: move ONLY the 18x22 cursor sprite (~1.6 KB)!
					fb.MoveCursorFast(ev.X, ev.Y)
					continue
				}

			case "click":
				st.CurX, st.CurY = ev.X, ev.Y
				st.ShowCursor = true
				if idx := hitIndex(ev.X, ev.Y); idx >= 0 {
					res = st.handleAction(st.hits[idx].action, st.hits[idx].arg, st.hits[idx].str)
				}
				needFull = true

			case "key":
				if st.WifiModalSSID != "" {
					switch ev.Key {
					case "esc":
						st.handleAction("wifi-cancel", 0, "")
					case "enter":
						res = st.handleAction("wifi-connect", 0, "")
					case "backspace":
						if len(st.WifiPass) > 0 {
							st.WifiPass = st.WifiPass[:len(st.WifiPass)-1]
						}
					default:
						if len(ev.Key) == 1 && len(st.WifiPass) < 64 {
							st.WifiPass += ev.Key
						}
					}
					needFull = true
					break
				}
				if st.ConfirmModal {
					if ev.Key == "esc" {
						st.ConfirmModal = false
					} else if ev.Key == "enter" {
						res = st.handleAction("modal-confirm", 0, "")
					}
					needFull = true
					break
				}
				switch ev.Key {
				case "esc":
					res = st.handleAction("back", 0, "")
				case "enter":
					if st.Step == 7 && st.Done {
						res = st.handleAction("finish", 0, "")
					} else if st.Step < 7 {
						res = st.handleAction("next", 0, "")
					}
				case "tab":
					if st.Step == 5 {
						st.ActiveField = (st.ActiveField + 1) % 3
					}
				case "shift-tab":
					if st.Step == 5 {
						st.ActiveField = (st.ActiveField + 2) % 3
					}
				case "up":
					if st.Step == 0 {
						st.InstallMode = "install"
					} else if st.Step == 1 {
						st.Keymap = "us"
					} else if st.Step == 4 {
						for i := st.Selected - 1; i >= 0; i-- {
							if !st.Disks[i].IsBoot {
								st.Selected = i
								break
							}
						}
					} else if st.Step == 5 {
						st.ActiveField = (st.ActiveField + 2) % 3
					}
				case "down":
					if st.Step == 0 {
						st.InstallMode = "try"
					} else if st.Step == 1 {
						st.Keymap = "gb"
					} else if st.Step == 4 {
						for i := st.Selected + 1; i < len(st.Disks); i++ {
							if !st.Disks[i].IsBoot {
								st.Selected = i
								break
							}
						}
					} else if st.Step == 5 {
						st.ActiveField = (st.ActiveField + 1) % 3
					}
				case "backspace":
					if st.Step == 1 && st.ActiveField == 9 && len(st.KeyTest) > 0 {
						st.KeyTest = st.KeyTest[:len(st.KeyTest)-1]
					} else if st.Step == 5 {
						switch st.ActiveField {
						case 0:
							if len(st.Hostname) > 0 {
								st.Hostname = st.Hostname[:len(st.Hostname)-1]
							}
						case 1:
							if len(st.Password) > 0 {
								st.Password = st.Password[:len(st.Password)-1]
							}
						case 2:
							if len(st.PasswordConf) > 0 {
								st.PasswordConf = st.PasswordConf[:len(st.PasswordConf)-1]
							}
						}
					}
				default:
					if len(ev.Key) == 1 {
						ch := ev.Key[0]
						if st.Step == 1 && st.ActiveField == 9 && len(st.KeyTest) < 40 {
							st.KeyTest += ev.Key
						} else if st.Step == 5 {
							switch st.ActiveField {
							case 0:
								if len(st.Hostname) < 32 && ((ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '-') {
									st.Hostname += strings.ToLower(ev.Key)
								}
							case 1:
								if len(st.Password) < 64 && ch >= 32 && ch <= 126 {
									st.Password += ev.Key
								}
							case 2:
								if len(st.PasswordConf) < 64 && ch >= 32 && ch <= 126 {
									st.PasswordConf += ev.Key
								}
							}
						}
					}
				}
				needFull = true
			}

			switch res {
			case "scan-wifi":
				go func() { wifiCh <- ScanWifiNetworks() }()
			case "wifi-connect":
				ssid, psk := st.pendingWifiSSID, st.pendingWifiPSK
				st.pendingWifiSSID, st.pendingWifiPSK = "", ""
				go func() {
					if err := ConnectWifi(ssid, psk); err != nil {
						wifiStatusCh <- wifiConnMsg{status: "Wi-Fi error: " + err.Error()}
					} else {
						time.Sleep(2 * time.Second)
						wifiStatusCh <- wifiConnMsg{nics: ListNICs(), status: "Connected to " + ssid}
					}
				}()
			case "try-live":
				RunHUD(fb, in)
				return
			case "reboot":
				RunExitAnim(fb, "reboot")
				_ = exec.Command("reboot").Run()
				return
			case "start-install":
				lastSlideAt = time.Now()
				installCh = startInstallAsync(st)
				needFull = true
			}
		}

		if needFull {
			fb.SetCursorState(st.CurX, st.CurY, st.ShowCursor)
			RenderInstaller(fb, st)
			fb.Present()
			needFull = false
		}
	}
}
