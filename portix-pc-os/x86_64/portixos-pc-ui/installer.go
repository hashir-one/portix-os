package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"os"
	"os/exec"
	"strings"
)

type hitAction struct {
	rect   HitRect
	action string
	arg    int
	str    string
}

var tzOptions = []string{"UTC", "Asia/Kolkata", "America/New_York", "Europe/London"}

// InstallerState drives the Ubuntu / Windows 11-style graphical OS Setup Wizard.
type InstallerState struct {
	Step          int // 0=Welcome, 1=Network, 2=Account, 3=Laptop Care, 4=Disk, 5=Installing/Done
	InstallMode   string // "install" | "try"
	Disks         []DiskItem
	NICs          []NICInfo
	Selected      int
	Scheme        string // "mbr" (Legacy BIOS + UEFI, A505 default) | "gpt"
	Hostname      string
	Password      string
	PasswordConf  string
	ShowPassword  bool
	ActiveField   int // 0=hostname, 1=password, 2=confirm
	Timezone      string
	LidPolicy     string // "server" | "ignore" | "suspend"
	EnableFW      bool
	ConfirmModal  bool
	ShowDetails   bool
	Installing    bool
	Done          bool
	Pct           int
	Stage         string
	ErrMsg        string
	Logs          []string
	ValidationErr string
	Firmware      string
	CPUModel      string
	MemTotalMB    uint64
	CurX, CurY    int
	ShowCursor    bool
	hits          []hitAction
}

func NewInstallerState(disks []DiskItem) *InstallerState {
	sel := 0
	foundTarget := false
	for i, d := range disks {
		if !d.IsBoot {
			sel = i
			foundTarget = true
			break
		}
	}
	if !foundTarget {
		sel = -1
	}
	cpu, _ := readCPUInfo()
	mem, _, _ := readMemMB()
	return &InstallerState{
		Step:        0,
		InstallMode: "install",
		Disks:       disks,
		NICs:        ListNICs(),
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

// RenderInstaller renders the full-screen Obsidian Gold Ubuntu/Windows 11-style Setup Wizard.
func RenderInstaller(fb *Framebuffer, st *InstallerState) {
	dst := fb.Canvas
	w, h := fb.Width, fb.Height
	st.hits = st.hits[:0]

	blitAmbientBg(dst)

	// Centered floating Setup Window
	winW := min(1060, w-48)
	winH := min(650, h-48)
	if winW < 700 {
		winW = w - 16
	}
	if winH < 480 {
		winH = h - 16
	}
	wx := (w - winW) / 2
	wy := (h - winH) / 2

	drawShadowedWindow(dst, wx, wy, winW, winH, 16, ColContent, ColBorder)

	// Left Step Sidebar
	sideW := 236
	if winW < 820 {
		sideW = 190
	}
	fillRoundRect(dst, wx+1, wy+1, sideW, winH-2, 15, ColSidebar)
	// Square off right edge of sidebar fill
	fillRect(dst, wx+sideW-16, wy+1, 16, winH-2, ColSidebar)
	fillRect(dst, wx+sideW, wy+1, 1, winH-2, ColBorder)

	// Sidebar Brand
	drawPortixLogo(dst, wx+24, wy+24, 34)
	drawText(dst, wx+68, wy+42, "PortixOS PC", 16, true, ColText)
	drawText(dst, wx+68, wy+58, "Setup Wizard", 11, false, ColMuted)
	fillRect(dst, wx+20, wy+78, sideW-40, 1, ColBorder)

	stepNames := []string{
		"Welcome",
		"Network",
		"Account & Time",
		"Laptop Care",
		"Install Disk",
		"Installing",
	}
	sy := wy + 96
	for i, name := range stepNames {
		isCur := i == st.Step
		isDone := i < st.Step || (i == 5 && st.Done && st.ErrMsg == "")
		rowR := HitRect{X: wx + 12, Y: sy, W: sideW - 24, H: 40}
		if isCur {
			fillRoundRect(dst, rowR.X, rowR.Y, rowR.W, rowR.H, 9, ColGoldSoft)
			fillRect(dst, rowR.X, rowR.Y+9, 3, 22, ColGold)
		}
		if isDone {
			drawCheckCircle(dst, wx+34, sy+20, 10, ColEmeraldBg, ColEmerald)
		} else if isCur {
			fillRoundRect(dst, wx+24, sy+10, 20, 20, 10, ColGold)
			drawTextCenter(dst, wx+34, sy+24, fmt.Sprintf("%d", i+1), 11, true, ColGoldDark)
		} else {
			fillRoundRect(dst, wx+24, sy+10, 20, 20, 10, ColCardHi)
			drawTextCenter(dst, wx+34, sy+24, fmt.Sprintf("%d", i+1), 11, true, ColDim)
		}
		col := ColMuted
		if isCur {
			col = ColText
		} else if isDone {
			col = ColEmerald
		}
		drawText(dst, wx+54, sy+24, name, 13, isCur, col)
		sy += 48
	}

	// Sidebar Footer Hardware Pill
	fillRect(dst, wx+20, wy+winH-96, sideW-40, 1, ColBorder)
	drawText(dst, wx+22, wy+winH-74, "FIRMWARE", 10, true, ColDim)
	drawText(dst, wx+22, wy+winH-56, st.Firmware, 12, true, ColCyan)
	drawText(dst, wx+22, wy+winH-34, fmt.Sprintf("RAM: %.1f GB • hashir.one", float64(st.MemTotalMB)/1024), 11, false, ColDim)

	// Main Right Panel
	px := wx + sideW + 36
	pw := winW - sideW - 72
	py := wy + 34

	// Subtle top-right close/try hint pill
	chipText := "Live Installer"
	cw := measureText(chipText, 11, true) + 20
	drawPill(dst, wx+winW-cw-24, wy+22, chipText, 11, ColGoldSoft, ColGold, ColGold)

	switch st.Step {
	case 0:
		renderStepWelcome(dst, st, px, py, pw)
	case 1:
		renderStepNetwork(dst, st, px, py, pw)
	case 2:
		renderStepAccount(dst, st, px, py, pw)
	case 3:
		renderStepCare(dst, st, px, py, pw)
	case 4:
		renderStepDisk(dst, st, px, py, pw, wy+winH-82)
	case 5:
		renderStepInstall(dst, st, px, py, pw, winH-130)
	}

	// Validation inline error banner
	if st.ValidationErr != "" && st.Step != 5 {
		drawText(dst, px, wy+winH-84, "⚠  "+st.ValidationErr, 12, true, ColRose)
	}

	// Bottom Action Bar
	barY := wy + winH - 68
	fillRect(dst, wx+sideW+1, barY, winW-sideW-2, 1, ColBorder)
	fillRoundRect(dst, wx+sideW+1, barY+1, winW-sideW-2, 66, 15, ColSidebar)
	fillRect(dst, wx+sideW+1, barY+1, winW-sideW-2, 16, ColSidebar)

	if st.Step < 5 {
		if st.Step > 0 {
			br := HitRect{X: px, Y: barY + 15, W: 112, H: 38}
			st.reg(drawButton(dst, br.X, br.Y, br.W, br.H, "< Back", "secondary", st.hovered(br)), "back", 0, "")
		} else {
			drawText(dst, px, barY+38, "Mouse & Keyboard supported  •  Ctrl+Alt+F2: Root Shell", 11, false, ColDim)
		}

		nextLabel := "Continue >"
		style := "primary"
		if st.Step == 0 && st.InstallMode == "try" {
			nextLabel = "Try Live >"
		} else if st.Step == 4 {
			nextLabel = "Install Now"
			if st.Selected < 0 || st.Selected >= len(st.Disks) || st.Disks[st.Selected].IsBoot {
				style = "disabled"
			}
		}
		nr := HitRect{X: wx + winW - 180, Y: barY + 15, W: 146, H: 38}
		st.reg(drawButton(dst, nr.X, nr.Y, nr.W, nr.H, nextLabel, style, st.hovered(nr) && style != "disabled"), "next", 0, "")
	} else if st.Done {
		if st.ErrMsg != "" {
			br := HitRect{X: px, Y: barY + 15, W: 140, H: 38}
			st.reg(drawButton(dst, br.X, br.Y, br.W, br.H, "< Back to Disk", "secondary", st.hovered(br)), "retry", 0, "")
		}
		rr := HitRect{X: wx + winW - 186, Y: barY + 15, W: 152, H: 38}
		lbl := "Restart Now"
		if st.ErrMsg != "" {
			lbl = "Open Live HUD"
		}
		st.reg(drawButton(dst, rr.X, rr.Y, rr.W, rr.H, lbl, "primary", st.hovered(rr)), "finish", 0, "")
	} else {
		drawText(dst, px, barY+38, "Please keep power connected while PortixOS PC installs...", 12, false, ColMuted)
	}

	// Confirmation Modal Overlay (Step 4)
	if st.ConfirmModal && st.Step == 4 && st.Selected >= 0 && st.Selected < len(st.Disks) {
		fillRect(dst, 0, 0, w, h, color.RGBA{0, 0, 0, 165})
		mw, mh := min(540, w-64), 268
		mx, my := (w-mw)/2, (h-mh)/2
		drawShadowedWindow(dst, mx, my, mw, mh, 14, ColCard, ColRose)
		drawText(dst, mx+28, my+42, "Erase disk and install PortixOS PC?", 18, true, ColRose)
		sel := st.Disks[st.Selected]
		szG := float64(sel.SizeBytes) / float64(1<<30)
		drawText(dst, mx+28, my+78, fmt.Sprintf("Drive:   %s  (%s, %.1f GB)", sel.Path, sel.Model, szG), 13, true, ColText)
		drawText(dst, mx+28, my+102, fmt.Sprintf("Scheme:  %s  (BOOT 512M + PORTIX_ROOT ext4)", strings.ToUpper(st.Scheme)), 13, false, ColMuted)
		drawText(dst, mx+28, my+126, fmt.Sprintf("Host:    %s  •  Timezone: %s  •  Lid: %s", st.Hostname, st.Timezone, strings.ToUpper(st.LidPolicy)), 13, false, ColMuted)
		drawText(dst, mx+28, my+164, "All existing data and partitions on this drive will be permanently erased.", 12, false, ColAmber)

		cr := HitRect{X: mx + 28, Y: my + mh - 62, W: 120, H: 40}
		er := HitRect{X: mx + mw - 208, Y: my + mh - 62, W: 180, H: 40}
		st.hits = st.hits[:0] // lock clicks to modal!
		st.reg(drawButton(dst, cr.X, cr.Y, cr.W, cr.H, "Cancel", "secondary", st.hovered(cr)), "modal-cancel", 0, "")
		st.reg(drawButton(dst, er.X, er.Y, er.W, er.H, "Erase & Install", "danger", st.hovered(er)), "modal-confirm", 0, "")
	}

	if st.ShowCursor {
		drawCursor(dst, st.CurX, st.CurY)
	}
}

func renderStepWelcome(dst *image.RGBA, st *InstallerState, x, y, w int) {
	drawText(dst, x, y+24, "Welcome to PortixOS PC", 26, true, ColText)
	drawText(dst, x, y+52, "Turn any old laptop or server into a 24/7 Docker & hosting appliance.", 14, false, ColMuted)
	drawText(dst, x, y+74, "Built by Muhammed Hashir M  •  Alpine 3.21 LTS (x86-64-v1)  •  hashir.one", 12, false, ColDim)

	// Two Ubuntu/Windows-style Mode Selection Cards
	cy := y + 114
	instR := HitRect{X: x, Y: cy, W: w, H: 112}
	isInst := st.InstallMode == "install"
	brd := ColBorder
	bg := ColCard
	if isInst {
		brd, bg = ColGold, ColGoldSoft
	} else if st.hovered(instR) {
		brd = ColMuted
	}
	drawCard(dst, instR.X, instR.Y, instR.W, instR.H, 12, bg, brd)
	drawRadioCircle(dst, x+32, cy+56, 10, isInst)
	drawText(dst, x+58, cy+42, "Install PortixOS PC", 17, true, ColText)
	drawText(dst, x+58, cy+66, "Guided permanent installation to an internal SSD/HDD or USB drive.", 13, false, ColMuted)
	drawText(dst, x+58, cy+88, "Dual GRUB bootloader: works on Legacy BIOS/MBR laptops (A505) & modern UEFI.", 12, false, ColGold)
	st.reg(instR, "mode", 0, "install")

	tryY := cy + 130
	tryR := HitRect{X: x, Y: tryY, W: w, H: 96}
	isTry := st.InstallMode == "try"
	tBrd, tBg := ColBorder, ColCard
	if isTry {
		tBrd, tBg = ColGold, ColGoldSoft
	} else if st.hovered(tryR) {
		tBrd = ColMuted
	}
	drawCard(dst, tryR.X, tryR.Y, tryR.W, tryR.H, 12, tBg, tBrd)
	drawRadioCircle(dst, x+32, tryY+48, 10, isTry)
	drawText(dst, x+58, tryY+38, "Try PortixOS PC Live", 17, true, ColText)
	drawText(dst, x+58, tryY+62, "Boot directly into the Server HUD & Web Panel (:8443) without touching any disk.", 13, false, ColMuted)
	st.reg(tryR, "mode", 0, "try")

	// Included stack chips
	fy := tryY + 126
	drawText(dst, x, fy, "INCLUDED OUT OF THE BOX", 10, true, ColDim)
	chips := []string{"Docker overlay2", "Nginx + PHP 8.3", "MariaDB", "Cloudflare Tunnels", "Lid Protection", "Multi-NIC Firewall"}
	cx := x
	rowY := fy + 16
	for _, ch := range chips {
		tw := measureText(ch, 11, true) + 20
		if cx+tw > x+w {
			cx = x
			rowY += 32
		}
		drawPill(dst, cx, rowY, ch, 11, ColCardHi, ColMuted, ColBorder)
		cx += tw + 8
	}
}

func renderStepNetwork(dst *image.RGBA, st *InstallerState, x, y, w int) {
	drawText(dst, x, y+24, "Network Connection", 24, true, ColText)
	drawText(dst, x, y+50, "Check your detected Ethernet or Wi-Fi adapters before installing.", 13, false, ColMuted)

	rr := HitRect{X: x + w - 120, Y: y + 6, W: 120, H: 34}
	st.reg(drawButton(dst, rr.X, rr.Y, rr.W, rr.H, "Refresh", "secondary", st.hovered(rr)), "refresh-nic", 0, "")

	ny := y + 84
	if len(st.NICs) == 0 {
		drawCard(dst, x, ny, w, 80, 12, ColCard, ColBorder)
		drawText(dst, x+24, ny+45, "No network adapters detected — you can still install offline and configure later.", 13, false, ColAmber)
		ny += 96
	} else {
		for _, nic := range st.NICs {
			if ny > y+360 {
				break
			}
			drawCard(dst, x, ny, w, 72, 12, ColCard, ColBorder)
			dot := ColAmber
			status := "No IPv4 address yet"
			if nic.IP != "" {
				dot = ColEmerald
				status = "Connected  •  " + nic.IP
			}
			fillRoundRect(dst, x+22, ny+28, 14, 14, 7, dot)
			drawText(dst, x+48, ny+33, nic.Name, 15, true, ColText)
			drawText(dst, x+48, ny+53, status, 13, false, dot)
			if nic.IP != "" {
				drawTextRight(dst, x+w-22, ny+42, "http://"+nic.IP+":8443", 12, true, ColCyan)
			}
			ny += 84
		}
	}

	drawCard(dst, x, ny+12, w, 86, 12, ColCardHi, ColBorder)
	drawText(dst, x+22, ny+42, "Offline-Friendly Setup", 14, true, ColText)
	drawText(dst, x+22, ny+66, "All packages are already inside this ISO. Wi-Fi & Cloudflare Tunnels can be", 12, false, ColMuted)
	drawText(dst, x+22, ny+84, "configured after install via the Web Control Panel (http://portix.local:8443).", 12, false, ColMuted)
}

func renderStepAccount(dst *image.RGBA, st *InstallerState, x, y, w int) {
	drawText(dst, x, y+24, "Identity & Administrator Password", 24, true, ColText)
	drawText(dst, x, y+50, "Choose this server's hostname, root/SSH password, and timezone.", 13, false, ColMuted)

	fy := y + 86
	// Hostname
	drawText(dst, x, fy, "COMPUTER NAME (HOSTNAME)", 11, true, ColMuted)
	hr := HitRect{X: x, Y: fy + 10, W: w, H: 44}
	hBrd := ColBorder
	if st.ActiveField == 0 {
		hBrd = ColGold
	}
	drawCard(dst, hr.X, hr.Y, hr.W, hr.H, 9, ColCard, hBrd)
	hTxt := st.Hostname
	if st.ActiveField == 0 {
		hTxt += "_"
	}
	drawText(dst, hr.X+16, hr.Y+27, hTxt, 14, true, ColText)
	st.reg(hr, "field", 0, "")

	// Password
	py := fy + 76
	drawText(dst, x, py, "ROOT / SSH PASSWORD  (leave blank to keep default 'portixos')", 11, true, ColMuted)
	pr := HitRect{X: x, Y: py + 10, W: w - 108, H: 44}
	pBrd := ColBorder
	if st.ActiveField == 1 {
		pBrd = ColGold
	}
	drawCard(dst, pr.X, pr.Y, pr.W, pr.H, 9, ColCard, pBrd)
	pDisp := strings.Repeat("•", len(st.Password))
	if st.ShowPassword {
		pDisp = st.Password
	}
	if st.ActiveField == 1 {
		pDisp += "_"
	}
	drawText(dst, pr.X+16, pr.Y+27, pDisp, 14, true, ColText)
	st.reg(pr, "field", 1, "")

	sr := HitRect{X: x + w - 96, Y: py + 10, W: 96, H: 44}
	sLbl := "Show"
	if st.ShowPassword {
		sLbl = "Hide"
	}
	st.reg(drawButton(dst, sr.X, sr.Y, sr.W, sr.H, sLbl, "secondary", st.hovered(sr)), "toggle-pw", 0, "")

	// Confirm password
	cy := py + 76
	drawText(dst, x, cy, "CONFIRM PASSWORD", 11, true, ColMuted)
	cr := HitRect{X: x, Y: cy + 10, W: w, H: 44}
	cBrd := ColBorder
	if st.ActiveField == 2 {
		cBrd = ColGold
	}
	drawCard(dst, cr.X, cr.Y, cr.W, cr.H, 9, ColCard, cBrd)
	cDisp := strings.Repeat("•", len(st.PasswordConf))
	if st.ShowPassword {
		cDisp = st.PasswordConf
	}
	if st.ActiveField == 2 {
		cDisp += "_"
	}
	drawText(dst, cr.X+16, cr.Y+27, cDisp, 14, true, ColText)
	st.reg(cr, "field", 2, "")

	// Timezone pills
	ty := cy + 84
	drawText(dst, x, ty, "TIMEZONE", 11, true, ColMuted)
	tx := x
	for _, tz := range tzOptions {
		tw := measureText(tz, 12, true) + 26
		tr := HitRect{X: tx, Y: ty + 14, W: tw, H: 36}
		sel := st.Timezone == tz
		bg, fg, brd := ColCard, ColMuted, ColBorder
		if sel {
			bg, fg, brd = ColGoldSoft, ColGold, ColGold
		} else if st.hovered(tr) {
			brd = ColMuted
		}
		fillRoundRect(dst, tr.X, tr.Y, tr.W, tr.H, 18, bg)
		drawRoundBorder(dst, tr.X, tr.Y, tr.W, tr.H, 18, brd)
		drawTextCenter(dst, tr.X+tr.W/2, tr.Y+22, tz, 12, true, fg)
		st.reg(tr, "tz", 0, tz)
		tx += tw + 10
	}
}

func renderStepCare(dst *image.RGBA, st *InstallerState, x, y, w int) {
	drawText(dst, x, y+24, "Laptop Care & Security", 24, true, ColText)
	drawText(dst, x, y+50, "Configure how PortixOS PC behaves when running 24/7 on a laptop.", 13, false, ColMuted)

	opts := []struct {
		key, title, desc string
	}{
		{"server", "Server Mode (Recommended)", "Never suspend when the lid closes; turn LCD backlight OFF (0%) to save power & heat."},
		{"ignore", "Ignore Lid Only", "Keep both server services and LCD display awake when lid closes."},
		{"suspend", "Traditional Suspend", "Sleep the laptop when lid closes (hosted websites go offline)."},
	}
	oy := y + 84
	for _, o := range opts {
		r := HitRect{X: x, Y: oy, W: w, H: 78}
		sel := st.LidPolicy == o.key
		bg, brd := ColCard, ColBorder
		if sel {
			bg, brd = ColGoldSoft, ColGold
		} else if st.hovered(r) {
			brd = ColMuted
		}
		drawCard(dst, r.X, r.Y, r.W, r.H, 12, bg, brd)
		drawRadioCircle(dst, x+28, oy+39, 9, sel)
		drawText(dst, x+52, oy+31, o.title, 15, true, ColText)
		drawText(dst, x+52, oy+54, o.desc, 12, false, ColMuted)
		st.reg(r, "lid", 0, o.key)
		oy += 92
	}

	// Firewall toggle card
	fr := HitRect{X: x, Y: oy + 12, W: w, H: 66}
	fBg, fBrd := ColCard, ColBorder
	if st.EnableFW {
		fBg, fBrd = ColEmeraldBg, ColEmerald
	}
	drawCard(dst, fr.X, fr.Y, fr.W, fr.H, 12, fBg, fBrd)
	if st.EnableFW {
		drawCheckCircle(dst, x+28, fr.Y+33, 10, ColEmeraldBg, ColEmerald)
	} else {
		drawRoundBorder(dst, x+18, fr.Y+23, 20, 20, 6, ColMuted)
	}
	drawText(dst, x+52, fr.Y+28, "Enable Multi-NIC Host Firewall (Default-DROP LAN-only)", 14, true, ColText)
	drawText(dst, x+52, fr.Y+48, "Allows SSH (:22) & Web Panel (:8443) from RFC1918 LAN; preserves Docker chains.", 12, false, ColMuted)
	st.reg(fr, "toggle-fw", 0, "")
}

func renderStepDisk(dst *image.RGBA, st *InstallerState, x, y, w, bottomY int) {
	drawText(dst, x, y+24, "Installation Disk", 24, true, ColText)
	drawText(dst, x, y+50, "Select the drive to erase and install PortixOS PC onto. Boot media is locked.", 13, false, ColMuted)

	dy := y + 78
	if len(st.Disks) == 0 {
		drawCard(dst, x, dy, w, 72, 12, ColRoseBg, ColRose)
		drawText(dst, x+24, dy+42, "No writable target drives detected! Attach a SATA/SCSI/NVMe/USB disk.", 13, true, ColRose)
		dy += 88
	} else {
		for i, d := range st.Disks {
			if dy+64 > bottomY-138 {
				break
			}
			r := HitRect{X: x, Y: dy, W: w, H: 62}
			sel := !d.IsBoot && i == st.Selected
			bg, brd := ColCard, ColBorder
			if d.IsBoot {
				bg = ColBg
			} else if sel {
				bg, brd = ColGoldSoft, ColGold
			} else if st.hovered(r) {
				brd = ColMuted
			}
			drawCard(dst, r.X, r.Y, r.W, r.H, 10, bg, brd)
			szG := float64(d.SizeBytes) / float64(1<<30)
			model := d.Model
			if model == "" {
				model = "Generic Disk"
			}
			col := ColText
			if d.IsBoot {
				col = ColDim
			}
			if d.IsBoot {
				fillRoundRect(dst, x+17, dy+24, 14, 14, 4, ColRoseBg)
				drawRoundBorder(dst, x+17, dy+24, 14, 14, 4, ColRose)
			} else {
				drawRadioCircle(dst, x+24, dy+31, 8, sel)
			}
			drawText(dst, x+46, dy+27, fmt.Sprintf("%s  —  %s", d.Path, model), 14, true, col)
			drawText(dst, x+46, dy+47, fmt.Sprintf("%.1f GB  •  %s", szG, strings.ToUpper(d.Tran)), 12, false, ColMuted)
			if d.IsBoot {
				bw := measureText("LOCKED • BOOT", 11, true) + 20
				drawPill(dst, x+w-bw-16, dy+19, "LOCKED • BOOT", 11, ColRoseBg, ColRose, ColRose)
			} else if sel {
				sw := measureText("SELECTED", 11, true) + 20
				drawPill(dst, x+w-sw-16, dy+19, "SELECTED", 11, ColEmeraldBg, ColEmerald, ColEmerald)
			}
			if !d.IsBoot {
				st.reg(r, "disk", i, "")
			}
			dy += 72
		}
	}

	// Partition Scheme selector cards (MBR vs GPT)
	sy := bottomY - 128
	drawText(dst, x, sy, "BOOTLOADER & PARTITION TABLE", 11, true, ColMuted)
	halfW := (w - 14) / 2
	mbrR := HitRect{X: x, Y: sy + 12, W: halfW, H: 52}
	gptR := HitRect{X: x + halfW + 14, Y: sy + 12, W: halfW, H: 52}

	drawSchemeCard(dst, mbrR, st.Scheme == "mbr", st.hovered(mbrR), "MBR (BIOS + UEFI)", "Recommended for Toshiba A505")
	drawSchemeCard(dst, gptR, st.Scheme == "gpt", st.hovered(gptR), "GPT (UEFI Only)", "Modern UEFI PCs & servers")
	st.reg(mbrR, "scheme", 0, "mbr")
	st.reg(gptR, "scheme", 0, "gpt")

	// Partition Preview Bar
	by := sy + 76
	p1W := w / 5
	fillRoundRect(dst, x, by, p1W, 30, 6, colorWithAlpha(ColCyan, 85))
	drawTextCenter(dst, x+p1W/2, by+19, "BOOT 512M", 11, true, ColText)
	fillRoundRect(dst, x+p1W+6, by, w-p1W-6, 30, 6, colorWithAlpha(ColEmerald, 75))
	drawTextCenter(dst, x+p1W+6+(w-p1W-6)/2, by+19, "PORTIX_ROOT (ext4 • Full Disk)", 11, true, ColText)
}

func drawSchemeCard(dst *image.RGBA, r HitRect, sel, hov bool, title, sub string) {
	bg, brd := ColCard, ColBorder
	if sel {
		bg, brd = ColGoldSoft, ColGold
	} else if hov {
		brd = ColMuted
	}
	drawCard(dst, r.X, r.Y, r.W, r.H, 9, bg, brd)
	drawRadioCircle(dst, r.X+20, r.Y+26, 7, sel)
	drawText(dst, r.X+36, r.Y+23, title, 12, true, ColText)
	drawText(dst, r.X+36, r.Y+40, sub, 11, false, ColMuted)
}

func renderStepInstall(dst *image.RGBA, st *InstallerState, x, y, w, availH int) {
	if st.Done && st.ErrMsg == "" {
		drawCheckCircle(dst, x+24, y+30, 22, ColEmeraldBg, ColEmerald)
		drawText(dst, x+62, y+28, "Installation Complete!", 24, true, ColEmerald)
		drawText(dst, x+62, y+52, "PortixOS PC is installed with dual BIOS + UEFI GRUB bootloader.", 13, false, ColMuted)
		drawCard(dst, x, y+86, w, 136, 12, ColCard, ColBorder)
		drawText(dst, x+24, y+118, "Next Steps", 15, true, ColText)
		drawText(dst, x+24, y+146, "1.  Click Restart Now (and detach the USB / ISO installer media).", 13, false, ColText)
		drawText(dst, x+24, y+170, "2.  Open the Web Control Panel:  http://"+st.Hostname+".local:8443", 13, false, ColCyan)
		drawText(dst, x+24, y+194, "3.  SSH access:  root@<ip>   (default password unchanged if left blank)", 13, false, ColMuted)
		return
	}
	if st.Done && st.ErrMsg != "" {
		drawText(dst, x, y+28, "Installation Failed", 24, true, ColRose)
		drawCard(dst, x, y+56, w, 74, 12, ColRoseBg, ColRose)
		drawText(dst, x+20, y+98, st.ErrMsg, 13, true, ColRose)
	} else {
		drawText(dst, x, y+24, "Installing PortixOS PC...", 24, true, ColText)
		drawText(dst, x, y+50, st.Stage, 13, false, ColMuted)
		drawProgressBar(dst, x, y+68, w, 14, float64(st.Pct)/100.0, ColGold)
		drawTextRight(dst, x+w, y+104, fmt.Sprintf("%d%%", st.Pct), 15, true, ColGold)
	}

	// Live step checklist (like Ubuntu / Windows Setup)
	milestones := []struct {
		pct  int
		name string
	}{
		{16, "Partition target drive (" + strings.ToUpper(st.Scheme) + ")"},
		{28, "Format BOOT (FAT32) & PORTIX_ROOT (ext4)"},
		{50, "Copy PortixOS PC system & Docker stack"},
		{75, "Apply hostname, password, timezone & lid policy"},
		{86, "Install dual GRUB bootloader (BIOS + UEFI)"},
		{96, "Sync buffers & finalize"},
	}
	my := y + 122
	if st.Done && st.ErrMsg != "" {
		my = y + 164
	}
	for _, m := range milestones {
		if st.Pct >= m.pct {
			drawCheckCircle(dst, x+14, my-4, 8, ColEmeraldBg, ColEmerald)
			drawText(dst, x+32, my, m.name, 13, true, ColText)
		} else {
			fillRoundRect(dst, x+6, my-12, 16, 16, 8, ColCardHi)
			drawText(dst, x+32, my, m.name, 13, false, ColDim)
		}
		my += 28
	}

	// Collapsible live details button
	dr := HitRect{X: x, Y: my + 8, W: 140, H: 30}
	dLbl := "Show Details"
	if st.ShowDetails {
		dLbl = "Hide Details"
	}
	st.reg(drawButton(dst, dr.X, dr.Y, dr.W, dr.H, dLbl, "secondary", st.hovered(dr)), "toggle-details", 0, "")
	if st.ShowDetails && availH-(my-y) > 70 {
		ly := dr.Y + 40
		lh := max(60, y+availH-ly)
		drawCard(dst, x, ly, w, lh, 10, ColBg, ColBorder)
		start := 0
		maxLines := (lh - 16) / 18
		if len(st.Logs) > maxLines && maxLines > 0 {
			start = len(st.Logs) - maxLines
		}
		ty := ly + 22
		for _, ln := range st.Logs[start:] {
			drawText(dst, x+14, ty, ln, 11, false, classifyLogColor(ln))
			ty += 18
		}
	}
}

func colorWithAlpha(c color.RGBA, a uint8) color.RGBA {
	c.A = a
	return c
}

func (st *InstallerState) handleAction(action string, arg int, str string) (result string) {
	st.ValidationErr = ""
	switch action {
	case "mode":
		st.InstallMode = str
	case "refresh-nic":
		st.NICs = ListNICs()
	case "field":
		st.ActiveField = arg
	case "toggle-pw":
		st.ShowPassword = !st.ShowPassword
	case "tz":
		st.Timezone = str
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
	case "back":
		if st.Step > 0 && st.Step < 5 {
			st.Step--
		}
	case "next":
		return st.advance()
	case "modal-cancel":
		st.ConfirmModal = false
	case "modal-confirm":
		st.ConfirmModal = false
		st.Step = 5
		st.Installing = true
		return "start-install"
	case "toggle-details":
		st.ShowDetails = !st.ShowDetails
	case "retry":
		st.Done = false
		st.ErrMsg = ""
		st.Step = 4
		st.Pct = 0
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
		st.Step = 3
	case 3:
		st.Step = 4
	case 4:
		if st.Selected < 0 || st.Selected >= len(st.Disks) || st.Disks[st.Selected].IsBoot {
			st.ValidationErr = "Select a valid target drive first."
			return ""
		}
		st.ConfirmModal = true
	}
	return ""
}

// RunInstaller runs the interactive mouse + keyboard graphical Setup Wizard.
func RunInstaller(fb *Framebuffer, in *InputManager) {
	st := NewInstallerState(ListBlockDisks())
	st.CurX, st.CurY = fb.Width/2, fb.Height/2
	st.ShowCursor = true

	RenderInstaller(fb, st)
	fb.Present()

	for {
		ev := <-in.Events
		res := ""
		switch ev.Kind {
		case "move":
			st.CurX, st.CurY = ev.X, ev.Y
			st.ShowCursor = true
		case "click":
			st.CurX, st.CurY = ev.X, ev.Y
			st.ShowCursor = true
			for i := len(st.hits) - 1; i >= 0; i-- {
				if st.hits[i].rect.Contains(ev.X, ev.Y) {
					res = st.handleAction(st.hits[i].action, st.hits[i].arg, st.hits[i].str)
					break
				}
			}
		case "key":
			if st.ConfirmModal {
				if ev.Key == "esc" {
					st.ConfirmModal = false
				} else if ev.Key == "enter" {
					res = st.handleAction("modal-confirm", 0, "")
				}
				break
			}
			switch ev.Key {
			case "esc":
				res = st.handleAction("back", 0, "")
			case "enter":
				if st.Step == 5 && st.Done {
					res = st.handleAction("finish", 0, "")
				} else if st.Step < 5 {
					res = st.handleAction("next", 0, "")
				}
			case "tab":
				if st.Step == 2 {
					st.ActiveField = (st.ActiveField + 1) % 3
				}
			case "shift-tab":
				if st.Step == 2 {
					st.ActiveField = (st.ActiveField + 2) % 3
				}
			case "up":
				if st.Step == 0 {
					st.InstallMode = "install"
				} else if st.Step == 2 {
					st.ActiveField = (st.ActiveField + 2) % 3
				} else if st.Step == 3 {
					switch st.LidPolicy {
					case "suspend":
						st.LidPolicy = "ignore"
					case "ignore":
						st.LidPolicy = "server"
					}
				} else if st.Step == 4 {
					for i := st.Selected - 1; i >= 0; i-- {
						if !st.Disks[i].IsBoot {
							st.Selected = i
							break
						}
					}
				}
			case "down":
				if st.Step == 0 {
					st.InstallMode = "try"
				} else if st.Step == 2 {
					st.ActiveField = (st.ActiveField + 1) % 3
				} else if st.Step == 3 {
					switch st.LidPolicy {
					case "server":
						st.LidPolicy = "ignore"
					case "ignore":
						st.LidPolicy = "suspend"
					}
				} else if st.Step == 4 {
					for i := st.Selected + 1; i < len(st.Disks); i++ {
						if !st.Disks[i].IsBoot {
							st.Selected = i
							break
						}
					}
				}
			case "m":
				if st.Step == 4 {
					if st.Scheme == "mbr" {
						st.Scheme = "gpt"
					} else {
						st.Scheme = "mbr"
					}
				}
			case "backspace":
				if st.Step == 2 {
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
				if st.Step == 2 && len(ev.Key) == 1 {
					ch := ev.Key[0]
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

		RenderInstaller(fb, st)
		fb.Present()

		switch res {
		case "try-live":
			RunHUD(fb, in)
			return
		case "reboot":
			RunExitAnim(fb, "reboot")
			_ = exec.Command("reboot").Run()
			return
		case "start-install":
			runInstallBackend(fb, st)
			RenderInstaller(fb, st)
			fb.Present()
		}
	}
}

func runInstallBackend(fb *Framebuffer, st *InstallerState) {
	sel := st.Disks[st.Selected]
	args := []string{
		"--disk", sel.Path,
		"--scheme", st.Scheme,
		"--hostname", st.Hostname,
		"--lid", st.LidPolicy,
		"--tz", st.Timezone,
	}
	if !st.EnableFW {
		args = append(args, "--no-firewall")
	}
	pwFile := ""
	if st.Password != "" {
		f, err := os.CreateTemp("", "portix-pw-*")
		if err == nil {
			pwFile = f.Name()
			_ = f.Chmod(0600)
			_, _ = f.WriteString(st.Password)
			_ = f.Close()
			args = append(args, "--password-file", pwFile)
			defer os.Remove(pwFile)
		}
	}
	cmd := exec.Command("/usr/local/bin/portix-install", args...)
	var stderrBuf bytes.Buffer
	cmd.Stderr = &stderrBuf
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		st.ErrMsg = err.Error()
		st.Done = true
		return
	}
	if err := cmd.Start(); err != nil {
		st.ErrMsg = err.Error()
		st.Done = true
		return
	}
	sc := bufio.NewScanner(stdout)
	for sc.Scan() {
		line := sc.Text()
		var p struct {
			Pct   int    `json:"pct"`
			Stage string `json:"stage"`
			Error string `json:"error"`
		}
		if json.Unmarshal([]byte(line), &p) == nil && p.Stage != "" {
			st.Pct = p.Pct
			st.Stage = p.Stage
			st.Logs = append(st.Logs, fmt.Sprintf("[%3d%%] %s", p.Pct, p.Stage))
			if p.Error != "" {
				st.ErrMsg = p.Error
			}
		} else {
			st.Logs = append(st.Logs, line)
		}
		RenderInstaller(fb, st)
		fb.Present()
	}
	if err := cmd.Wait(); err != nil && st.ErrMsg == "" {
		msg := strings.TrimSpace(stderrBuf.String())
		if msg != "" {
			lines := strings.Split(msg, "\n")
			msg = lines[len(lines)-1]
			st.Logs = append(st.Logs, "[ERR] "+msg)
			st.ErrMsg = msg
		} else {
			st.ErrMsg = err.Error()
		}
	}
	st.Installing = false
	st.Done = true
}
