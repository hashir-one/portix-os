package main

import (
	"fmt"
	"image"
	"image/color"
	"math"
	"os/exec"
	"strings"
	"time"
)

var (
	hudTabs    = []string{"Overview", "Services", "Network", "Storage", "Logs", "Power & Lid"}
	hudTabKeys = []string{"overview", "services", "network", "storage", "logs", "power"}
	logSources = []string{"portix", "nginx", "panel-tunnel", "apps-tunnel", "system"}
)

type hudHit struct {
	rect   HitRect
	action string
	arg    int
	str    string
}

type hudState struct {
	activeTab int
	logSrc    string
	logLines  []string
	cpuHist   []float64
	ramHist   []float64
	phase     float64
	curX      int
	curY      int
	showCur   bool
	modal     string // "" | "reboot" | "poweroff"
	statusMsg string
	hits      []hudHit
}

func newHUDState(snap SysSnapshot) *hudState {
	ramPct := 0.0
	if snap.MemTotalMB > 0 {
		ramPct = float64(snap.MemUsedMB) / float64(snap.MemTotalMB) * 100
	}
	ch := make([]float64, 18)
	rh := make([]float64, 18)
	for i := range ch {
		ch[i] = math.Max(4, snap.CPUPct)
		rh[i] = math.Max(4, ramPct)
	}
	return &hudState{
		logSrc:   "portix",
		logLines: snap.Logs,
		cpuHist:  ch,
		ramHist:  rh,
	}
}

func (hs *hudState) reg(r HitRect, action string, arg int, str string) {
	hs.hits = append(hs.hits, hudHit{rect: r, action: action, arg: arg, str: str})
}

func (hs *hudState) hovered(r HitRect) bool {
	return hs.showCur && r.Contains(hs.curX, hs.curY)
}

// RenderHUD draws the widescreen Obsidian Liquid Glass Server HUD (matching mobile design system!).
func RenderHUD(fb *Framebuffer, snap SysSnapshot, activeTab int, curX, curY int, showCursor bool) {
	hs := newHUDState(snap)
	hs.activeTab = activeTab
	hs.curX, hs.curY, hs.showCur = curX, curY, showCursor
	renderHUDState(fb, snap, hs)
}

func renderHUDState(fb *Framebuffer, snap SysSnapshot, hs *hudState) {
	dst := fb.Canvas
	w, h := fb.Width, fb.Height
	hs.hits = hs.hits[:0]

	blitAmbientBg(dst)

	// Glass Left Sidebar Rail
	railW := 214
	fillRect(dst, 0, 0, railW, h, ColSidebar)
	fillRect(dst, railW-1, 0, 1, h, ColDivider)
	DrawMiniHexIcon(dst, 36, 34, 1.35)
	drawText(dst, 60, 34, "PORTIX", 16, true, ColText)
	drawText(dst, 60, 50, "Server OS", 11, false, ColCyan)
	fillRect(dst, 18, 66, railW-36, 1, ColDivider)

	ty := 82
	for i, name := range hudTabs {
		r := HitRect{X: 12, Y: ty, W: railW - 24, H: 40}
		isCur := i == hs.activeTab
		if isCur {
			drawGlassCard(dst, r.X, r.Y, r.W, r.H, 10, ColCyanSoft, color.RGBA{56, 189, 248, 86})
			fillRoundRect(dst, r.X+2, r.Y+9, 3, 22, 2, ColCyan)
		} else if hs.hovered(r) {
			drawGlassCard(dst, r.X, r.Y, r.W, r.H, 10, ColCardHi, ColBorderDim)
		}
		icCol := ColMuted
		if isCur {
			icCol = ColCyan
		}
		DrawNavIcon(dst, hudTabKeys[i], float64(r.X+24), float64(r.Y+20), icCol)
		txCol := ColMuted
		if isCur {
			txCol = ColText
		}
		drawText(dst, r.X+44, r.Y+25, name, 13, isCur, txCol)
		drawTextRight(dst, r.X+r.W-12, r.Y+24, fmt.Sprintf("%d", i+1), 10, false, ColDim)
		hs.reg(r, "tab", i, "")
		ty += 46
	}

	// Sidebar Footer
	fillRect(dst, 18, h-100, railW-36, 1, ColDivider)
	acLbl := "Battery"
	if snap.ACOnline {
		acLbl = "AC Power"
	}
	if snap.BatteryPct >= 0 {
		acLbl = fmt.Sprintf("%s • %d%%", acLbl, snap.BatteryPct)
	}
	drawText(dst, 20, h-74, acLbl, 12, false, ColMuted)
	drawText(dst, 20, h-52, "Uptime  "+snap.Uptime, 12, false, ColMuted)
	drawText(dst, 20, h-26, "hashir.one", 12, true, ColCyan)

	// Main Content Area
	ox := railW + 26
	oy := 22
	cw := w - ox - 26

	// Header strip (clock / health / status pills)
	activeSvc := 0
	for _, s := range snap.Services {
		if s.Active {
			activeSvc++
		}
	}
	now := time.Now()
	hh, mm := now.Format("15"), now.Format("04")
	colonCol := ColCyan
	if int(hs.phase*2)%2 == 1 {
		colonCol = color.RGBA{56, 189, 248, 95}
	}
	switch hs.activeTab {
	case 0: // Hero Overview (Obsidian Liquid Glass bento!)
		drawText(dst, ox, oy+32, hh, 34, true, ColText)
		hhW := measureText(hh, 34, true)
		drawText(dst, ox+hhW+2, oy+30, ":", 30, false, colonCol)
		drawText(dst, ox+hhW+14, oy+32, mm, 34, false, color.RGBA{226, 232, 240, 255})
		drawText(dst, ox+hhW+76, oy+16, strings.ToUpper(snap.Hostname), 11, true, ColCyan)
		drawText(dst, ox+hhW+76, oy+34, truncateText(snap.CPUModel, 280, 12, false), 12, false, ColMuted)

		// Top-right status pills
		pmTxt := fmt.Sprintf("%s • %d°C", strings.ToUpper(snap.PowerMode), snap.TempC)
		pw2 := measureText(pmTxt, 11, true) + 22
		drawPill(dst, ox+cw-pw2, oy+8, pmTxt, 11, ColCyanSoft, ColCyan, ColBorder)
		healthCol, healthBg := ColEmerald, ColEmeraldBg
		if activeSvc < len(snap.Services) {
			healthCol, healthBg = ColAmber, ColAmberBg
		}
		hTxt := fmt.Sprintf("%d/%d HEALTHY", activeSvc, len(snap.Services))
		pw1 := measureText(hTxt, 11, true) + 22
		drawPill(dst, ox+cw-pw2-pw1-10, oy+8, hTxt, 11, healthBg, healthCol, healthCol)

		// Telemetry Bento Row (CPU Ring+Sparkline, RAM Ring+Sparkline, Health Ring)
		rowY := oy + 58
		gap := 16
		cardW := (cw - gap*2) / 3
		cardH := 158
		drawGaugeCard(dst, ox, rowY, cardW, cardH, "CPU LOAD", fmt.Sprintf("%.1f%%", snap.CPUPct), fmt.Sprintf("%d Cores • %d°C", snap.CPUCores, snap.TempC), snap.CPUPct/100.0, ColCyan, hs.cpuHist)
		ramPct := 0.0
		if snap.MemTotalMB > 0 {
			ramPct = float64(snap.MemUsedMB) / float64(snap.MemTotalMB)
		}
		drawGaugeCard(dst, ox+cardW+gap, rowY, cardW, cardH, "MEMORY", fmt.Sprintf("%.1fG", float64(snap.MemUsedMB)/1024), fmt.Sprintf("of %.1f GB • ZRAM %dM", float64(snap.MemTotalMB)/1024, snap.ZramMB), ramPct, ColBlue, hs.ramHist)

		// Health Radar Ring card
		hx := ox + (cardW+gap)*2
		drawGlassCard(dst, hx, rowY, cardW, cardH, 16, ColCard, ColBorderDim)
		drawText(dst, hx+18, rowY+26, "SYSTEM HEALTH", 10, true, ColMuted)
		hFrac := float64(activeSvc) / float64(max(1, len(snap.Services)))
		DrawRingGauge(dst, float64(hx+68), float64(rowY+92), 40, 7.5, hFrac, color.RGBA{255, 255, 255, 22}, healthCol)
		drawDashedArcFast(dst, float64(hx+68), float64(rowY+92), 49, 1.5, hs.phase*0.8, 0.5, 0.4, color.RGBA{healthCol.R, healthCol.G, healthCol.B, 110})
		drawTextCenter(dst, hx+68, rowY+97, fmt.Sprintf("%d/%d", activeSvc, len(snap.Services)), 15, true, ColText)
		drawText(dst, hx+126, rowY+74, "Lid Protect", 11, false, ColMuted)
		drawText(dst, hx+126, rowY+92, strings.ToUpper(snap.LidPolicy), 13, true, ColEmerald)
		drawText(dst, hx+126, rowY+116, "Firewall", 11, false, ColMuted)
		drawText(dst, hx+126, rowY+134, "PORTIX_INPUT", 12, true, ColCyan)

		// ZRAM | STORAGE dual bar card
		sy := rowY + cardH + 16
		drawGlassCard(dst, ox, sy, cw, 74, 14, ColCard, ColBorderDim)
		drawText(dst, ox+20, sy+26, "STORAGE /", 10, true, ColMuted)
		dPct := 0.0
		if snap.DiskTotalG > 0 {
			dPct = snap.DiskUsedG / snap.DiskTotalG
		}
		drawTextRight(dst, ox+cw/2-24, sy+26, fmt.Sprintf("%.1f / %.1f GB", snap.DiskUsedG, snap.DiskTotalG), 12, true, ColText)
		drawProgressBar(dst, ox+20, sy+42, cw/2-44, 8, dPct, ColEmerald)
		fillRect(dst, ox+cw/2, sy+18, 1, 38, ColDivider)
		drawText(dst, ox+cw/2+24, sy+26, "NETWORK", 10, true, ColMuted)
		drawTextRight(dst, ox+cw-20, sy+26, snap.PrimaryNIC+"  •  "+snap.PrimaryIP, 12, true, ColCyan)
		drawText(dst, ox+cw/2+24, sy+50, "mDNS: http://portix.local:8443", 12, false, ColMuted)

		// Topology + QR row
		midY := sy + 90
		qrW := min(370, cw*42/100)
		topoW := cw - qrW - 16
		drawGlassCard(dst, ox, midY, topoW, 152, 16, color.RGBA{11, 20, 36, 224}, ColBorder)
		drawText(dst, ox+20, midY+28, "WAN  →  CLOUDFLARE  →  "+strings.ToUpper(snap.Hostname), 11, true, ColCyan)
		drawTopoRow(dst, ox+20, midY+58, topoW-40, "Web Control Panel", "http://"+snap.PrimaryIP+":8443", ColEmerald)
		fillRect(dst, ox+20, midY+78, topoW-40, 1, ColDivider)
		drawTopoRow(dst, ox+20, midY+100, topoW-40, "SSH Access", "root@"+snap.PrimaryIP+" :22", ColCyan)
		fillRect(dst, ox+20, midY+120, topoW-40, 1, ColDivider)
		drawTopoRow(dst, ox+20, midY+138, topoW-40, "Docker Engine", "overlay2 • native x86_64", ColBlue)

		panelURL := "http://portix.local:8443"
		if snap.PrimaryIP != "Offline" && snap.PrimaryIP != "" {
			panelURL = "http://" + snap.PrimaryIP + ":8443"
		}
		qx := ox + topoW + 16
		drawGlassCard(dst, qx, midY, qrW, 152, 16, ColCard, ColBorderDim)
		drawQRCode(dst, qx+16, midY+18, 116, panelURL)
		drawText(dst, qx+148, midY+46, "Web Panel", 16, true, ColText)
		drawText(dst, qx+148, midY+72, truncateText(panelURL, qrW-162, 12, true), 12, true, ColCyan)
		drawText(dst, qx+148, midY+96, "portix.local:8443", 12, false, ColMuted)
		drawText(dst, qx+148, midY+122, "Scan from phone on LAN", 11, false, ColDim)

		// Recent Activity Card
		logY := midY + 168
		logH := max(110, h-logY-20)
		drawGlassCard(dst, ox, logY, cw, logH, 14, ColCard, ColBorderDim)
		drawText(dst, ox+20, logY+26, "RECENT ACTIVITY", 10, true, ColMuted)
		ly := logY + 50
		for _, ln := range snap.Logs {
			if ly > logY+logH-14 {
				break
			}
			drawText(dst, ox+20, ly, truncateText(ln, cw-40, 12, false), 12, false, classifyLogColor(ln))
			ly += 20
		}

	case 1: // Services (with Start/Stop/Restart buttons!)
		drawText(dst, ox, oy+28, "OpenRC Stack Services", 22, true, ColText)
		if hs.statusMsg != "" {
			drawTextRight(dst, ox+cw, oy+26, hs.statusMsg, 12, true, ColCyan)
		}
		sy := oy + 52
		cols := 2
		gap := 14
		sw := (cw - gap) / cols
		for i, s := range snap.Services {
			sx := ox + (i%cols)*(sw+gap)
			yy := sy + (i/cols)*72
			drawGlassCard(dst, sx, yy, sw, 60, 12, ColCard, ColBorderDim)
			dot := ColRose
			if s.Active {
				dot = ColEmerald
			}
			fillRoundRect(dst, sx+16, yy+24, 10, 10, 5, dot)
			drawText(dst, sx+36, yy+34, s.Name, 14, true, ColText)
			// Clickable Restart + Start/Stop pills
			rr := HitRect{X: sx + sw - 156, Y: yy + 15, W: 72, H: 30}
			hs.reg(drawButton(dst, rr.X, rr.Y, rr.W, rr.H, "Restart", "secondary", hs.hovered(rr)), "svc-restart", i, s.Name)
			actLbl, actStyle, actKey := "Start", "primary", "svc-start"
			if s.Active {
				actLbl, actStyle, actKey = "Stop", "danger", "svc-stop"
			}
			tr := HitRect{X: sx + sw - 76, Y: yy + 15, W: 62, H: 30}
			hs.reg(drawButton(dst, tr.X, tr.Y, tr.W, tr.H, actLbl, actStyle, hs.hovered(tr)), actKey, i, s.Name)
		}

	case 2: // Network
		drawText(dst, ox, oy+28, "Network, mDNS & Tunnels", 22, true, ColText)
		drawGlassCard(dst, ox, oy+52, cw, 178, 14, ColCard, ColBorder)
		drawText(dst, ox+22, oy+86, "Primary Interface:   "+snap.PrimaryNIC+"  —  "+snap.PrimaryIP, 15, true, ColText)
		drawText(dst, ox+22, oy+116, "Web Control Panel:   http://"+snap.PrimaryIP+":8443   (or http://portix.local:8443)", 13, false, ColCyan)
		drawText(dst, ox+22, oy+146, "Firewall Policy:     PORTIX_INPUT default-DROP (RFC1918 LAN IPv4 + IPv6)", 13, false, ColEmerald)
		drawText(dst, ox+22, oy+176, "Tunnels & Domains:   Configure Cloudflare Tunnels, SSH & apps in Web Panel (:8443)", 13, false, ColMuted)

	case 3: // Storage & SMART
		drawText(dst, ox, oy+28, "Storage & SMART Disk Health", 22, true, ColText)
		dy := oy + 52
		for _, d := range snap.Disks {
			drawGlassCard(dst, ox, dy, cw, 68, 12, ColCard, ColBorderDim)
			drawText(dst, ox+20, dy+28, fmt.Sprintf("%s  —  %s", d.Path, d.Model), 14, true, ColText)
			drawText(dst, ox+20, dy+50, fmt.Sprintf("%.1f GB  •  %s  •  Temp %d°C", float64(d.SizeBytes)/(1<<30), strings.ToUpper(d.Tran), d.TempC), 12, false, ColMuted)
			bg, fg := ColEmeraldBg, ColEmerald
			if d.Smart == "FAIL" {
				bg, fg = ColRoseBg, ColRose
			} else if d.IsBoot {
				bg, fg = ColCyanSoft, ColCyan
			}
			bw := measureText(d.Smart, 11, true) + 22
			drawPill(dst, ox+cw-bw-18, dy+21, d.Smart, 11, bg, fg, fg)
			dy += 80
		}

	case 4: // Logs w/ clickable source pills
		drawText(dst, ox, oy+28, "System & Service Logs", 22, true, ColText)
		lx := ox
		for _, src := range logSources {
			tw := measureText(src, 11, true) + 24
			r := HitRect{X: lx, Y: oy + 46, W: tw, H: 30}
			bg, fg, brd := ColCard, ColMuted, ColBorderDim
			if hs.logSrc == src {
				bg, fg, brd = ColCyanSoft, ColCyan, color.RGBA{56, 189, 248, 145}
			}
			drawGlassCard(dst, r.X, r.Y, r.W, r.H, 15, bg, brd)
			drawTextCenter(dst, r.X+r.W/2, r.Y+19, src, 11, true, fg)
			hs.reg(r, "log-src", 0, src)
			lx += tw + 8
		}
		drawGlassCard(dst, ox, oy+90, cw, h-oy-112, 14, ColBg, ColBorderDim)
		ly := oy + 118
		for _, ln := range hs.logLines {
			if ly > h-40 {
				break
			}
			drawText(dst, ox+18, ly, truncateText(ln, cw-36, 12, false), 12, false, classifyLogColor(ln))
			ly += 20
		}

	case 5: // Power & Lid Care
		drawText(dst, ox, oy+28, "Power, Governor & Laptop Lid Protection", 22, true, ColText)
		drawText(dst, ox, oy+62, "LID-CLOSE POLICY", 10, true, ColDim)
		thirdW := (cw - 24) / 3
		for i, k := range []string{"server", "ignore", "suspend"} {
			r := HitRect{X: ox + i*(thirdW+12), Y: oy + 76, W: thirdW, H: 74}
			sel := snap.LidPolicy == k
			bg, brd := ColCard, ColBorderDim
			if sel {
				bg, brd = ColCyanSoft, color.RGBA{56, 189, 248, 145}
			}
			drawGlassCard(dst, r.X, r.Y, r.W, r.H, 12, bg, brd)
			drawRadioCircle(dst, r.X+22, r.Y+37, 8, sel)
			drawText(dst, r.X+42, r.Y+34, strings.ToUpper(k), 14, true, ColText)
			sub := "Ignore + LCD OFF"
			if k == "ignore" {
				sub = "Keep awake"
			} else if k == "suspend" {
				sub = "Sleep laptop"
			}
			drawText(dst, r.X+42, r.Y+54, sub, 11, false, ColMuted)
			hs.reg(r, "lid", 0, k)
		}

		drawText(dst, ox, oy+178, "CPU POWER MODE", 10, true, ColDim)
		qW := (cw - 36) / 4
		for i, m := range []string{"eco", "balanced", "turbo", "auto"} {
			r := HitRect{X: ox + i*(qW+12), Y: oy + 192, W: qW, H: 52}
			sel := snap.PowerMode == m
			bg, brd := ColCard, ColBorderDim
			if sel {
				bg, brd = ColCyanSoft, color.RGBA{56, 189, 248, 145}
			}
			drawGlassCard(dst, r.X, r.Y, r.W, r.H, 12, bg, brd)
			drawTextCenter(dst, r.X+r.W/2, r.Y+31, strings.ToUpper(m), 13, true, ColText)
			hs.reg(r, "power", 0, m)
		}

		br := HitRect{X: ox, Y: oy + 278, W: 164, H: 44}
		rr := HitRect{X: ox + 180, Y: oy + 278, W: 150, H: 44}
		pr := HitRect{X: ox + 346, Y: oy + 278, W: 150, H: 44}
		hs.reg(drawButton(dst, br.X, br.Y, br.W, br.H, "Blank Screen", "secondary", hs.hovered(br)), "blank", 0, "")
		hs.reg(drawButton(dst, rr.X, rr.Y, rr.W, rr.H, "Reboot", "primary", hs.hovered(rr)), "ask-reboot", 0, "")
		hs.reg(drawButton(dst, pr.X, pr.Y, pr.W, pr.H, "Power Off", "danger", hs.hovered(pr)), "ask-poweroff", 0, "")
	}

	if hs.modal != "" {
		FillDimOverlay(dst, 175)
		mw, mh := 440, 190
		mx, my := (w-mw)/2, (h-mh)/2
		drawShadowedWindow(dst, mx, my, mw, mh, 16, ColSurface, ColBorder)
		title := "Reboot PortixOS PC?"
		actLbl, actStyle := "Reboot Now", "primary"
		if hs.modal == "poweroff" {
			title = "Shut down PortixOS PC?"
			actLbl, actStyle = "Power Off", "danger"
		}
		drawText(dst, mx+28, my+46, title, 18, true, ColText)
		drawText(dst, mx+28, my+78, "Running services & containers will stop gracefully.", 13, false, ColMuted)
		hs.hits = hs.hits[:0]
		cr := HitRect{X: mx + 28, Y: my + mh - 60, W: 112, H: 38}
		ok := HitRect{X: mx + mw - 160, Y: my + mh - 60, W: 132, H: 38}
		hs.reg(drawButton(dst, cr.X, cr.Y, cr.W, cr.H, "Cancel", "secondary", hs.hovered(cr)), "modal-cancel", 0, "")
		hs.reg(drawButton(dst, ok.X, ok.Y, ok.W, ok.H, actLbl, actStyle, hs.hovered(ok)), "modal-ok", 0, hs.modal)
	}

	if fb.mem == nil && hs.showCur {
		drawCursor(dst, hs.curX, hs.curY)
	}
}

func drawGaugeCard(dst *image.RGBA, x, y, w, h int, label, value, sub string, frac float64, col color.RGBA, hist []float64) {
	drawGlassCard(dst, x, y, w, h, 16, ColCard, ColBorderDim)
	drawText(dst, x+18, y+26, label, 10, true, ColMuted)
	DrawRingGauge(dst, float64(x+60), float64(y+88), 34, 6.5, frac, color.RGBA{255, 255, 255, 22}, col)
	drawTextCenter(dst, x+60, y+93, value, 13, true, ColText)
	if len(hist) > 1 {
		DrawSparkline(dst, x+110, y+52, w-128, 66, hist, col)
	}
	drawText(dst, x+18, y+140, sub, 11, false, ColMuted)
}

func drawTopoRow(dst *image.RGBA, x, y, w int, label, val string, dotCol color.RGBA) {
	drawDotAA(dst, float64(x+6), float64(y-4), 4.0, dotCol)
	drawText(dst, x+18, y, label, 12, false, ColMuted)
	drawTextRight(dst, x+w, y, val, 12, true, ColText)
}

// RunHUD runs the async Server HUD (background telemetry poller + fast dirty-rect cursor!).
func RunHUD(fb *Framebuffer, in *InputManager) {
	snap := CollectSnapshot()
	hs := newHUDState(snap)
	hs.curX, hs.curY = fb.Width/2, fb.Height/2
	hs.showCur = true
	fb.SetCursorState(hs.curX, hs.curY, true)

	renderHUDState(fb, snap, hs)
	fb.Present()

	snapCh := make(chan SysSnapshot, 2)
	stopPoll := make(chan struct{})
	defer close(stopPoll)
	go func() {
		for {
			select {
			case <-stopPoll:
				return
			case <-time.After(3 * time.Second):
				if IsLidClosed() {
					continue
				}
				snapCh <- CollectSnapshot()
			}
		}
	}()

	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()

	for {
		needFull := false
		select {
		case s := <-snapCh:
			snap = s
			hs.cpuHist = append(hs.cpuHist[1:], math.Max(2, snap.CPUPct))
			ramPct := 0.0
			if snap.MemTotalMB > 0 {
				ramPct = float64(snap.MemUsedMB) / float64(snap.MemTotalMB) * 100
			}
			hs.ramHist = append(hs.ramHist[1:], math.Max(2, ramPct))
			if hs.activeTab == 0 {
				hs.logLines = snap.Logs
				needFull = true
			} else if hs.activeTab == 4 {
				hs.logLines = ReadLogTailSource(hs.logSrc, 22)
				needFull = true
			}

		case <-ticker.C:
			if IsLidClosed() {
				continue
			}
			hs.phase += 0.5
			if hs.activeTab == 0 {
				needFull = true
			}

		case ev := <-in.Events:
			switch ev.Kind {
			case "move":
				hs.curX, hs.curY = ev.X, ev.Y
				hs.showCur = true
				fb.MoveCursorFast(ev.X, ev.Y)
				continue

			case "click":
				fb.Wake()
				hs.curX, hs.curY = ev.X, ev.Y
				hs.showCur = true
				for i := len(hs.hits) - 1; i >= 0; i-- {
					h := hs.hits[i]
					if !h.rect.Contains(ev.X, ev.Y) {
						continue
					}
					switch h.action {
					case "tab":
						hs.activeTab = h.arg
						if h.arg == 4 {
							hs.logLines = ReadLogTailSource(hs.logSrc, 22)
						}
					case "log-src":
						hs.logSrc = h.str
						hs.logLines = ReadLogTailSource(hs.logSrc, 22)
					case "svc-start":
						hs.statusMsg = "Starting " + h.str + "..."
						go func(n string) { _ = ServiceAction(n, "start"); snapCh <- CollectSnapshot() }(h.str)
					case "svc-stop":
						hs.statusMsg = "Stopping " + h.str + "..."
						go func(n string) { _ = ServiceAction(n, "stop"); snapCh <- CollectSnapshot() }(h.str)
					case "svc-restart":
						hs.statusMsg = "Restarting " + h.str + "..."
						go func(n string) { _ = ServiceAction(n, "restart"); snapCh <- CollectSnapshot() }(h.str)
					case "lid":
						snap.LidPolicy = h.str
						SetLidPolicy(h.str)
					case "power":
						snap.PowerMode = h.str
						SetPowerMode(h.str)
					case "blank":
						fb.Sleep()
						continue
					case "ask-reboot":
						hs.modal = "reboot"
					case "ask-poweroff":
						hs.modal = "poweroff"
					case "modal-cancel":
						hs.modal = ""
					case "modal-ok":
						mode := h.str
						hs.modal = ""
						RunExitAnim(fb, mode)
						if mode == "reboot" {
							_ = exec.Command("reboot").Run()
						} else {
							_ = exec.Command("poweroff").Run()
						}
						return
					}
					break
				}
				needFull = true

			case "key":
				fb.Wake()
				switch ev.Key {
				case "1", "2", "3", "4", "5", "6":
					hs.activeTab = int(ev.Key[0] - '1')
					if hs.activeTab == 4 {
						hs.logLines = ReadLogTailSource(hs.logSrc, 22)
					}
				case "up":
					hs.activeTab = (hs.activeTab + len(hudTabs) - 1) % len(hudTabs)
				case "down", "tab":
					hs.activeTab = (hs.activeTab + 1) % len(hudTabs)
				case "r":
					hs.modal = "reboot"
				case "p":
					hs.modal = "poweroff"
				case "b":
					fb.Sleep()
					continue
				case "esc":
					hs.modal = ""
				}
				needFull = true
			}
		}

		if needFull {
			fb.SetCursorState(hs.curX, hs.curY, hs.showCur)
			renderHUDState(fb, snap, hs)
			fb.Present()
		}
	}
}
