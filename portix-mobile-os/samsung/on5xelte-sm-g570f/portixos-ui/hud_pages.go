package main

import (
	"fmt"
	"image"
	"image/color"
	"math"
	"strings"
	"time"
)

type wrappedLogLine struct {
	text    string
	col     color.RGBA
	divider bool
}

func classifyLogColor(raw string) color.RGBA {
	low := toLower(raw)
	// Respect explicit structured log levels first (cloudflared INF/WRN/ERR, nginx [emerg]/[crit]/[error]/[warn]).
	if containsAny(low, " err ", "[emerg]", "[crit]", "[error]", "panic:", "fatal:", "status: crashed") {
		return ColRose
	}
	if containsAny(low, " wrn ", "[warn]", "warn ", "warning:", "timeout", "refused") {
		return ColAmber
	}
	if containsAny(low, " inf ", "hard_fail=false") {
		if containsAny(low, "registered", "ready", "accepted", "started", "healthy", "✓") {
			return bootEmerald
		}
		return ColMuted
	}
	// Fallback keyword check ignoring benign hard_fail=false
	san := strings.ReplaceAll(low, "hard_fail=false", "")
	if containsAny(san, "err", "fail", "crash", "panic") {
		return ColRose
	}
	if containsAny(san, "warn") {
		return ColAmber
	}
	if containsAny(san, "registered", "ready", "accepted", "started", "✓") {
		return bootEmerald
	}
	return ColMuted
}

func (a *App) setLogsLocked(src string, lines []string) {
	a.logSource = src
	a.logLines = lines
	maxW := a.fb.Width - 98
	out := make([]wrappedLogLine, 0, len(lines)*2)
	for _, raw := range lines {
		col := classifyLogColor(raw)
		wls := wrapText(raw, maxW, 14, false, 2)
		for idx, wl := range wls {
			out = append(out, wrappedLogLine{
				text:    wl,
				col:     col,
				divider: idx == len(wls)-1,
			})
		}
	}
	a.logWrapped = out
}

func (a *App) loadLogsAsync(key string, clearWhileLoading bool) {
	a.mu.Lock()
	a.logSource = key
	a.logLoading = true
	if clearWhileLoading {
		a.logLines = nil
		a.logWrapped = []wrappedLogLine{{text: "Loading " + key + " logs...", col: ColDim}}
	}
	a.dirty = true
	a.mu.Unlock()
	a.kickRender()

	go func() {
		lines := ReadLogTail(key, 18)
		a.mu.Lock()
		if a.logSource == key {
			a.setLogsLocked(key, lines)
			a.logLoading = false
			a.dirty = true
		}
		a.mu.Unlock()
		a.kickRender()
	}()
}

func (a *App) ensureNavStaticBar() {
	navH := 104
	navW := a.fb.Width - 48
	if a.navStaticBar != nil && a.navStaticBar.Bounds().Dx() == navW && a.navStaticBar.Bounds().Dy() == navH {
		return
	}
	bar := image.NewRGBA(image.Rect(0, 0, navW, navH))
	ny := a.fb.Height - navH - 20
	// Seed bottom slice from baked bg so semi-transparent nav glass matches exactly on fast copy.
	for y := 0; y < navH; y++ {
		srcOff := (ny+y)*a.fb.Width*4 + 24*4
		copy(bar.Pix[y*bar.Stride:y*bar.Stride+navW*4], a.bg.pix[srcOff:srcOff+navW*4])
	}
	DrawGlassCard(bar, 0, 0, navW, navH, 34, color.RGBA{9, 14, 26, 240}, color.RGBA{255, 255, 255, 22})
	a.navStaticBar = bar
}

func (a *App) ensureClockSprite(hh, mm string) {
	key := hh + ":" + mm
	if a.clockImg != nil && a.clockKey == key {
		return
	}
	hhW := MeasureText(hh, 86, true)
	colW := MeasureText(":", 78, false)
	mmW := MeasureText(mm, 86, false)
	w := max(290, hhW+colW+mmW+24)
	h := 104
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	DrawText(img, 0, 86, hh, 86, true, color.RGBA{248, 250, 252, 255})
	DrawText(img, hhW+colW+8, 86, mm, 86, false, color.RGBA{226, 232, 240, 255})
	a.clockKey = key
	a.clockImg = img
	a.clockHHW = hhW
	a.clockColW = colW
}

func blitRGBAOver(dst, src *image.RGBA, dx, dy int) {
	sw, sh := src.Bounds().Dx(), src.Bounds().Dy()
	dw, dh := dst.Bounds().Dx(), dst.Bounds().Dy()
	y0 := max(0, -dy)
	y1 := min(sh, dh-dy)
	x0 := max(0, -dx)
	x1 := min(sw, dw-dx)
	for sy := y0; sy < y1; sy++ {
		srow := sy * src.Stride
		drow := (dy + sy) * dst.Stride
		for sx := x0; sx < x1; sx++ {
			sp := srow + sx*4
			sa := uint32(src.Pix[sp+3])
			if sa == 0 {
				continue
			}
			dp := drow + (dx+sx)*4
			if sa >= 253 {
				dst.Pix[dp] = src.Pix[sp]
				dst.Pix[dp+1] = src.Pix[sp+1]
				dst.Pix[dp+2] = src.Pix[sp+2]
				dst.Pix[dp+3] = 255
				continue
			}
			inv := 255 - sa
			r := uint32(src.Pix[sp])*sa + uint32(dst.Pix[dp])*inv
			g := uint32(src.Pix[sp+1])*sa + uint32(dst.Pix[dp+1])*inv
			b := uint32(src.Pix[sp+2])*sa + uint32(dst.Pix[dp+2])*inv
			dst.Pix[dp] = uint8((r + 1 + (r >> 8)) >> 8)
			dst.Pix[dp+1] = uint8((g + 1 + (g >> 8)) >> 8)
			dst.Pix[dp+2] = uint8((b + 1 + (b >> 8)) >> 8)
			dst.Pix[dp+3] = 255
		}
	}
}

func (a *App) ensureHUDStaticBg(alertMode int) {
	if a.hudStaticBg != nil && a.hudStaticKey == alertMode {
		return
	}
	w, h := a.fb.Width, a.fb.Height
	bg := image.NewRGBA(image.Rect(0, 0, w, h))
	copy(bg.Pix, a.bg.pix)

	// Static status header left + hairline
	DrawMiniHexIcon(bg, 42, 31, 1.15)
	DrawText(bg, 64, 38, "PORTIX", 18, true, color.RGBA{226, 232, 240, 255})
	FillRoundRect(bg, 0, 58, w, 1, 0, color.RGBA{255, 255, 255, 13})

	yOff := 278
	if alertMode != 0 {
		DrawGlassCard(bg, 32, yOff, w-64, 58, 18, ogErrFill, ogErrBd)
		yOff += 74
	}

	// CPU & RAM card shells + static labels
	pairW := (w - 82) / 2
	pairH := 204
	DrawGlassCard(bg, 32, yOff, pairW, pairH, 28, ogCardFill, ogCardBorder)
	DrawText(bg, 58, yOff+42, "CPU", 16, true, ColMuted)

	rx := 32 + pairW + 18
	DrawGlassCard(bg, rx, yOff, pairW, pairH, 28, ogCardFill, ogCardBorder)
	DrawText(bg, rx+26, yOff+42, "RAM", 16, true, ColMuted)

	// ZRAM | STORAGE strip
	sy := yOff + pairH + 20
	DrawGlassCard(bg, 32, sy, w-64, 112, 26, ogCardFill, ogCardBorder)
	DrawText(bg, 58, sy+38, "ZRAM SWAP", 15, true, ColMuted)
	FillRoundRect(bg, w/2, sy+22, 1, 68, 0, ogDivider)
	DrawText(bg, w/2+24, sy+38, "STORAGE", 15, true, ColMuted)

	// Gateway Topology card shell + static labels + dividers
	gy := sy + 132
	gh := 248
	DrawGlassCard(bg, 32, gy, w-64, gh, 28, ogAccentFill, ogAccentBd)
	DrawText(bg, 58, gy+42, "WAN", 15, true, ColMuted)
	DrawText(bg, w-86, gy+42, "J5", 15, true, bootCyan)
	rowLabels := []string{"Panel", "SSH", "LAN / USB"}
	for i, lbl := range rowLabels {
		ry := gy + 104 + i*52
		DrawText(bg, 58, ry, lbl, 18, false, ColMuted)
		if i < len(rowLabels)-1 {
			FillRoundRect(bg, 58, ry+18, w-116, 1, 0, ogDivider)
		}
	}

	// 3-chip footer shells + static labels
	fy := gy + gh + 20
	if fy+90 < h-136 {
		cw := (w - 88) / 3
		DrawGlassCard(bg, 32, fy, cw, 88, 22, ogCardFill, ogCardBorder)
		DrawTextCenter(bg, 32+cw/2, fy+66, "PHP 8.3", 14, true, ColDim)
		DrawGlassCard(bg, 32+cw+12, fy, cw, 88, 22, ogCardFill, ogCardBorder)
		DrawTextCenter(bg, 32+cw+12+cw/2, fy+66, "DOCKER", 14, true, ColDim)
		slX := 32 + 2*(cw+12)
		DrawGlassCard(bg, slX, fy, cw, 88, 22, ogCardFill, ogCardBorder)
		DrawTextCenter(bg, slX+cw/2, fy+38, "Sleep", 22, true, ColText)
	}

	a.hudStaticBg = bg
	a.hudStaticKey = alertMode
}

var (
	ogCardFill   = color.RGBA{12, 18, 30, 192}
	ogCardBorder = color.RGBA{255, 255, 255, 18}
	ogAccentFill = color.RGBA{11, 20, 36, 224}
	ogAccentBd   = color.RGBA{56, 189, 248, 62}
	ogErrFill    = color.RGBA{42, 12, 22, 214}
	ogErrBd      = color.RGBA{244, 63, 94, 108}
	ogTrack      = color.RGBA{255, 255, 255, 20}
	ogDivider    = color.RGBA{255, 255, 255, 15}
)

func (a *App) drawNavBar() {
	c := a.fb.Canvas
	navH := 104
	navW := a.fb.Width - 48
	ny := a.fb.Height - navH - 20
	a.ensureNavStaticBar()
	for y := 0; y < navH; y++ {
		dstOff := (ny+y)*c.Stride + 24*4
		srcOff := y * a.navStaticBar.Stride
		copy(c.Pix[dstOff:dstOff+navW*4], a.navStaticBar.Pix[srcOff:srcOff+navW*4])
	}

	tabs := []struct {
		key, label string
		page       Page
	}{
		{"hud", "HUD", PageHUD},
		{"services", "Services", PageServices},
		{"logs", "Logs", PageLogs},
		{"system", "System", PageSystem},
	}
	innerX := 36
	tw := float64(a.fb.Width-72) / float64(len(tabs))

	// Sliding active cyan pill indicator with glowing top hairline
	sx := innerX + int(math.Round(a.navPos*tw)) + 4
	sw := int(tw) - 8
	DrawGlassCard(c, sx, ny+12, sw, navH-24, 24, color.RGBA{34, 211, 238, 34}, color.RGBA{34, 211, 238, 80})
	FillRoundRect(c, sx+sw/2-28, ny+11, 56, 4, 2, bootCyan)

	for i, t := range tabs {
		tx := innerX + int(float64(i)*tw)
		r := Rect{X: tx, Y: ny + 6, W: int(tw), H: navH - 12}
		act := a.page == t.page
		col := color.RGBA{100, 116, 139, 255}
		if act {
			col = bootCyan
		}
		DrawNavIcon(c, t.key, float64(tx)+tw/2, float64(ny+40), col)
		DrawTextCenter(c, tx+int(tw)/2, ny+78, t.label, 17, act, col)

		target := t.page
		a.addHit(r, func() {
			a.mu.Lock()
			changed := a.page != target
			a.page = target
			a.dirty = true
			src := a.logSource
			hasLogs := len(a.logWrapped) > 0
			a.mu.Unlock()
			a.kickRender()
			if target == PageLogs && (changed || !hasLogs) {
				a.loadLogsAsync(src, !hasLogs)
			} else if target == PageServices {
				a.mu.Lock()
				prev := a.info
				a.mu.Unlock()
				go func() {
					info := RefreshSlowSysInfo(prev)
					a.mu.Lock()
					a.info = info
					a.dirty = true
					a.mu.Unlock()
					a.kickRender()
				}()
			}
		})
	}
}

func (a *App) drawHUD() {
	c := a.fb.Canvas
	si := a.info
	elapsed := time.Since(a.startEpoch).Seconds()
	now := time.Now()

	alertMode := 0
	if !si.SvcAppsTunnel || !si.SvcPanelTunnel {
		alertMode = 1
	} else if si.TempC >= 46 {
		alertMode = 2
	}
	a.ensureHUDStaticBg(alertMode)
	copy(c.Pix, a.hudStaticBg.Pix)

	// === HERO ROW: Cached 86px Clock + Pulsing Colon + Health Dual-Arc Ring ===
	hh := now.Format("15")
	mm := now.Format("04")
	a.ensureClockSprite(hh, mm)
	blitRGBAOver(c, a.clockImg, 36, 76)
	colonA := uint8(75 + 180*(0.5+0.5*math.Sin(elapsed*3.1)))
	DrawText(c, 36+a.clockHHW+4, 156, ":", 78, false, color.RGBA{34, 211, 238, colonA})

	dateStr := strings.ToUpper(now.Format("Mon 02 Jan")) + " · IST"
	DrawText(c, 38, 198, dateStr+"  /  "+si.Uptime, 18, false, ColMuted)

	tLbl, tCol, tBg, tBd := "NORMAL", bootEmerald, color.RGBA{16, 185, 129, 28}, color.RGBA{52, 211, 153, 88}
	if si.TempC >= 46 {
		tLbl, tCol, tBg, tBd = "PAUSED", ColRose, color.RGBA{244, 63, 94, 38}, color.RGBA{244, 63, 94, 125}
	} else if si.TempC >= 43 {
		tLbl, tCol, tBg, tBd = "WARM", ColAmber, color.RGBA{245, 158, 11, 34}, color.RGBA{245, 158, 11, 110}
	}
	tPillW := DrawPill(c, 36, 214, fmt.Sprintf("%s · %.1f°C", tLbl, si.TempC), 16, tCol, tBg, tBd)

	// Live adaptive power-mode pill (reads /run/portixos-power-state, tappable for live details)
	if si.PowerMode != "" {
		pLbl, pCol, pBg, pBd := "BAL", bootCyan, color.RGBA{34, 211, 238, 28}, color.RGBA{34, 211, 238, 80}
		switch si.PowerMode {
		case "TURBO":
			pLbl, pCol, pBg, pBd = "TURBO", ColAmber, color.RGBA{245, 158, 11, 40}, color.RGBA{245, 158, 11, 120}
		case "ECO":
			pLbl, pCol, pBg, pBd = "ECO", ColMuted, color.RGBA{148, 163, 184, 24}, color.RGBA{148, 163, 184, 68}
		case "THROTTLE":
			pLbl, pCol, pBg, pBd = "SAFE", ColRose, color.RGBA{244, 63, 94, 38}, color.RGBA{244, 63, 94, 120}
		case "CRITICAL":
			pLbl, pCol, pBg, pBd = "CRIT", ColRose, color.RGBA{244, 63, 94, 48}, color.RGBA{244, 63, 94, 145}
		}
		px := 36 + tPillW + 10
		pText := pLbl
		if si.PowerFreqMHz > 0 {
			if si.PowerFreqMHz >= 1000 {
				pText = fmt.Sprintf("%s · %.2fG", pLbl, float64(si.PowerFreqMHz)/1000.0)
			} else {
				pText = fmt.Sprintf("%s · %dM", pLbl, si.PowerFreqMHz)
			}
		}
		pW := DrawPill(c, px, 214, pText, 16, pCol, pBg, pBd)
		infoSnap := si
		a.addHit(Rect{px, 206, pW, 48}, func() {
			bcLine := "N/A"
			if infoSnap.BCMode != "" {
				holdTxt := "OFF"
				if infoSnap.BCSlate {
					holdTxt = "PAUSED"
				}
				bcLine = fmt.Sprintf("%s · %s (Hold: %s)", strings.ToUpper(infoSnap.BCMode), strings.ToUpper(infoSnap.BCEff), holdTxt)
			}
			body := fmt.Sprintf("Mode: %s\nCPU Clock: %d MHz  ·  MIF Bus: %d MHz\nBattery: %.1f°C (%d%%)  ·  SoC: %.1f°C\nBattery Care: %s",
				infoSnap.PowerMode, infoSnap.PowerFreqMHz, infoSnap.PowerMifMHz, infoSnap.TempC, infoSnap.BatPct, infoSnap.SoCTempC, bcLine)
			a.showModal("Adaptive Power & Thermals", body, []modalAction{{label: "Close", primary: true, fn: func() {}}})
		})
	}

	// Dual-Arc Breathing Health Ring (tappable -> Services tab)
	allOk := si.ActiveCount == si.TotalSvcs && si.TotalSvcs > 0
	ringCol := bootEmerald
	glowSp := a.glowEmerald
	ringTag := "HEALTHY"
	if si.TempC >= 46 {
		ringCol, glowSp, ringTag = ColRose, a.glowRose, "PAUSED"
	} else if !allOk {
		ringCol, glowSp, ringTag = ColAmber, a.glowAmber, "ALERT"
	}
	hrX, hrY := float64(a.fb.Width-120), 164.0
	breathe := 0.16 + 0.14*(0.5+0.5*math.Sin(elapsed*1.7))
	glowSp.blitAdd(c, int(hrX), int(hrY), breathe)
	// Outer slow-rotating radar dashed arc
	drawDashedArcFast(c, hrX, hrY, 80, 2.2, elapsed*0.42, 0.55, 0.45, color.RGBA{ringCol.R, ringCol.G, ringCol.B, 92})
	DrawRingGauge(c, hrX, hrY, 68, 10, a.dispHealth, ogTrack, ringCol)
	DrawTextCenter(c, int(hrX), int(hrY)+4, fmt.Sprintf("%d/%d", si.ActiveCount, max(1, si.TotalSvcs)), 32, true, color.RGBA{248, 250, 252, 255})
	DrawTextCenter(c, int(hrX), int(hrY)+30, ringTag, 13, true, ringCol)
	a.addHit(Rect{int(hrX) - 86, int(hrY) - 86, 172, 172}, func() {
		a.mu.Lock()
		a.page = PageServices
		a.dirty = true
		a.mu.Unlock()
		a.kickRender()
	})

	// Contextual alert banner dynamic content (shell pre-baked in hudStaticBg)
	yOff := 278
	if alertMode == 1 {
		msg := "Apps Tunnel offline — tap to fix"
		if !si.SvcPanelTunnel {
			msg = "Panel Tunnel offline — tap to fix"
		}
		ar := Rect{32, yOff, a.fb.Width - 64, 58}
		blinkA := uint8(110 + 145*(0.5+0.5*math.Sin(elapsed*4.5)))
		drawDotAA(c, float64(ar.X+26), float64(ar.Y+29), 7, color.RGBA{244, 63, 94, blinkA})
		DrawText(c, ar.X+46, ar.Y+36, msg, 18, true, color.RGBA{254, 205, 211, 255})
		DrawText(c, ar.X+ar.W-76, ar.Y+36, "FIX ›", 18, true, ColRose)
		a.addHit(ar, func() {
			a.mu.Lock()
			a.page = PageServices
			a.dirty = true
			a.mu.Unlock()
			a.kickRender()
		})
		yOff += 74
	} else if alertMode == 2 {
		ar := Rect{32, yOff, a.fb.Width - 64, 58}
		DrawText(c, ar.X+26, ar.Y+36, fmt.Sprintf("Thermal Guard paused Docker (%.1f°C)", si.TempC), 18, true, color.RGBA{254, 205, 211, 255})
		yOff += 74
	}

	// === HERO TELEMETRY PAIR: CPU & RAM (Ring + Rolling Sparkline) ===
	pairW := (a.fb.Width - 82) / 2
	pairH := 204
	cpuCol := bootCyan
	if a.dispCPU >= 75 {
		cpuCol = ColRose
	} else if a.dispCPU >= 55 {
		cpuCol = ColAmber
	}
	cpuClkTxt := "—"
	cpuClkCol := ColCyan
	if si.PowerFreqMHz >= 1000 {
		cpuClkTxt = fmt.Sprintf("%.2f GHz", float64(si.PowerFreqMHz)/1000.0)
	} else if si.PowerFreqMHz > 0 {
		cpuClkTxt = fmt.Sprintf("%d MHz", si.PowerFreqMHz)
	}
	if si.PowerFreqMHz >= 1430 {
		cpuClkCol = ColAmber
	}
	DrawText(c, 58+44, yOff+42, "· "+cpuClkTxt, 15, true, cpuClkCol)
	DrawText(c, 58, yOff+72, "Load "+firstNonEmpty(si.LoadAvg, "—"), 17, false, ColDim)
	DrawRingGauge(c, float64(32+pairW-58), float64(yOff+56), 34, 7.5, a.dispCPU/100.0, ogTrack, cpuCol)
	DrawTextCenter(c, 32+pairW-58, yOff+62, fmt.Sprintf("%.0f%%", a.dispCPU), 18, true, ColText)
	DrawSparkline(c, 56, yOff+110, pairW-48, 70, a.cpuHist, cpuCol)

	ramCol := ColCyan
	if a.dispRAM >= 80 {
		ramCol = ColRose
	} else if a.dispRAM >= 65 {
		ramCol = ColAmber
	}
	rx := 32 + pairW + 18
	ramClkTxt := "—"
	ramClkCol := ColCyan
	if si.PowerMifMHz > 0 {
		ramClkTxt = fmt.Sprintf("%d MHz", si.PowerMifMHz)
	}
	if si.PowerMifMHz >= 666 {
		ramClkCol = bootEmerald
	}
	DrawText(c, rx+26+46, yOff+42, "· "+ramClkTxt, 15, true, ramClkCol)
	DrawText(c, rx+26, yOff+72, fmt.Sprintf("%d/%dM", si.MemUsedMB, si.MemTotalMB), 17, false, ColDim)
	DrawRingGauge(c, float64(rx+pairW-58), float64(yOff+56), 34, 7.5, a.dispRAM/100.0, ogTrack, ramCol)
	DrawTextCenter(c, rx+pairW-58, yOff+62, fmt.Sprintf("%.0f%%", a.dispRAM), 18, true, ColText)
	DrawSparkline(c, rx+24, yOff+110, pairW-48, 70, a.ramHist, ramCol)

	// === UNIFIED DUAL-METRIC STRIP: ZRAM | STORAGE ===
	sy := yOff + pairH + 20
	halfInner := (a.fb.Width - 112) / 2
	// ZRAM dynamic values
	zStr := fmt.Sprintf("%.0f%%", a.dispZRAM)
	DrawText(c, 58+halfInner-MeasureText(zStr, 16, true)-14, sy+38, zStr, 16, true, bootEmerald)
	DrawProgressBar(c, 58, sy+52, halfInner-14, 10, a.dispZRAM/100.0, bootEmerald)
	DrawText(c, 58, sy+88, fmt.Sprintf("%d MB · LZO active", si.SwapUsedMB), 16, false, ColDim)

	// STORAGE dynamic values (tappable -> Safe Disk Clean confirmation)
	dkCol := bootEmerald
	if a.dispDisk >= 85 {
		dkCol = ColRose
	} else if a.dispDisk >= 65 {
		dkCol = ColAmber
	}
	sx2 := a.fb.Width/2 + 24
	dStr := fmt.Sprintf("%.0f%%", a.dispDisk)
	DrawText(c, a.fb.Width-58-MeasureText(dStr, 16, true), sy+38, dStr, 16, true, dkCol)
	DrawProgressBar(c, sx2, sy+52, a.fb.Width-58-sx2, 10, a.dispDisk/100.0, dkCol)
	DrawText(c, sx2, sy+88, fmt.Sprintf("%.1fG free · Clean ›", math.Max(0, si.DiskTotGB-si.DiskUsedGB)), 16, false, dkCol)
	a.addHit(Rect{a.fb.Width / 2, sy, a.fb.Width/2 - 32, 112}, func() {
		a.showConfirm("Safe Disk Cleanup", "Clears /var/cache/apk/* and /tmp files older than 24h.\nDocker volumes, databases & configs stay untouched.", "Clean Now", false, func() {
			_, msg := QuickCleanSafe()
			a.mu.Lock()
			a.info = ReadFastSysInfo(a.info)
			a.setToastLocked(msg, false)
			a.dirty = true
			a.mu.Unlock()
			a.kickRender()
		})
	})

	// === GATEWAY TOPOLOGY CARD (animated WAN -> CF TUNNEL -> J5 flow!) ===
	gy := sy + 132
	gh := 248

	tunnelOk := si.SvcPanelTunnel && si.SvcAppsTunnel
	flowCol := bootCyan
	pillFg, pillBg, pillBd := bootEmerald, color.RGBA{16, 185, 129, 32}, color.RGBA{52, 211, 153, 88}
	if !tunnelOk {
		flowCol = ColRose
		pillFg, pillBg, pillBd = color.RGBA{253, 164, 175, 255}, color.RGBA{244, 63, 94, 42}, color.RGBA{244, 63, 94, 120}
	}

	pillW := DrawPill(c, a.fb.Width/2-74, gy+19, "● CF TUNNEL", 14, pillFg, pillBg, pillBd)

	// Rails + traveling data pulse dots
	railY := gy + 36
	r1x0, r1x1 := 112, a.fb.Width/2-88
	r2x0, r2x1 := a.fb.Width/2-74+pillW+14, a.fb.Width-102
	FillRoundRect(c, r1x0, railY, max(10, r1x1-r1x0), 2, 1, color.RGBA{255, 255, 255, 32})
	FillRoundRect(c, r2x0, railY, max(10, r2x1-r2x0), 2, 1, color.RGBA{255, 255, 255, 32})
	p1 := math.Mod(elapsed*0.52, 1.0)
	p2 := math.Mod(elapsed*0.52+0.5, 1.0)
	dotX1 := float64(r1x0) + float64(r1x1-r1x0)*p1
	dotX2 := float64(r1x0) + float64(r1x1-r1x0)*p2
	dotX3 := float64(r2x0) + float64(r2x1-r2x0)*p1
	a.glowCyan.blitAdd(c, int(dotX1), railY+1, 0.25)
	drawDotAA(c, dotX1, float64(railY+1), 5.0, flowCol)
	drawDotAA(c, dotX2, float64(railY+1), 3.6, color.RGBA{flowCol.R, flowCol.G, flowCol.B, 175})
	drawDotAA(c, dotX3, float64(railY+1), 5.0, flowCol)

	// Endpoint dynamic values (measure AFTER truncation so right-alignment never clips)
	panelVal := firstNonEmpty(si.PanelDomain, "local :8443")
	sshVal := firstNonEmpty(si.SSHDomain, si.WifiIP, "172.16.42.1") + fmt.Sprintf("  · f2b %d", si.F2BBanned)
	lanVal := fmt.Sprintf("%s  |  %s", firstNonEmpty(si.WifiIP, "no Wi-Fi"), firstNonEmpty(si.USBIP, "no USB"))
	rows := []struct {
		val string
		col color.RGBA
	}{
		{panelVal, ColCyan},
		{sshVal, ColText},
		{lanVal, ColMuted},
	}
	for i, rw := range rows {
		ry := gy + 104 + i*52
		disp := truncateText(rw.val, 440, 18, i == 0)
		vw := MeasureText(disp, 18, i == 0)
		DrawText(c, a.fb.Width-58-vw, ry, disp, 18, i == 0, rw.col)
	}

	// === 3-CHIP FOOTER SNAPSHOT / SLEEP ACTION ===
	fy := gy + gh + 20
	if fy+90 < a.fb.Height-136 {
		cw := (a.fb.Width - 88) / 3
		DrawTextCenter(c, 32+cw/2, fy+38, fmt.Sprintf("%d Site%s", si.SitesCount, boolLabel(si.SitesCount == 1, "", "s")), 22, true, ColCyan)
		dLbl := fmt.Sprintf("%d Live", si.ContainersCount)
		dCol := bootEmerald
		if !si.SvcDocker {
			dLbl, dCol = "Paused", ColRose
		}
		DrawTextCenter(c, 32+cw+12+cw/2, fy+38, dLbl, 22, true, dCol)
		slX := 32 + 2*(cw+12)
		autoTxt := "AUTO OFF"
		if a.prefs.AutoSleepSec > 0 {
			autoTxt = fmt.Sprintf("%ds AUTO", a.prefs.AutoSleepSec)
		}
		DrawTextCenter(c, slX+cw/2, fy+66, autoTxt, 14, true, ColDim)
		a.addHit(Rect{slX, fy, cw, 88}, func() {
			a.mu.Lock()
			a.awake = false
			a.fb.Sleep()
			a.mu.Unlock()
		})
	}
}

func (a *App) openServiceModal(title, svcName, logKey string, active bool) {
	st := "stopped / crashed"
	if active {
		st = "running"
	}
	actions := []modalAction{
		{label: "Restart Service", primary: true, fn: func() { a.execService(svcName, "restart", title) }},
	}
	if active {
		actions = append(actions, modalAction{label: "Stop Service", danger: true, fn: func() { a.execService(svcName, "stop", title) }})
	} else {
		actions = append(actions, modalAction{label: "Start Service", fn: func() { a.execService(svcName, "start", title) }})
	}
	if logKey != "" {
		actions = append(actions, modalAction{label: "View Logs", fn: func() {
			a.mu.Lock()
			a.page = PageLogs
			a.dirty = true
			a.mu.Unlock()
			a.loadLogsAsync(logKey, true)
		}})
	}
	actions = append(actions, modalAction{label: "Cancel", fn: func() {}})
	a.showModal(title, "Status: "+st+"\nTap an action below to control this service.", actions)
}

func (a *App) execService(svcName, action, title string) {
	a.setToast(action+"ing "+title+"...", false)
	go func() {
		err := ControlService(svcName, action)
		info := RefreshSlowSysInfo(a.info)
		a.mu.Lock()
		a.info = info
		if err != nil {
			a.setToastLocked(title+": "+truncateText(err.Error(), 320, 16, false), true)
		} else {
			a.setToastLocked(title+" "+action+" OK", false)
		}
		a.dirty = true
		a.mu.Unlock()
	}()
}

func (a *App) drawServicesPage() {
	c := a.fb.Canvas
	si := a.info
	DrawText(c, 36, 114, "Services", 32, true, ColText)
	DrawText(c, 36, 148, "Tap any service to restart, stop or view logs", 18, false, ColMuted)
	pillCol, pillBg := bootEmerald, color.RGBA{16, 185, 129, 32}
	if si.ActiveCount < si.TotalSvcs {
		pillCol, pillBg = ColRose, color.RGBA{244, 63, 94, 38}
	}
	badgeStr := fmt.Sprintf("%d / %d", si.ActiveCount, max(1, si.TotalSvcs))
	DrawPill(c, a.fb.Width-36-MeasureText(badgeStr, 17, true)-24, 90, badgeStr, 17, pillCol, pillBg, color.RGBA{pillCol.R, pillCol.G, pillCol.B, 96})

	svcs := []struct {
		title, sub, svc, logKey string
		ok                      bool
	}{
		{"Portix Panel", ":8443", "portix", "portix", si.SvcPortix},
		{"Docker 27.3", fmt.Sprintf("%d live", si.ContainersCount), "docker", "", si.SvcDocker},
		{"Panel Tunnel", ":20241", "portix-panel-tunnel", "panel", si.SvcPanelTunnel},
		{"Apps Tunnel", ":20242", "portix-apps-tunnel", "apps", si.SvcAppsTunnel},
		{"Nginx 1.26", fmt.Sprintf("%d site", si.SitesCount), "nginx", "nginx", si.SvcNginx},
		{"PHP 8.3 FPM", "61 ext", "php-fpm83", "", si.SvcPHP},
		{"MariaDB 11.4", "loopback", "mariadb", "", si.SvcMariaDB},
		{"SSH / f2b", fmt.Sprintf("%d banned", si.F2BBanned), "sshd", "ssh", si.SvcSSHD},
	}

	cw := (a.fb.Width - 88) / 2
	for i, sv := range svcs {
		col := i % 2
		row := i / 2
		rx := 36 + col*(cw+16)
		ry := 184 + row*140
		fill, bc := ogCardFill, ogCardBorder
		dot, st := bootEmerald, "ACTIVE"
		if !sv.ok {
			fill, bc = ogErrFill, ogErrBd
			dot, st = ColRose, "DOWN"
		}
		r := Rect{rx, ry, cw, 122}
		DrawGlassCard(c, r.X, r.Y, r.W, r.H, 24, fill, bc)
		drawDotAA(c, float64(r.X+28), float64(r.Y+30), 7.5, dot)
		DrawText(c, r.X+r.W-26-MeasureText(st, 14, true), r.Y+36, st, 14, true, dot)
		DrawText(c, r.X+24, r.Y+74, sv.title, 22, true, ColText)
		DrawText(c, r.X+24, r.Y+104, sv.sub, 16, false, ColDim)
		DrawText(c, r.X+r.W-34, r.Y+104, "›", 24, false, ColDim)

		t, s, lk, ok := sv.title, sv.svc, sv.logKey, sv.ok
		a.addHit(r, func() { a.openServiceModal(t, s, lk, ok) })
	}

	stackBtn := Rect{X: 36, Y: 766, W: a.fb.Width - 72, H: 78}
	FillRoundRect(c, stackBtn.X, stackBtn.Y, stackBtn.W, stackBtn.H, 22, bootCyan)
	DrawTextCenter(c, stackBtn.X+stackBtn.W/2, stackBtn.Y+48, "Install / Repair Server Stack  →", 21, true, color.RGBA{5, 7, 12, 255})
	a.addHit(stackBtn, func() {
		a.mu.Lock()
		a.prevPage = PageServices
		a.wizardMode = false
		a.stackMsg = ""
		a.page = PageStack
		a.mu.Unlock()
		go func() {
			info := RefreshSlowSysInfo(a.info)
			a.mu.Lock()
			a.info = info
			a.dirty = true
			a.mu.Unlock()
		}()
	})

	f2bBtn := Rect{X: 36, Y: 862, W: a.fb.Width - 72, H: 68}
	DrawGlassCard(c, f2bBtn.X, f2bBtn.Y, f2bBtn.W, f2bBtn.H, 20, ogCardFill, ogCardBorder)
	DrawTextCenter(c, f2bBtn.X+f2bBtn.W/2, f2bBtn.Y+42, "fail2ban Firewall  ·  "+boolLabel(si.SvcFail2ban, fmt.Sprintf("Active (%d banned)", si.F2BBanned), "Stopped"), 19, false, ColText)
	a.addHit(f2bBtn, func() { a.openServiceModal("fail2ban", "fail2ban", "ssh", si.SvcFail2ban) })
}

func (a *App) drawLogsPage() {
	c := a.fb.Canvas
	DrawText(c, 36, 114, "Live Logs", 32, true, ColText)

	refBtn := Rect{X: a.fb.Width - 170, Y: 82, W: 134, H: 48}
	DrawGlassCard(c, refBtn.X, refBtn.Y, refBtn.W, refBtn.H, 16, ogCardFill, ogCardBorder)
	refLbl := "Refresh"
	if a.logLoading {
		refLbl = "Loading..."
	}
	DrawTextCenter(c, refBtn.X+refBtn.W/2, refBtn.Y+31, refLbl, 18, true, ColText)
	curSrc := a.logSource
	a.addHit(refBtn, func() {
		a.loadLogsAsync(curSrc, false)
	})

	sources := []struct{ key, label string }{
		{"portix", "Panel"}, {"apps", "Apps Tun"}, {"panel", "Panel Tun"},
		{"nginx", "Nginx"}, {"ssh", "SSH"}, {"thermal", "Thermal"},
	}
	sx, sy := 32, 148
	w := (a.fb.Width - 88) / 3
	for i, s := range sources {
		if i == 3 {
			sx = 32
			sy += 56
		}
		act := a.logSource == s.key
		fill, bd, fg := ogCardFill, ogCardBorder, ColMuted
		if act {
			fill, bd, fg = ogAccentFill, ogAccentBd, bootCyan
		}
		r := Rect{sx, sy, w, 46}
		DrawGlassCard(c, r.X, r.Y, r.W, r.H, 15, fill, bd)
		DrawTextCenter(c, r.X+r.W/2, r.Y+30, s.label, 17, act, fg)
		key := s.key
		a.addHit(r, func() {
			a.loadLogsAsync(key, key != a.logSource)
		})
		sx += w + 12
	}

	ly := 274
	lh := a.fb.Height - ly - 148
	DrawGlassCard(c, 28, ly, a.fb.Width-56, lh, 24, color.RGBA{3, 5, 10, 255}, ogCardBorder)
	ty := ly + 34
	maxY := ly + lh - 22
	for _, wl := range a.logWrapped {
		if ty > maxY {
			break
		}
		DrawText(c, 48, ty, wl.text, 14, false, wl.col)
		ty += 22
		if wl.divider {
			FillRoundRect(c, 48, ty-2, a.fb.Width-96, 1, 0, color.RGBA{255, 255, 255, 10})
			ty += 8
		}
	}
}

func (a *App) drawSystemPage() {
	c := a.fb.Canvas
	DrawText(c, 36, 114, "System", 32, true, ColText)
	DrawText(c, 36, 148, "Display, utilities, recovery & boot preview", 18, false, ColMuted)

	// Brightness & Auto-Sleep card
	DrawGlassCard(c, 32, 178, a.fb.Width-64, 190, 26, ogCardFill, ogCardBorder)
	bpct := a.fb.Brightness() * 100 / 255
	DrawText(c, 58, 220, fmt.Sprintf("Brightness  ·  %d%%", bpct), 20, true, ColText)
	minusB := Rect{X: a.fb.Width - 196, Y: 194, W: 64, H: 48}
	plusB := Rect{X: a.fb.Width - 122, Y: 194, W: 64, H: 48}
	DrawGlassCard(c, minusB.X, minusB.Y, minusB.W, minusB.H, 14, color.RGBA{255, 255, 255, 14}, ogCardBorder)
	DrawTextCenter(c, minusB.X+minusB.W/2, minusB.Y+33, "−", 26, true, ColText)
	DrawGlassCard(c, plusB.X, plusB.Y, plusB.W, plusB.H, 14, color.RGBA{255, 255, 255, 14}, ogCardBorder)
	DrawTextCenter(c, plusB.X+plusB.W/2, plusB.Y+33, "+", 24, true, ColText)
	a.addHit(minusB, func() {
		a.mu.Lock()
		a.adjustBrightness(-28)
		a.mu.Unlock()
	})
	a.addHit(plusB, func() {
		a.mu.Lock()
		a.adjustBrightness(28)
		a.mu.Unlock()
	})
	drawGradProgressBar(c, 58, 256, a.fb.Width-116, 10, float64(bpct)/100.0, false)

	opts := []struct {
		sec int
		lbl string
	}{{30, "30s"}, {45, "45s"}, {120, "2m"}, {0, "Never"}}
	ox := 58
	ow := (a.fb.Width - 152) / 4
	for _, o := range opts {
		r := Rect{ox, 294, ow, 52}
		act := a.prefs.AutoSleepSec == o.sec
		fill, bd, fg := color.RGBA{255, 255, 255, 10}, ogCardBorder, ColMuted
		if act {
			fill, bd, fg = ogAccentFill, ogAccentBd, bootCyan
		}
		DrawGlassCard(c, r.X, r.Y, r.W, r.H, 14, fill, bd)
		DrawTextCenter(c, r.X+r.W/2, r.Y+33, o.lbl, 18, act, fg)
		sec := o.sec
		a.addHit(r, func() {
			a.mu.Lock()
			a.prefs.AutoSleepSec = sec
			SaveUIPrefs(a.prefs)
			a.setToastLocked("Auto-sleep: "+o.lbl, false)
			a.mu.Unlock()
		})
		ox += ow + 12
	}

	// Tools 2×2 grid
	cw := (a.fb.Width - 82) / 2
	tools := []struct {
		title, sub string
		subCol     color.RGBA
		fn         func()
	}{
		{"Wi-Fi Manager", firstNonEmpty(a.info.WifiSSID, "Not connected"), ColDim, func() {
			a.mu.Lock()
			a.prevPage = PageSystem
			a.wizardMode = false
			a.page = PageWifiList
			a.mu.Unlock()
			a.triggerWifiScan()
		}},
		{"Net Diagnostics", boolLabel(a.diagBusy, "Running...", "Ping · DNS · Tunnel"), ColDim, func() {
			a.mu.Lock()
			if a.diagBusy {
				a.mu.Unlock()
				return
			}
			a.diagBusy = true
			a.setToastLocked("Running network test...", false)
			a.mu.Unlock()
			go func() {
				rows := RunNetDiagnostics()
				a.mu.Lock()
				a.diagRows = rows
				a.diagBusy = false
				a.dirty = true
				a.mu.Unlock()
				lines := ""
				for _, rw := range rows {
					mark := "✗ "
					if rw.OK {
						mark = "✓ "
					}
					lines += mark + rw.Label + ": " + rw.Status + "\n"
				}
				a.showModal("Network Diagnostics", lines, []modalAction{{label: "Close", primary: true, fn: func() {}}})
			}()
		}},
		{"Safe Disk Clean", fmt.Sprintf("%.1fG free", math.Max(0, a.info.DiskTotGB-a.info.DiskUsedGB)), ColAmber, func() {
			a.showConfirm("Safe Disk Cleanup", "Clears /var/cache/apk/* and /tmp files older than 24h.\nDocker volumes, DBs & configs stay untouched.", "Clean Now", false, func() {
				_, msg := QuickCleanSafe()
				a.mu.Lock()
				a.info = ReadFastSysInfo(a.info)
				a.setToastLocked(msg, false)
				a.dirty = true
				a.mu.Unlock()
			})
		}},
		{"Root Password", boolLabel(a.info.PassChanged, "Custom (set)", "ED25519 active"), bootEmerald, func() {
			a.showConfirm("Rotate Root Password?", "Generates a random 12-char password and updates /etc/shadow immediately.", "Generate New", true, func() {
				pw := GenerateStrongPassword(12)
				if err := SetRootPassword(pw); err == nil {
					a.newRootPass = pw
					a.info.PassChanged = true
					a.showModal("New Root Password", "Write this down now:\n"+pw+"\n\nDisable password login in Panel → Tunnels → SSH.", []modalAction{{label: "I Saved It", primary: true, fn: func() {}}})
				} else {
					a.setToast("Error: "+err.Error(), true)
				}
			})
		}},
	}
	for i, t := range tools {
		rx := 32 + (i%2)*(cw+18)
		ry := 390 + (i/2)*118
		r := Rect{rx, ry, cw, 102}
		DrawGlassCard(c, r.X, r.Y, r.W, r.H, 22, ogCardFill, ogCardBorder)
		DrawText(c, r.X+24, r.Y+44, t.title, 21, true, ColText)
		DrawText(c, r.X+24, r.Y+76, truncateText(t.sub, r.W-36, 16, false), 16, false, t.subCol)
		a.addHit(r, t.fn)
	}

	// Guarded Power & Recovery card
	DrawGlassCard(c, 32, 636, a.fb.Width-64, 240, 26, ogErrFill, ogErrBd)
	DrawText(c, 58, 676, "POWER & RECOVERY", 14, true, color.RGBA{253, 164, 175, 255})

	rebBtn := Rect{X: 58, Y: 696, W: (a.fb.Width - 132) / 2, H: 66}
	DrawGlassCard(c, rebBtn.X, rebBtn.Y, rebBtn.W, rebBtn.H, 18, color.RGBA{58, 16, 30, 230}, color.RGBA{244, 63, 94, 110})
	DrawTextCenter(c, rebBtn.X+rebBtn.W/2, rebBtn.Y+42, "Reboot", 20, true, color.RGBA{254, 205, 211, 255})
	a.addHit(rebBtn, func() {
		a.showConfirm("Reboot PortixOS?", "Stops tunnels, Docker & MariaDB cleanly, then restarts (~45s).", "Reboot Now", true, func() {
			go triggerPowerAction("reboot")
		})
	})

	offBtn := Rect{X: 58 + rebBtn.W + 16, Y: 696, W: rebBtn.W, H: 66}
	DrawGlassCard(c, offBtn.X, offBtn.Y, offBtn.W, offBtn.H, 18, color.RGBA{58, 16, 30, 230}, color.RGBA{244, 63, 94, 110})
	DrawTextCenter(c, offBtn.X+offBtn.W/2, offBtn.Y+42, "Power Off", 20, true, color.RGBA{254, 205, 211, 255})
	a.addHit(offBtn, func() {
		a.showConfirm("Power Off Device?", "Flushes all services & databases safely, then powers off.", "Power Off", true, func() {
			go triggerPowerAction("poweroff")
		})
	})

	recBtn := Rect{X: 58, Y: 780, W: a.fb.Width - 116, H: 66}
	DrawGlassCard(c, recBtn.X, recBtn.Y, recBtn.W, recBtn.H, 18, ogCardFill, ogCardBorder)
	DrawTextCenter(c, recBtn.X+recBtn.W/2, recBtn.Y+42, "Boot into TWRP Recovery", 19, true, ColText)
	a.addHit(recBtn, func() {
		a.showConfirm("Boot into TWRP?", "Stops all services cleanly, then boots into recovery.", "Enter TWRP", true, func() {
			go triggerPowerAction("recovery")
		})
	})

	// Setup Wizard + Preview Boot Anim buttons
	halfW := (a.fb.Width - 82) / 2
	wizBtn := Rect{X: 32, Y: 900, W: halfW, H: 66}
	DrawGlassCard(c, wizBtn.X, wizBtn.Y, wizBtn.W, wizBtn.H, 18, ogCardFill, ogCardBorder)
	DrawTextCenter(c, wizBtn.X+wizBtn.W/2, wizBtn.Y+41, "Setup Wizard", 19, true, ColMuted)
	a.addHit(wizBtn, func() {
		a.showConfirm("Replay Setup Wizard?", "Runs onboarding Steps 1–3 again. Does not erase sites, apps, or tunnels.", "Start Wizard", false, func() {
			a.mu.Lock()
			a.wizardMode = true
			a.page = PageWelcome
			a.mu.Unlock()
		})
	})

	animBtn := Rect{X: 32 + halfW + 18, Y: 900, W: halfW, H: 66}
	DrawGlassCard(c, animBtn.X, animBtn.Y, animBtn.W, animBtn.H, 18, ogAccentFill, ogAccentBd)
	DrawTextCenter(c, animBtn.X+animBtn.W/2, animBtn.Y+41, "Preview Boot Anim", 19, true, bootCyan)
	a.addHit(animBtn, func() {
		RunBootAnim(a.fb, true)
		a.mu.Lock()
		a.dirty = true
		a.lastAct = time.Now()
		a.mu.Unlock()
	})

	// Smart Battery Care card
	bcCard := Rect{X: 32, Y: 984, W: a.fb.Width - 64, H: 102}
	DrawGlassCard(c, bcCard.X, bcCard.Y, bcCard.W, bcCard.H, 24, ogAccentFill, ogAccentBd)
	bcMode := strings.ToUpper(firstNonEmpty(a.info.BCMode, "auto"))
	bcEff := strings.ToUpper(firstNonEmpty(a.info.BCEff, "pocket"))
	bcPillLbl := bcMode + " · " + bcEff
	bcPillCol, bcPillBg := bootCyan, color.RGBA{34, 211, 238, 28}
	if a.info.BCSlate {
		bcPillLbl = "SERVER · HOLD"
		bcPillCol, bcPillBg = bootEmerald, color.RGBA{16, 185, 129, 32}
	} else if bcEff == "SERVER" {
		bcPillCol, bcPillBg = bootEmerald, color.RGBA{16, 185, 129, 28}
	}
	DrawText(c, bcCard.X+26, bcCard.Y+42, "Battery Care", 21, true, ColText)
	pw := MeasureText(bcPillLbl, 14, true) + 24
	DrawPill(c, bcCard.X+bcCard.W-26-pw, bcCard.Y+18, bcPillLbl, 14, bcPillCol, bcPillBg, color.RGBA{bcPillCol.R, bcPillCol.G, bcPillCol.B, 96})
	bcSub := fmt.Sprintf("%d%% · %s · Tap to configure ›", a.info.BatPct, fmtDurShort(a.info.BCPlugSecs))
	if !a.info.Plugged {
		bcSub = fmt.Sprintf("%d%% · Unplugged %s · Tap to configure ›", a.info.BatPct, fmtDurShort(a.info.BCUnplugSecs))
	} else if a.info.BCSlate {
		bcSub = fmt.Sprintf("%d%% · Charging paused (Server Care) ›", a.info.BatPct)
	}
	DrawText(c, bcCard.X+26, bcCard.Y+78, truncateText(bcSub, bcCard.W-52, 16, false), 16, false, ColMuted)
	a.addHit(bcCard, func() {
		cfg := LoadBatteryCareConf()
		a.mu.Lock()
		a.bcDraft = cfg
		a.page = PageBatteryCare
		a.dirty = true
		a.mu.Unlock()
		a.kickRender()
	})

	DrawTextCenter(c, a.fb.Width/2, 1106, "Kernel "+a.info.Kernel+"  •  SM-G570F  •  PortixOS 1.0", 15, false, ColDim)
	DrawTextCenter(c, a.fb.Width/2, 1130, "by Muhammed Hashir M  •  hashir.one", 14, false, ColMuted)
}

func fmtDurShort(secs int) string {
	if secs < 60 {
		return fmt.Sprintf("%ds", secs)
	}
	m := secs / 60
	if m < 60 {
		return fmt.Sprintf("%dm", m)
	}
	return fmt.Sprintf("%dh %dm", m/60, m%60)
}

func (a *App) drawBatteryCarePage() {
	c := a.fb.Canvas
	si := a.info
	d := a.bcDraft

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
	DrawText(c, 162, 112, "Battery Care", 30, true, ColText)

	// Live battery & timer telemetry card
	DrawGlassCard(c, 32, 146, a.fb.Width-64, 150, 26, ogAccentFill, ogAccentBd)
	chgState := "Discharging"
	chgCol := ColMuted
	if si.BCSlate {
		chgState, chgCol = "Paused · Server Hold", bootCyan
	} else if si.Plugged && strings.EqualFold(si.BatStatus, "Charging") {
		chgState, chgCol = "Charging", bootEmerald
	} else if si.Plugged {
		chgState, chgCol = "Plugged (Idle)", bootEmerald
	}
	DrawText(c, 58, 192, fmt.Sprintf("%d%%  ·  %.2fV", si.BatPct, si.BatVoltV), 28, true, ColText)
	DrawText(c, 58, 224, chgState+"  ·  "+fmt.Sprintf("%.1f°C", si.TempC), 17, false, chgCol)
	effLbl := "ACTIVE: " + strings.ToUpper(firstNonEmpty(si.BCEff, "pocket"))
	effCol := bootCyan
	if si.BCEff == "server" {
		effCol = bootEmerald
	}
	epW := MeasureText(effLbl, 14, true) + 24
	DrawPill(c, a.fb.Width-58-epW, 168, effLbl, 14, effCol, color.RGBA{effCol.R, effCol.G, effCol.B, 30}, color.RGBA{effCol.R, effCol.G, effCol.B, 96})

	timerStr := fmt.Sprintf("Plugged %s  ·  ≥95%% %s  ·  Unplugged %s",
		fmtDurShort(si.BCPlugSecs), fmtDurShort(si.BCFullSecs), fmtDurShort(si.BCUnplugSecs))
	DrawText(c, 58, 270, truncateText(timerStr, a.fb.Width-116, 16, false), 16, false, ColMuted)

	// Mode selector (3 big touch pills)
	DrawText(c, 36, 332, "OPERATING MODE", 14, true, ColMuted)
	modes := []struct{ id, label string }{
		{"auto", "Smart Auto"},
		{"server", "Server (Cap)"},
		{"pocket", "Pocket (100%)"},
	}
	mw := (a.fb.Width - 88) / 3
	for i, m := range modes {
		r := Rect{X: 32 + i*(mw+12), Y: 348, W: mw, H: 62}
		act := d.Mode == m.id
		fill, bd, fg := ogCardFill, ogCardBorder, ColMuted
		if act {
			fill, bd, fg = color.RGBA{34, 211, 238, 36}, color.RGBA{34, 211, 238, 128}, bootCyan
		}
		DrawGlassCard(c, r.X, r.Y, r.W, r.H, 18, fill, bd)
		DrawTextCenter(c, r.X+r.W/2, r.Y+39, m.label, 18, act, fg)
		mid := m.id
		a.addHit(r, func() {
			a.mu.Lock()
			a.bcDraft.Mode = mid
			a.dirty = true
			a.mu.Unlock()
			a.kickRender()
		})
	}
	modeHint := "Auto switches to Server Mode after long plug-in or full charge, and Pocket Mode after unplugging."
	if d.Mode == "server" {
		modeHint = "Always holds battery inside the Server Charge Band when plugged in (best for 24/7 server use)."
	} else if d.Mode == "pocket" {
		modeHint = "Always charges normally to 100% (best when carrying the phone away from power)."
	}
	for i, wl := range wrapText(modeHint, a.fb.Width-76, 15, false, 2) {
		DrawText(c, 38, 434+i*22, wl, 15, false, ColDim)
	}

	// Smart Auto Rules & Charge Band card
	DrawGlassCard(c, 32, 482, a.fb.Width-64, 412, 26, ogCardFill, ogCardBorder)
	drawOptRow := func(y int, title string, opts []struct {
		lbl string
		val int
	}, cur int, onPick func(int)) {
		DrawText(c, 58, y, title, 18, true, ColText)
		ow := (a.fb.Width - 140) / len(opts)
		for i, o := range opts {
			r := Rect{X: 58 + i*(ow+12), Y: y + 14, W: ow, H: 52}
			act := cur == o.val
			fill, bd, fg := color.RGBA{255, 255, 255, 10}, ogCardBorder, ColMuted
			if act {
				fill, bd, fg = ogAccentFill, ogAccentBd, bootCyan
			}
			DrawGlassCard(c, r.X, r.Y, r.W, r.H, 14, fill, bd)
			DrawTextCenter(c, r.X+r.W/2, r.Y+33, o.lbl, 18, act, fg)
			v := o.val
			a.addHit(r, func() {
				onPick(v)
				a.markDirty()
			})
		}
	}

	drawOptRow(520, "Plugged in → Server Mode", []struct {
		lbl string
		val int
	}{{"2 hours", 2}, {"4 hours", 4}, {"8 hours", 8}}, d.PlugHours, func(v int) {
		a.mu.Lock()
		a.bcDraft.PlugHours = v
		a.mu.Unlock()
	})
	drawOptRow(618, "Full (≥95%) → Server Mode", []struct {
		lbl string
		val int
	}{{"30 min", 30}, {"1 hour", 60}, {"2 hours", 120}}, d.FullMin, func(v int) {
		a.mu.Lock()
		a.bcDraft.FullMin = v
		a.mu.Unlock()
	})
	drawOptRow(716, "Unplugged → Pocket Mode", []struct {
		lbl string
		val int
	}{{"30 min", 30}, {"1 hour", 60}, {"2 hours", 120}}, d.UnplugMin, func(v int) {
		a.mu.Lock()
		a.bcDraft.UnplugMin = v
		a.mu.Unlock()
	})

	// Charge band row
	DrawText(c, 58, 814, "Server Charge Band", 18, true, ColText)
	bands := []struct {
		lbl      string
		min, max int
	}{{"45–60%", 45, 60}, {"50–65%", 50, 65}, {"60–75%", 60, 75}}
	bw := (a.fb.Width - 140) / len(bands)
	for i, b := range bands {
		r := Rect{X: 58 + i*(bw+12), Y: 828, W: bw, H: 52}
		act := d.CapMin == b.min && d.CapMax == b.max
		fill, bd, fg := color.RGBA{255, 255, 255, 10}, ogCardBorder, ColMuted
		if act {
			fill, bd, fg = color.RGBA{16, 185, 129, 34}, color.RGBA{52, 211, 153, 118}, bootEmerald
		}
		DrawGlassCard(c, r.X, r.Y, r.W, r.H, 14, fill, bd)
		DrawTextCenter(c, r.X+r.W/2, r.Y+33, b.lbl, 18, act, fg)
		bmin, bmax := b.min, b.max
		a.addHit(r, func() {
			a.mu.Lock()
			a.bcDraft.CapMin = bmin
			a.bcDraft.CapMax = bmax
			a.dirty = true
			a.mu.Unlock()
			a.kickRender()
		})
	}

	// Save & Apply button
	saveBtn := Rect{X: 32, Y: 916, W: a.fb.Width - 64, H: 74}
	FillRoundRect(c, saveBtn.X, saveBtn.Y, saveBtn.W, saveBtn.H, 22, bootCyan)
	DrawTextCenter(c, saveBtn.X+saveBtn.W/2, saveBtn.Y+45, "Save & Apply Battery Care", 22, true, color.RGBA{5, 7, 12, 255})
	a.addHit(saveBtn, func() {
		a.mu.Lock()
		cfg := a.bcDraft
		a.mu.Unlock()
		if err := SaveBatteryCareConf(cfg); err != nil {
			a.setToast("Save error: "+err.Error(), true)
			return
		}
		a.mu.Lock()
		a.page = PageSystem
		a.setToastLocked("Battery Care saved ("+strings.ToUpper(cfg.Mode)+")", false)
		a.dirty = true
		a.mu.Unlock()
		a.kickRender()
	})

	DrawTextCenter(c, a.fb.Width/2, 1026, "Uses reversible Samsung batt_slate_mode · USB stays online", 15, false, ColDim)
	DrawTextCenter(c, a.fb.Width/2, 1054, "2-min unplug grace avoids resetting timers on cable swaps", 15, false, ColDim)
}

func toLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 32
		}
	}
	return string(b)
}

func containsAny(s string, subs ...string) bool {
	for _, sub := range subs {
		for i := 0; i+len(sub) <= len(s); i++ {
			if s[i:i+len(sub)] == sub {
				return true
			}
		}
	}
	return false
}
