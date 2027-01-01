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
	pairH := 196
	DrawGlassCard(bg, 32, yOff, pairW, pairH, 28, ogCardFill, ogCardBorder)
	DrawText(bg, 58, yOff+40, "CPU", 16, true, ColMuted)

	rx := 32 + pairW + 18
	DrawGlassCard(bg, rx, yOff, pairW, pairH, 28, ogCardFill, ogCardBorder)
	DrawText(bg, rx+26, yOff+40, "RAM", 16, true, ColMuted)

	// ZRAM | INTERNAL strip
	sy := yOff + pairH + 16
	DrawGlassCard(bg, 32, sy, w-64, 102, 24, ogCardFill, ogCardBorder)
	DrawText(bg, 58, sy+34, "ZRAM SWAP", 15, true, ColMuted)
	FillRoundRect(bg, w/2, sy+20, 1, 62, 0, ogDivider)
	DrawText(bg, w/2+24, sy+34, "INTERNAL /", 15, true, ColMuted)

	// Dedicated SD CARD strip shell
	sdy := sy + 118
	DrawGlassCard(bg, 32, sdy, w-64, 84, 22, ogAccentFill, ogAccentBd)
	DrawText(bg, 58, sdy+33, "SD CARD", 15, true, ColMuted)

	// Gateway Topology card shell + static labels + dividers
	gy := sdy + 100
	gh := 236
	DrawGlassCard(bg, 32, gy, w-64, gh, 28, ogAccentFill, ogAccentBd)
	DrawText(bg, 58, gy+40, "WAN", 15, true, ColMuted)
	DrawText(bg, w-86, gy+40, "J5", 15, true, bootCyan)
	rowLabels := []string{"Panel", "SSH", "LAN / USB"}
	for i, lbl := range rowLabels {
		ry := gy + 98 + i*48
		DrawText(bg, 58, ry, lbl, 18, false, ColMuted)
		if i < len(rowLabels)-1 {
			FillRoundRect(bg, 58, ry+17, w-116, 1, 0, ogDivider)
		}
	}

	// 3-chip footer shells + static labels
	fy := gy + gh + 16
	if fy+88 < h-124 {
		cw := (w - 88) / 3
		DrawGlassCard(bg, 32, fy, cw, 88, 22, ogCardFill, ogCardBorder)
		DrawTextCenter(bg, 32+cw/2, fy+66, "PHP FPM", 14, true, ColDim)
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
		act := pageNavIndex(a.page) == i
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

	offline := (si.WifiIP == "" && si.IPv6Global == "") || (si.NetChecked && !si.InternetOK)
	alertMode := 0
	if si.SDDegraded {
		alertMode = 3
	} else if si.TempC >= 46 {
		alertMode = 2
	} else if offline {
		alertMode = 4
	} else if !si.SvcAppsTunnel || !si.SvcPanelTunnel {
		alertMode = 1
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

	tz := firstNonEmpty(now.Format("MST"), "LOCAL")
	dateStr := strings.ToUpper(now.Format("Mon 02 Jan")) + " · " + tz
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
	} else if si.SDDegraded {
		ringCol, glowSp, ringTag = ColRose, a.glowRose, "SD MISS"
	} else if offline {
		ringCol, glowSp, ringTag = ColRose, a.glowRose, "OFFLINE"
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
	a.addHit(Rect{int(hrX) - 76, int(hrY) - 76, 152, 152}, func() {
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
		if !si.SvcPanelTunnel && !si.SvcAppsTunnel {
			msg = "Both Tunnels offline — tap to fix"
		} else if !si.SvcPanelTunnel {
			msg = "Panel Tunnel offline — tap to fix"
		}
		ar := Rect{32, yOff, a.fb.Width - 64, 58}
		blinkA := uint8(110 + 145*(0.5+0.5*math.Sin(elapsed*4.5)))
		drawDotAA(c, float64(ar.X+26), float64(ar.Y+29), 7, color.RGBA{244, 63, 94, blinkA})
		DrawText(c, ar.X+46, ar.Y+36, truncateText(msg, ar.W-134, 18, true), 18, true, color.RGBA{254, 205, 211, 255})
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
		blinkA := uint8(110 + 145*(0.5+0.5*math.Sin(elapsed*4.5)))
		drawDotAA(c, float64(ar.X+26), float64(ar.Y+29), 7, color.RGBA{244, 63, 94, blinkA})
		DrawText(c, ar.X+46, ar.Y+36, truncateText(fmt.Sprintf("Thermal Guard paused Docker (%.1f°C)", si.TempC), ar.W-72, 18, true), 18, true, color.RGBA{254, 205, 211, 255})
		infoSnap := si
		a.addHit(ar, func() {
			a.showModal("Thermal Guard Active", fmt.Sprintf("Battery: %.1f°C (%d%%)\nSoC: %.1f°C\nDocker pauses at 46°C and resumes when cool.", infoSnap.TempC, infoSnap.BatPct, infoSnap.SoCTempC), []modalAction{{label: "Close", primary: true, fn: func() {}}})
		})
		yOff += 74
	} else if alertMode == 3 {
		ar := Rect{32, yOff, a.fb.Width - 64, 58}
		blinkA := uint8(110 + 145*(0.5+0.5*math.Sin(elapsed*4.5)))
		drawDotAA(c, float64(ar.X+26), float64(ar.Y+29), 7, color.RGBA{244, 63, 94, blinkA})
		DrawText(c, ar.X+46, ar.Y+36, "SD data drive missing — tap to fix", 18, true, color.RGBA{254, 205, 211, 255})
		DrawText(c, ar.X+ar.W-76, ar.Y+36, "FIX ›", 18, true, ColRose)
		a.addHit(ar, func() {
			a.openStoragePage()
		})
		yOff += 74
	} else if alertMode == 4 {
		msg := "No internet — check Wi-Fi router"
		if si.WifiIP == "" && si.IPv6Global == "" {
			msg = "Wi-Fi disconnected — tap to connect"
		}
		ar := Rect{32, yOff, a.fb.Width - 64, 58}
		blinkA := uint8(110 + 145*(0.5+0.5*math.Sin(elapsed*4.5)))
		drawDotAA(c, float64(ar.X+26), float64(ar.Y+29), 7, color.RGBA{244, 63, 94, blinkA})
		DrawText(c, ar.X+46, ar.Y+36, truncateText(msg, ar.W-142, 18, true), 18, true, color.RGBA{254, 205, 211, 255})
		DrawText(c, ar.X+ar.W-84, ar.Y+36, "WIFI ›", 18, true, ColRose)
		a.addHit(ar, func() {
			a.mu.Lock()
			a.prevPage = PageHUD
			a.wizardMode = false
			a.page = PageWifiList
			a.dirty = true
			a.mu.Unlock()
			a.triggerWifiScan()
		})
		yOff += 74
	}

	// === HERO TELEMETRY PAIR: CPU & RAM (Ring + Rolling Sparkline) ===
	pairW := (a.fb.Width - 82) / 2
	pairH := 196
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
	cpuClkX := 58 + MeasureText("CPU", 16, true) + 8
	cpuClkBudget := max(24, (32+pairW-96)-cpuClkX)
	DrawText(c, cpuClkX, yOff+40, truncateText("· "+cpuClkTxt, cpuClkBudget, 15, true), 15, true, cpuClkCol)
	DrawText(c, 58, yOff+70, "Load "+firstNonEmpty(si.LoadAvg, "—"), 17, false, ColDim)
	DrawRingGauge(c, float64(32+pairW-58), float64(yOff+54), 34, 7.5, a.dispCPU/100.0, ogTrack, cpuCol)
	DrawTextCenter(c, 32+pairW-58, yOff+60, fmt.Sprintf("%.0f%%", a.dispCPU), 18, true, ColText)
	DrawSparkline(c, 56, yOff+106, pairW-48, 66, a.cpuHist, cpuCol)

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
	ramClkX := rx + 26 + MeasureText("RAM", 16, true) + 8
	ramClkBudget := max(24, (rx+pairW-96)-ramClkX)
	DrawText(c, ramClkX, yOff+40, truncateText("· "+ramClkTxt, ramClkBudget, 15, true), 15, true, ramClkCol)
	DrawText(c, rx+26, yOff+70, fmt.Sprintf("%d/%dM", si.MemUsedMB, si.MemTotalMB), 17, false, ColDim)
	DrawRingGauge(c, float64(rx+pairW-58), float64(yOff+54), 34, 7.5, a.dispRAM/100.0, ogTrack, ramCol)
	DrawTextCenter(c, rx+pairW-58, yOff+60, fmt.Sprintf("%.0f%%", a.dispRAM), 18, true, ColText)
	DrawSparkline(c, rx+24, yOff+106, pairW-48, 66, a.ramHist, ramCol)

	// === UNIFIED DUAL-METRIC STRIP: ZRAM | INTERNAL / ===
	sy := yOff + pairH + 16
	halfInner := (a.fb.Width - 112) / 2
	// ZRAM dynamic values
	zStr := fmt.Sprintf("%.0f%%", a.dispZRAM)
	DrawText(c, 58+halfInner-MeasureText(zStr, 16, true)-14, sy+34, zStr, 16, true, bootEmerald)
	DrawProgressBar(c, 58, sy+48, halfInner-14, 9, a.dispZRAM/100.0, bootEmerald)
	zFoot := fmt.Sprintf("%d/%dM · %s", si.SwapUsedMB, si.SwapTotMB, firstNonEmpty(si.SwapAlgo, "zram"))
	if si.SwapHasFile {
		zFoot += "+file"
	}
	DrawText(c, 58, sy+82, truncateText(zFoot, halfInner-14, 15, false), 15, false, ColDim)

	// INTERNAL / dynamic values (tappable -> Safe Disk Clean confirmation)
	dkCol := bootEmerald
	intFreeGB := math.Max(0, si.DiskTotGB-si.DiskUsedGB)
	if a.dispDisk >= 85 {
		dkCol = ColRose
	} else if a.dispDisk >= 65 {
		dkCol = ColAmber
	}
	sx2 := a.fb.Width/2 + 24
	dStr := fmt.Sprintf("%.0f%%", a.dispDisk)
	DrawText(c, a.fb.Width-58-MeasureText(dStr, 16, true), sy+34, dStr, 16, true, dkCol)
	DrawProgressBar(c, sx2, sy+48, a.fb.Width-58-sx2, 9, a.dispDisk/100.0, dkCol)
	DrawText(c, sx2, sy+82, truncateText(fmt.Sprintf("%.1fG free / %.1fG · Clean ›", intFreeGB, si.DiskTotGB), a.fb.Width-58-sx2, 15, false), 15, false, dkCol)
	a.addHit(Rect{a.fb.Width / 2, sy, a.fb.Width/2 - 32, 102}, func() {
		a.showConfirm("Safe Disk Cleanup", "Clears /var/cache/apk/* and /tmp files older than 24h.\nDocker volumes, DBs & configs stay untouched.", "Clean Now", false, func() {
			_, msg := QuickCleanSafe()
			a.mu.Lock()
			a.info = ReadFastSysInfo(a.info)
			a.setToastLocked(msg, false)
			a.dirty = true
			a.mu.Unlock()
			a.kickRender()
		})
	})

	// === DEDICATED SD CARD STORAGE STRIP (tappable -> PageStorage) ===
	sdy := sy + 118
	sdBadge := "OFF"
	sdCol := ColMuted
	sdBg := color.RGBA{148, 163, 184, 24}
	sdRight := "Not set · Setup ›"
	sdFoot := "Insert microSD card to offload Docker, sites & backups"
	sdBarVal := 0.0
	if si.SDDegraded {
		sdBadge, sdCol, sdBg = "MISSING", ColRose, color.RGBA{244, 63, 94, 42}
		sdRight = "FIX ›"
		sdFoot = "SD data drive unmounted — tap to retry or inspect"
	} else if si.SDMounted && si.SDTotGB > 0 {
		sdFreeGB := math.Max(0, si.SDTotGB-si.SDUsedGB)
		sdBadge = strings.ToUpper(firstNonEmpty(si.SDFSType, "EXT4"))
		sdBarVal = a.dispSD / 100.0
		sdCol, sdBg = bootEmerald, color.RGBA{16, 185, 129, 32}
		if a.dispSD >= 90 {
			sdCol, sdBg = ColRose, color.RGBA{244, 63, 94, 38}
		} else if a.dispSD >= 75 {
			sdCol, sdBg = ColAmber, color.RGBA{245, 158, 11, 34}
		}
		sdRight = fmt.Sprintf("%.0f%%  ·  %.1fG free ›", a.dispSD, sdFreeGB)
		if a.dispSD < 1.0 && si.SDUsedGB > 0 {
			sdRight = fmt.Sprintf("<1%%  ·  %.1fG free ›", sdFreeGB)
		}
		sdFoot = fmt.Sprintf("%.1f / %.1f GB used  ·  %d routed  ·  Tap to manage", si.SDUsedGB, si.SDTotGB, si.SDActiveTargets)
	} else if si.SDRawAvail {
		sdBadge, sdCol, sdBg = "NEW SD", bootCyan, color.RGBA{34, 211, 238, 36}
		sdRight = fmt.Sprintf("%.1fG raw · Setup ›", si.SDRawGB)
		sdFoot = "MicroSD card detected — tap to format or adopt"
	}
	sdPillW := DrawPill(c, 148, sdy+13, sdBadge, 11, sdCol, sdBg, color.RGBA{sdCol.R, sdCol.G, sdCol.B, 96})
	sdMaxW := a.fb.Width - 58 - (148 + sdPillW + 14)
	sdRightDraw := truncateText(sdRight, max(40, sdMaxW), 16, true)
	DrawText(c, a.fb.Width-58-MeasureText(sdRightDraw, 16, true), sdy+33, sdRightDraw, 16, true, sdCol)
	DrawProgressBar(c, 58, sdy+47, a.fb.Width-116, 9, sdBarVal, sdCol)
	DrawText(c, 58, sdy+73, truncateText(sdFoot, a.fb.Width-116, 14, false), 14, false, ColDim)
	a.addHit(Rect{32, sdy, a.fb.Width - 64, 84}, func() {
		a.openStoragePage()
	})

	// === GATEWAY TOPOLOGY CARD (truthful 4-state WAN -> CF TUNNEL -> J5 animation) ===
	gy := sdy + 100
	gh := 236

	tunnelOk := si.SvcPanelTunnel && si.SvcAppsTunnel
	pillTxt := "● CF TUNNEL"
	flowLeft, flowRight := true, true
	leftCol, rightCol := bootCyan, bootCyan
	pillFg, pillBg, pillBd := bootEmerald, color.RGBA{16, 185, 129, 32}, color.RGBA{52, 211, 153, 88}
	flowGlow := a.glowCyan
	if offline {
		pillTxt = "● NO INTERNET"
		if si.WifiIP == "" && si.IPv6Global == "" {
			pillTxt = "● NO WI-FI"
		}
		flowLeft, flowRight = false, false
		leftCol, rightCol = ColRose, ColRose
		pillFg, pillBg, pillBd = color.RGBA{253, 164, 175, 255}, color.RGBA{244, 63, 94, 42}, color.RGBA{244, 63, 94, 120}
		flowGlow = a.glowRose
	} else if !tunnelOk {
		pillTxt = "● TUNNEL OFF"
		flowLeft, flowRight = true, false
		leftCol, rightCol = ColAmber, ColRose
		pillFg, pillBg, pillBd = color.RGBA{253, 224, 71, 255}, color.RGBA{245, 158, 11, 36}, color.RGBA{245, 158, 11, 120}
		flowGlow = a.glowAmber
	} else if si.DirectIPv6Active && si.IPv6Global != "" {
		pillTxt = "● CF + IPv6"
		flowGlow = a.glowEmerald
	}

	pillW := MeasureText(pillTxt, 14, true) + 24
	pillX := a.fb.Width/2 - pillW/2
	DrawPill(c, pillX, gy+17, pillTxt, 14, pillFg, pillBg, pillBd)

	// Rails + traveling data pulse dots (broken dashed rail & zero motion when link is down)
	railY := gy + 34
	r1x0, r1x1 := 112, pillX-14
	r2x0, r2x1 := pillX+pillW+14, a.fb.Width-102
	drawRail := func(x0, x1 int, active bool, col color.RGBA) {
		if x1 <= x0 {
			return
		}
		if active {
			FillRoundRect(c, x0, railY, x1-x0, 2, 1, color.RGBA{255, 255, 255, 36})
		} else {
			for dx := x0; dx < x1; dx += 12 {
				seg := min(6, x1-dx)
				FillRoundRect(c, dx, railY, seg, 2, 1, color.RGBA{col.R, col.G, col.B, 92})
			}
		}
	}
	drawRail(r1x0, r1x1, flowLeft, leftCol)
	drawRail(r2x0, r2x1, flowRight, rightCol)

	p1 := math.Mod(elapsed*0.52, 1.0)
	p2 := math.Mod(elapsed*0.52+0.5, 1.0)
	if flowLeft && r1x1 > r1x0 {
		dx1 := float64(r1x0) + float64(r1x1-r1x0)*p1
		dx2 := float64(r1x0) + float64(r1x1-r1x0)*p2
		flowGlow.blitAdd(c, int(dx1), railY+1, 0.25)
		drawDotAA(c, dx1, float64(railY+1), 5.0, leftCol)
		drawDotAA(c, dx2, float64(railY+1), 3.6, color.RGBA{leftCol.R, leftCol.G, leftCol.B, 175})
	} else if offline {
		blinkA := uint8(95 + 160*(0.5+0.5*math.Sin(elapsed*4.2)))
		a.glowRose.blitAdd(c, r1x0+4, railY+1, 0.22)
		drawDotAA(c, float64(r1x0+4), float64(railY+1), 5.0, color.RGBA{244, 63, 94, blinkA})
	}
	if flowRight && r2x1 > r2x0 {
		dx3 := float64(r2x0) + float64(r2x1-r2x0)*p1
		dx4 := float64(r2x0) + float64(r2x1-r2x0)*p2
		flowGlow.blitAdd(c, int(dx3), railY+1, 0.25)
		drawDotAA(c, dx3, float64(railY+1), 5.0, rightCol)
		drawDotAA(c, dx4, float64(railY+1), 3.6, color.RGBA{rightCol.R, rightCol.G, rightCol.B, 175})
	}

	// Endpoint dynamic values (measure AFTER truncation so right-alignment never clips)
	panelVal := firstNonEmpty(si.PanelDomain, "local :8443")
	f2bTag := "f2b off"
	if si.SvcFail2ban {
		f2bTag = fmt.Sprintf("f2b %d", si.F2BBanned)
	}
	sshVal := firstNonEmpty(si.SSHDomain, si.WifiIP, "172.16.42.1") + "  · " + f2bTag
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
		ry := gy + 98 + i*48
		disp := truncateText(rw.val, 440, 18, i == 0)
		vw := MeasureText(disp, 18, i == 0)
		DrawText(c, a.fb.Width-58-vw, ry, disp, 18, i == 0, rw.col)
	}

	// === 3-CHIP FOOTER SNAPSHOT / SLEEP ACTION ===
	fy := gy + gh + 16
	if fy+88 < a.fb.Height-124 {
		cw := (a.fb.Width - 88) / 3
		sLbl := fmt.Sprintf("%d Site%s", si.SitesCount, boolLabel(si.SitesCount == 1, "", "s"))
		sCol := ColCyan
		if !si.SvcNginx || !si.SvcPHP {
			sLbl, sCol = "Paused", ColRose
		}
		DrawTextCenter(c, 32+cw/2, fy+38, sLbl, 22, true, sCol)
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
	a.mu.Lock()
	prev := a.info
	a.setToastLocked(action+"ing "+title+"...", false)
	a.dirty = true
	a.mu.Unlock()
	a.kickRender()
	go func() {
		err := ControlService(svcName, action)
		info := RefreshSlowSysInfo(prev)
		a.mu.Lock()
		a.info = info
		if err != nil {
			a.setToastLocked(title+": "+truncateText(err.Error(), 320, 16, false), true)
		} else {
			a.setToastLocked(title+" "+action+" OK", false)
		}
		a.dirty = true
		a.mu.Unlock()
		a.kickRender()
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
		{"Docker", fmt.Sprintf("%d live", si.ContainersCount), "docker", "", si.SvcDocker},
		{"Panel Tunnel", "CF · :20241", "portix-panel-tunnel", "panel", si.SvcPanelTunnel},
		{"Apps Tunnel", "CF · :20242", "portix-apps-tunnel", "apps", si.SvcAppsTunnel},
		{"Nginx", fmt.Sprintf("%d site%s", si.SitesCount, boolLabel(si.SitesCount == 1, "", "s")), "nginx", "nginx", si.SvcNginx},
		{firstNonEmpty(si.PHPLabel, "PHP FPM"), firstNonEmpty(si.PHPUnit, "php-fpm83"), firstNonEmpty(si.PHPUnit, "php-fpm83"), "", si.SvcPHP},
		{"MariaDB", ":3306 · Docker+local", "mariadb", "", si.SvcMariaDB},
		{"SSH / f2b", boolLabel(si.SvcFail2ban, fmt.Sprintf("%d banned", si.F2BBanned), "f2b off"), "sshd", "ssh", si.SvcSSHD},
	}

	cw := (a.fb.Width - 88) / 2
	for i, sv := range svcs {
		col := i % 2
		row := i / 2
		rx := 36 + col*(cw+16)
		ry := 196 + row*156
		fill, bc := ogCardFill, ogCardBorder
		dot, st := bootEmerald, "ACTIVE"
		if !sv.ok {
			fill, bc = ogErrFill, ogErrBd
			dot, st = ColRose, "DOWN"
		}
		r := Rect{rx, ry, cw, 136}
		DrawGlassCard(c, r.X, r.Y, r.W, r.H, 24, fill, bc)
		drawDotAA(c, float64(r.X+28), float64(r.Y+32), 7.5, dot)
		DrawText(c, r.X+r.W-26-MeasureText(st, 14, true), r.Y+38, st, 14, true, dot)
		DrawText(c, r.X+24, r.Y+80, sv.title, 22, true, ColText)
		DrawText(c, r.X+24, r.Y+112, sv.sub, 16, false, ColDim)
		DrawText(c, r.X+r.W-34, r.Y+112, "›", 24, false, ColDim)

		t, s, lk, ok := sv.title, sv.svc, sv.logKey, sv.ok
		a.addHit(r, func() { a.openServiceModal(t, s, lk, ok) })
	}

	stackBtn := Rect{X: 36, Y: 846, W: a.fb.Width - 72, H: 82}
	FillRoundRect(c, stackBtn.X, stackBtn.Y, stackBtn.W, stackBtn.H, 22, bootCyan)
	DrawTextCenter(c, stackBtn.X+stackBtn.W/2, stackBtn.Y+48, "Install / Repair Server Stack  →", 21, true, color.RGBA{5, 7, 12, 255})
	a.addHit(stackBtn, func() {
		a.mu.Lock()
		prev := a.info
		a.prevPage = PageServices
		a.wizardMode = false
		a.stackMsg = ""
		a.page = PageStack
		a.dirty = true
		a.mu.Unlock()
		a.kickRender()
		go func() {
			info := RefreshSlowSysInfo(prev)
			a.mu.Lock()
			a.info = info
			a.dirty = true
			a.mu.Unlock()
			a.kickRender()
		}()
	})

	f2bBtn := Rect{X: 36, Y: 950, W: a.fb.Width - 72, H: 74}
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
		{"portix", "Panel"}, {"apps", "Apps"}, {"panel", "Panel Tun"}, {"nginx", "Nginx"},
		{"ssh", "SSH"}, {"thermal", "Power"}, {"ui", "UI"}, {"ota", "OTA"},
	}
	sx, sy := 32, 148
	w := (a.fb.Width - 100) / 4
	for i, s := range sources {
		if i == 4 {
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
		DrawTextCenter(c, r.X+r.W/2, r.Y+30, s.label, 16, act, fg)
		key := s.key
		a.addHit(r, func() {
			a.loadLogsAsync(key, key != a.logSource)
		})
		sx += w + 12
	}

	ly := 274
	lh := a.fb.Height - ly - 172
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
	DrawTextCenter(c, a.fb.Width/2, ly+lh+22, fmt.Sprintf("Showing last %d line(s) · %s", len(a.logWrapped), strings.ToUpper(firstNonEmpty(a.logSource, "portix"))), 13, false, ColDim)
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
		{"Wi-Fi Manager", fmt.Sprintf("%s · %d saved", firstNonEmpty(a.info.WifiSSID, "Offline"), a.info.SavedWifiCount), ColDim, func() {
			saved := LoadSavedWifis(wpaConfPath)
			a.mu.Lock()
			a.prevPage = PageSystem
			a.wizardMode = false
			a.savedWifis = saved
			a.info.SavedWifiCount = len(saved)
			a.page = PageWifiList
			a.mu.Unlock()
			a.triggerWifiScan()
		}},
		{"IPv6 & SIM WAN", boolLabel(a.info.DirectIPv6Active, "Direct IPv6 Active", boolLabel(a.info.IPv6Global != "", "IPv6 Ready · No SIM", "Tunnel · No Modem")), boolLabelCol(a.info.DirectIPv6Active, bootEmerald, ColDim), func() {
			a.openNetworkPage()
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
		{"Root Password", boolLabel(a.info.PassChanged, "Custom (set)", "Default · Tap to rotate"), boolLabelCol(a.info.PassChanged, bootEmerald, ColMuted), func() {
			a.showConfirm("Rotate Root Password?", "Generates a random 12-char password and updates /etc/shadow immediately.", "Generate New", true, func() {
				pw := GenerateStrongPassword(12)
				if err := SetRootPassword(pw); err == nil {
					a.mu.Lock()
					a.newRootPass = pw
					a.info.PassChanged = true
					a.dirty = true
					a.mu.Unlock()
					a.showModal("New Root Password", "Write this down now:\n"+pw+"\n\nDisable password login in Panel → Tunnels → SSH.", []modalAction{{label: "I Saved It", primary: true, fn: func() {}}})
					a.kickRender()
				} else {
					a.setToast("Error: "+err.Error(), true)
					a.kickRender()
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
		a.showConfirm("Power Off Device?", "Flushes all services & databases safely, then powers off. Cold power off needs the hardware power button to turn back on — use Sleep Screen or Reboot otherwise.", "Power Off", true, func() {
			go triggerPowerAction("poweroff")
		})
	})

	sleepBtn := Rect{X: 58, Y: 780, W: rebBtn.W, H: 66}
	DrawGlassCard(c, sleepBtn.X, sleepBtn.Y, sleepBtn.W, sleepBtn.H, 18, ogAccentFill, ogAccentBd)
	DrawTextCenter(c, sleepBtn.X+sleepBtn.W/2, sleepBtn.Y+42, "Sleep Screen", 19, true, bootCyan)
	a.addHit(sleepBtn, func() {
		a.mu.Lock()
		a.awake = false
		a.fb.Sleep()
		a.mu.Unlock()
	})

	recBtn := Rect{X: 58 + rebBtn.W + 16, Y: 780, W: rebBtn.W, H: 66}
	DrawGlassCard(c, recBtn.X, recBtn.Y, recBtn.W, recBtn.H, 18, ogCardFill, ogCardBorder)
	DrawTextCenter(c, recBtn.X+recBtn.W/2, recBtn.Y+42, "Boot to TWRP", 19, true, ColText)
	a.addHit(recBtn, func() {
		a.showConfirm("Boot into TWRP?", "Stops all services cleanly, then boots into recovery (touch-driven; tap Reboot → System to return).", "Enter TWRP", true, func() {
			go triggerPowerAction("recovery")
		})
	})

	// Setup Wizard + Preview Boot Anim + Updates (3-chip row)
	halfW := (a.fb.Width - 82) / 2
	triW := (a.fb.Width - 88) / 3
	wizBtn := Rect{X: 32, Y: 900, W: triW, H: 66}
	DrawGlassCard(c, wizBtn.X, wizBtn.Y, wizBtn.W, wizBtn.H, 18, ogCardFill, ogCardBorder)
	DrawTextCenter(c, wizBtn.X+wizBtn.W/2, wizBtn.Y+41, "Setup Wizard", 17, true, ColMuted)
	a.addHit(wizBtn, func() {
		a.showConfirm("Replay Setup Wizard?", "Runs onboarding Steps 1–3 again. Does not erase sites, apps, or tunnels.", "Start Wizard", false, func() {
			a.mu.Lock()
			a.wizardMode = true
			a.page = PageWelcome
			a.mu.Unlock()
		})
	})

	animBtn := Rect{X: 32 + triW + 12, Y: 900, W: triW, H: 66}
	DrawGlassCard(c, animBtn.X, animBtn.Y, animBtn.W, animBtn.H, 18, ogCardFill, ogCardBorder)
	DrawTextCenter(c, animBtn.X+animBtn.W/2, animBtn.Y+41, "Boot Anim", 17, true, ColText)
	a.addHit(animBtn, func() {
		a.mu.Lock()
		if a.animBusy {
			a.mu.Unlock()
			return
		}
		a.animBusy = true
		a.mu.Unlock()
		go func() {
			RunBootAnim(a.fb, true)
			a.mu.Lock()
			a.animBusy = false
			a.entryFade = 1.0
			a.entryFadeStart = time.Now()
			a.dirty = true
			a.lastAct = time.Now()
			a.mu.Unlock()
			a.kickRender()
		}()
	})

	updBtn := Rect{X: 32 + 2*(triW+12), Y: 900, W: triW, H: 66}
	updFill, updBd, updFg := ogAccentFill, ogAccentBd, bootCyan
	updLbl := "Updates"
	if a.info.OTAAvailable {
		updFill, updBd, updFg = color.RGBA{16, 185, 129, 34}, color.RGBA{52, 211, 153, 128}, bootEmerald
		updLbl = "● Update!"
	}
	DrawGlassCard(c, updBtn.X, updBtn.Y, updBtn.W, updBtn.H, 18, updFill, updBd)
	DrawTextCenter(c, updBtn.X+updBtn.W/2, updBtn.Y+41, updLbl, 17, true, updFg)
	a.addHit(updBtn, func() {
		a.openUpdatesPage()
	})

	// Smart Battery Care + Storage split row (zero vertical shift above nav bar)
	bcCard := Rect{X: 32, Y: 984, W: halfW, H: 102}
	DrawGlassCard(c, bcCard.X, bcCard.Y, bcCard.W, bcCard.H, 24, ogAccentFill, ogAccentBd)
	bcMode := strings.ToUpper(firstNonEmpty(a.info.BCMode, "auto"))
	bcEff := strings.ToUpper(firstNonEmpty(a.info.BCEff, "pocket"))
	bcPillLbl := bcMode
	bcPillCol, bcPillBg := bootCyan, color.RGBA{34, 211, 238, 28}
	if a.info.BCSlate {
		bcPillLbl = "HOLD"
		bcPillCol, bcPillBg = bootEmerald, color.RGBA{16, 185, 129, 32}
	} else if bcEff == "SERVER" {
		bcPillLbl = "SERVER"
		bcPillCol, bcPillBg = bootEmerald, color.RGBA{16, 185, 129, 28}
	}
	DrawText(c, bcCard.X+20, bcCard.Y+44, "Battery Care", 19, true, ColText)
	pw := MeasureText(bcPillLbl, 12, true) + 18
	DrawPill(c, bcCard.X+bcCard.W-18-pw, bcCard.Y+16, bcPillLbl, 12, bcPillCol, bcPillBg, color.RGBA{bcPillCol.R, bcPillCol.G, bcPillCol.B, 96})
	bcSub := fmt.Sprintf("%d%% · %s ›", a.info.BatPct, fmtDurShort(a.info.BCPlugSecs))
	if !a.info.Plugged {
		bcSub = fmt.Sprintf("%d%% · Unplug %s ›", a.info.BatPct, fmtDurShort(a.info.BCUnplugSecs))
	} else if a.info.BCSlate {
		bcSub = fmt.Sprintf("%d%% · Charge paused ›", a.info.BatPct)
	}
	DrawText(c, bcCard.X+20, bcCard.Y+78, truncateText(bcSub, bcCard.W-36, 15, false), 15, false, ColMuted)
	a.addHit(bcCard, func() {
		cfg := LoadBatteryCareConf()
		a.mu.Lock()
		a.bcDraft = cfg
		a.page = PageBatteryCare
		a.dirty = true
		a.mu.Unlock()
		a.kickRender()
	})

	stCard := Rect{X: 32 + halfW + 18, Y: 984, W: halfW, H: 102}
	stFill, stBd := ogAccentFill, ogAccentBd
	stPillLbl, stPillCol, stPillBg := "INT ONLY", ColMuted, color.RGBA{148, 163, 184, 24}
	stSub := fmt.Sprintf("Int %.1fG free ›", math.Max(0, a.info.DiskTotGB-a.info.DiskUsedGB))
	if a.info.SDDegraded {
		stFill, stBd = ogErrFill, ogErrBd
		stPillLbl, stPillCol, stPillBg = "MISSING", ColRose, color.RGBA{244, 63, 94, 42}
		stSub = "SD missing · Fix ›"
	} else if a.info.SDMounted && a.info.SDTotGB > 0 {
		sdFree := math.Max(0, a.info.SDTotGB-a.info.SDUsedGB)
		stPillLbl = fmt.Sprintf("SD %.0fG", sdFree)
		stPillCol, stPillBg = bootEmerald, color.RGBA{16, 185, 129, 32}
		stSub = fmt.Sprintf("%d routed · Configure ›", a.info.SDActiveTargets)
	} else if a.info.SDRawAvail {
		stPillLbl = "NEW SD"
		stPillCol, stPillBg = bootCyan, color.RGBA{34, 211, 238, 36}
		stSub = fmt.Sprintf("%.1fG card detected ›", a.info.SDRawGB)
	}
	DrawGlassCard(c, stCard.X, stCard.Y, stCard.W, stCard.H, 24, stFill, stBd)
	DrawText(c, stCard.X+20, stCard.Y+44, "Storage", 19, true, ColText)
	spw := MeasureText(stPillLbl, 12, true) + 18
	DrawPill(c, stCard.X+stCard.W-18-spw, stCard.Y+16, stPillLbl, 12, stPillCol, stPillBg, color.RGBA{stPillCol.R, stPillCol.G, stPillCol.B, 96})
	DrawText(c, stCard.X+20, stCard.Y+78, truncateText(stSub, stCard.W-36, 15, false), 15, false, ColMuted)
	a.addHit(stCard, func() {
		a.openStoragePage()
	})

	verLine := "PortixOS " + formatVersionWithCodename(a.info.OSVersion, a.info.OSCodename)
	if a.info.OSPrettyName != "" {
		verLine = a.info.OSPrettyName
	}
	DrawTextCenter(c, a.fb.Width/2, 1106, truncateText("Kernel "+a.info.Kernel+"  •  SM-G570F  •  "+verLine, a.fb.Width-48, 14, false), 14, false, ColDim)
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

func (a *App) openNetworkPage() {
	snap := ReadFastNetworkSnapshot()
	a.mu.Lock()
	a.netSnap = snap
	a.netMsg = ""
	a.page = PageNetwork
	a.dirty = true
	a.mu.Unlock()
	a.kickRender()
}

func (a *App) runNetworkAction(action, busyMsg string) {
	a.mu.Lock()
	if a.netBusy {
		a.mu.Unlock()
		return
	}
	a.netBusy = true
	a.netMsg = busyMsg
	a.dirty = true
	a.mu.Unlock()
	a.kickRender()

	doneCh := make(chan struct{})
	start := time.Now()
	go func() {
		tk := time.NewTicker(1 * time.Second)
		defer tk.Stop()
		for {
			select {
			case <-doneCh:
				return
			case <-tk.C:
				sec := int(time.Since(start).Seconds())
				a.mu.Lock()
				if a.netBusy {
					a.netMsg = fmt.Sprintf("%s (%ds)", strings.TrimSuffix(busyMsg, "..."), sec)
					a.dirty = true
				}
				a.mu.Unlock()
				a.kickRender()
			}
		}
	}()

	go func() {
		snap, err := RunNetworkIPC(action)
		close(doneCh)
		a.mu.Lock()
		a.netBusy = false
		a.netSnap = snap
		if err != nil {
			a.netMsg = err.Error()
			a.setToastLocked(err.Error(), true)
		} else {
			a.netMsg = "Done: " + snap.IPv6.State
			a.setToastLocked("IPv6 status: "+snap.IPv6.State, false)
		}
		a.dirty = true
		a.mu.Unlock()
		a.kickRender()
	}()
}

func (a *App) runNetDiagnosticsModal() {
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
		a.kickRender()
	}()
}

func (a *App) drawNetworkPage() {
	c := a.fb.Canvas
	v6 := a.netSnap.IPv6
	wan := a.netSnap.WAN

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
	DrawText(c, 162, 112, "IPv6 & SIM WAN", 30, true, ColText)

	// --- Direct IPv6 Card (Tunnel Always Active) ---
	DrawGlassCard(c, 32, 148, a.fb.Width-64, 344, 26, ogAccentFill, ogAccentBd)
	DrawText(c, 58, 190, "DIRECT IPv6 (OPTIONAL)", 14, true, bootCyan)
	stLbl, stCol := "TUNNEL ONLY", ColMuted
	switch v6.State {
	case "ready_unblocked":
		stLbl, stCol = "READY", bootEmerald
	case "active":
		stLbl, stCol = "ACTIVE", bootEmerald
	case "blocked_inbound":
		stLbl, stCol = "BLOCKED", ColAmber
	case "outbound_only":
		stLbl, stCol = "OUTBOUND", ColAmber
	case "fallback_tunnel":
		stLbl, stCol = "FALLBACK", ColAmber
	case "error":
		stLbl, stCol = "ERROR", ColRose
	}
	pw := MeasureText(stLbl, 12, true) + 22
	DrawPill(c, a.fb.Width-58-pw, 166, stLbl, 12, stCol, color.RGBA{stCol.R, stCol.G, stCol.B, 32}, color.RGBA{stCol.R, stCol.G, stCol.B, 110})

	ipLine := firstNonEmpty(v6.CurrentIPv6, "No global IPv6 address detected")
	DrawText(c, 58, 234, truncateText(ipLine, a.fb.Width-116, 19, true), 19, true, ColText)
	metaParts := []string{}
	if v6.Interface != "" {
		metaParts = append(metaParts, "iface: "+v6.Interface)
	}
	if v6.ProbeLatencyMs > 0 {
		metaParts = append(metaParts, fmt.Sprintf("RTT: %dms", v6.ProbeLatencyMs))
	}
	if v6.LastProbeAt != "" {
		metaParts = append(metaParts, v6.LastProbeAt)
	}
	if len(metaParts) == 0 {
		metaParts = append(metaParts, "Cloudflare Tunnel stays active as default & fallback")
	}
	DrawText(c, 58, 266, truncateText(strings.Join(metaParts, "  •  "), a.fb.Width-116, 14, false), 14, false, ColMuted)

	errTxt := a.netMsg
	errCol := bootCyan
	if errTxt == "" {
		if v6.LastError != "" {
			errTxt = v6.LastError
			errCol = ColAmber
		} else if v6.State == "ready_unblocked" {
			errTxt = "Unblocked inbound IPv6 verified — tap Enable All or pick sites in Panel."
			errCol = bootEmerald
		} else if v6.State == "active" {
			errTxt = fmt.Sprintf("CF %d IPv6 CIDRs only · Origin CA: %s", v6.CFCIDRsCount, boolLabel(v6.HasOriginCert, "Installed", "Self-signed"))
			errCol = bootEmerald
		} else {
			errTxt = "Tap Check IPv6 to test Cloudflare-proxied inbound reachability."
			errCol = ColDim
		}
	}
	wrap := wrapWordsSimple(errTxt, a.fb.Width-116, 14, 2)
	for i, ln := range wrap {
		DrawText(c, 58, 300+i*22, ln, 14, false, errCol)
	}
	DrawText(c, 58, 366, "Per-site toggle & Origin CA cert: Web Panel → Sites & Tunnels", 14, false, ColDim)

	hasSecond := v6.State == "ready_unblocked" || v6.Enabled
	if hasSecond {
		bw := (a.fb.Width - 132) / 2
		probeBtn := Rect{X: 58, Y: 396, W: bw, H: 66}
		probeLbl := boolLabel(a.netBusy, "Working...", "Check IPv6")
		DrawButton(c, probeBtn, probeLbl, 18, false, false)
		a.addHit(probeBtn, func() { a.runNetworkAction("probe", "Probing Cloudflare IPv6...") })

		actBtn := Rect{X: 58 + bw + 16, Y: 396, W: bw, H: 66}
		if v6.Enabled {
			DrawButton(c, actBtn, "Revert to Tunnel", 18, false, true)
			a.addHit(actBtn, func() {
				a.showConfirm("Revert to Tunnel Only?", "Switches all Direct IPv6 hostnames back to Cloudflare Tunnel CNAMEs and closes IPv6 80/443.", "Revert", true, func() {
					a.runNetworkAction("revert", "Reverting to tunnel...")
				})
			})
		} else {
			DrawButton(c, actBtn, "Enable All Apps", 18, true, false)
			a.addHit(actBtn, func() {
				a.showConfirm("Enable Direct IPv6?", "Routes eligible app hostnames via Cloudflare Proxied AAAA while keeping Tunnel active as fallback. Panel stays tunnel-only.", "Enable", false, func() {
					a.runNetworkAction("enable_all", "Enabling Direct IPv6...")
				})
			})
		}
	} else {
		probeBtn := Rect{X: 58, Y: 396, W: a.fb.Width - 116, H: 66}
		DrawButton(c, probeBtn, boolLabel(a.netBusy, "Probing Cloudflare IPv6...", "Check IPv6"), 20, true, false)
		a.addHit(probeBtn, func() { a.runNetworkAction("probe", "Probing Cloudflare IPv6...") })
	}

	// --- Cellular / SIM WAN Card (Future Phase) ---
	DrawGlassCard(c, 32, 512, a.fb.Width-64, 316, 26, ogCardFill, ogCardBorder)
	DrawText(c, 58, 554, "CELLULAR / SIM WAN (FUTURE PHASE)", 14, true, ColMuted)
	wLbl, wCol := "NO MODEM", ColMuted
	if wan.Supported {
		wLbl, wCol = "MODEM READY", bootEmerald
	}
	wpw := MeasureText(wLbl, 12, true) + 22
	DrawPill(c, a.fb.Width-58-wpw, 530, wLbl, 12, wCol, color.RGBA{wCol.R, wCol.G, wCol.B, 28}, color.RGBA{wCol.R, wCol.G, wCol.B, 96})

	wWrap := wrapWordsSimple(firstNonEmpty(wan.Reason, "No cellular modem userspace on this device (Wi-Fi / USB RNDIS mode)."), a.fb.Width-116, 15, 2)
	for i, ln := range wWrap {
		DrawText(c, 58, 592+i*24, ln, 15, false, ColText)
	}
	upl := "none"
	if len(wan.Uplinks) > 0 {
		upl = strings.Join(wan.Uplinks, ", ")
	}
	DrawText(c, 58, 660, "Active uplinks: "+upl, 15, false, bootCyan)
	DrawText(c, 58, 694, fmt.Sprintf("Mode: %s  ·  SIM Slot: %d  ·  Prefer IPv6: %s", firstNonEmpty(wan.Config.Mode, "wifi"), max(1, wan.Config.SIMSlot), boolLabel(wan.Config.PreferIPv6, "Yes", "No")), 15, false, ColMuted)
	apnTxt := firstNonEmpty(wan.Config.APN, "(not set)")
	mtuTxt := "Auto"
	if wan.Config.MTU > 0 {
		mtuTxt = fmt.Sprintf("%d", wan.Config.MTU)
	}
	DrawText(c, 58, 726, fmt.Sprintf("APN: %s  ·  MTU: %s  ·  Auto-reconnect: %s", apnTxt, mtuTxt, boolLabel(wan.Config.AutoReconnect, "Yes", "No")), 15, false, ColMuted)
	DrawText(c, 58, 782, "Active SIM dial requires ModemManager (future LTE/5G hardware)", 14, false, ColDim)

	// --- Bottom Quick Actions: Saved Wi-Fi + Net Diagnostics ---
	halfW := (a.fb.Width - 82) / 2
	wifiBtn := Rect{X: 32, Y: 850, W: halfW, H: 78}
	DrawGlassCard(c, wifiBtn.X, wifiBtn.Y, wifiBtn.W, wifiBtn.H, 20, ogCardFill, ogCardBorder)
	DrawTextCenter(c, wifiBtn.X+wifiBtn.W/2, wifiBtn.Y+35, "Wi-Fi & Saved APs", 18, true, ColText)
	DrawTextCenter(c, wifiBtn.X+wifiBtn.W/2, wifiBtn.Y+60, fmt.Sprintf("%d saved profile(s)", a.info.SavedWifiCount), 14, false, bootCyan)
	a.addHit(wifiBtn, func() {
		saved := LoadSavedWifis(wpaConfPath)
		a.mu.Lock()
		a.prevPage = PageNetwork
		a.wizardMode = false
		a.savedWifis = saved
		a.wifiTab = 1
		a.page = PageWifiList
		a.mu.Unlock()
		a.triggerWifiScan()
	})

	diagBtn := Rect{X: 32 + halfW + 18, Y: 850, W: halfW, H: 78}
	DrawGlassCard(c, diagBtn.X, diagBtn.Y, diagBtn.W, diagBtn.H, 20, ogCardFill, ogCardBorder)
	DrawTextCenter(c, diagBtn.X+diagBtn.W/2, diagBtn.Y+35, boolLabel(a.diagBusy, "Running...", "Net Diagnostics"), 18, true, ColText)
	DrawTextCenter(c, diagBtn.X+diagBtn.W/2, diagBtn.Y+60, "Ping · IPv6 · DNS · Tunnel", 14, false, ColMuted)
	a.addHit(diagBtn, func() { a.runNetDiagnosticsModal() })
}

func wrapWordsSimple(s string, maxW, fontSize, maxLines int) []string {
	words := strings.Fields(s)
	if len(words) == 0 {
		return nil
	}
	var lines []string
	cur := words[0]
	for _, w := range words[1:] {
		cand := cur + " " + w
		if MeasureText(cand, fontSize, false) <= maxW {
			cur = cand
		} else {
			lines = append(lines, cur)
			cur = w
			if len(lines) == maxLines-1 {
				break
			}
		}
	}
	rem := cur
	// If we stopped early, append remaining words and truncate last line cleanly
	if len(lines) == maxLines-1 {
		joined := strings.Join(words, " ")
		prefix := strings.Join(lines, " ")
		if strings.HasPrefix(joined, prefix) {
			tail := strings.TrimSpace(strings.TrimPrefix(joined, prefix))
			if tail != "" {
				rem = tail
			}
		}
	}
	lines = append(lines, truncateText(rem, maxW, fontSize, false))
	return lines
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

	DrawTextCenter(c, a.fb.Width/2, 1026, "Hardware charge hold · USB stays online", 15, false, ColDim)
	DrawTextCenter(c, a.fb.Width/2, 1054, "2-min unplug grace avoids resetting timers on cable swaps", 15, false, ColDim)
}

func (a *App) openStoragePage() {
	a.mu.Lock()
	a.page = PageStorage
	a.dirty = true
	a.mu.Unlock()
	a.kickRender()
	a.refreshStorageAsync()
}

func (a *App) refreshStorageAsync() {
	a.mu.Lock()
	prev := a.info
	a.mu.Unlock()
	go func() {
		st, stErr := ReadDetailedStorageStatus()
		devs, _ := ScanStorageDevices()
		info := ReadFastSysInfo(prev)
		a.mu.Lock()
		a.info = info
		if stErr == nil {
			a.stStatus = st
		} else if !a.stBusy {
			a.stMsg = truncateText(stErr.Error(), 540, 15, false)
		}
		a.stDevices = devs
		a.dirty = true
		a.mu.Unlock()
		a.kickRender()
	}()
}

func (a *App) runStorageOp(busyMsg, okMsg string, fn func() error) {
	a.mu.Lock()
	if a.stBusy {
		a.mu.Unlock()
		return
	}
	prev := a.info
	a.stBusy = true
	a.stMsg = busyMsg
	a.dirty = true
	a.mu.Unlock()
	a.kickRender()

	go func() {
		err := fn()
		st, stErr := ReadDetailedStorageStatus()
		devs, _ := ScanStorageDevices()
		info := RefreshSlowSysInfo(prev)
		a.mu.Lock()
		a.stBusy = false
		a.info = info
		if stErr == nil {
			a.stStatus = st
		}
		a.stDevices = devs
		if err != nil {
			a.stMsg = truncateText(err.Error(), 540, 15, false)
			a.setToastLocked(truncateText(err.Error(), 340, 16, false), true)
		} else {
			a.stMsg = okMsg
			a.setToastLocked(okMsg, false)
		}
		a.dirty = true
		a.mu.Unlock()
		a.kickRender()
	}()
}

func (a *App) drawStoragePage() {
	c := a.fb.Canvas
	si := a.info
	st := a.stStatus
	devs := a.stDevices
	busy := a.stBusy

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
	DrawText(c, 162, 112, "Storage", 30, true, ColText)

	refBtn := Rect{X: a.fb.Width - 154, Y: 78, W: 122, H: 46}
	DrawGlassCard(c, refBtn.X, refBtn.Y, refBtn.W, refBtn.H, 16, ogCardFill, ogCardBorder)
	DrawTextCenter(c, refBtn.X+refBtn.W/2, refBtn.Y+30, boolLabel(busy, "Busy...", "Refresh"), 17, true, ColText)
	if !busy {
		a.addHit(refBtn, func() {
			a.refreshStorageAsync()
		})
	}

	// Hero dual-drive card: Internal eMMC | SD Data Drive
	DrawGlassCard(c, 32, 142, a.fb.Width-64, 150, 26, ogAccentFill, ogAccentBd)
	halfIn := (a.fb.Width - 124) / 2
	intTot := math.Max(0.1, si.DiskTotGB)
	intFree := math.Max(0, si.DiskTotGB-si.DiskUsedGB)
	intPct := si.DiskUsedGB / intTot
	intCol := bootEmerald
	if intPct >= 0.85 {
		intCol = ColRose
	} else if intPct >= 0.65 {
		intCol = ColAmber
	}
	DrawText(c, 56, 178, "INTERNAL /", 14, true, ColMuted)
	DrawText(c, 56, 214, fmt.Sprintf("%.1f GB free", intFree), 22, true, ColText)
	DrawProgressBar(c, 56, 232, halfIn-8, 10, intPct, intCol)
	DrawText(c, 56, 268, fmt.Sprintf("%.1f / %.1f GB · OS & zram", si.DiskUsedGB, si.DiskTotGB), 14, false, ColDim)

	FillRoundRect(c, a.fb.Width/2, 166, 1, 104, 0, ogDivider)

	rx := a.fb.Width/2 + 24
	sdTitle := "SD DATA DRIVE"
	sdVal := "Not Configured"
	sdPct := 0.0
	sdCol := ColMuted
	sdHint := "Insert 32GB microSD"
	if si.SDDegraded {
		sdVal, sdCol, sdHint = "MISSING", ColRose, "Services protected"
	} else if si.SDMounted && si.SDTotGB > 0 {
		sdFree := math.Max(0, si.SDTotGB-si.SDUsedGB)
		sdPct = si.SDUsedGB / si.SDTotGB
		sdCol = bootEmerald
		if sdPct >= 0.90 {
			sdCol = ColRose
		} else if sdPct >= 0.75 {
			sdCol = ColAmber
		}
		sdVal = fmt.Sprintf("%.1f GB free", sdFree)
		sdHint = fmt.Sprintf("%.1f/%.1fG · %s", si.SDUsedGB, si.SDTotGB, strings.ToUpper(firstNonEmpty(si.SDFSType, "ext4")))
	} else if si.SDRawAvail {
		sdVal, sdCol = fmt.Sprintf("%.1f GB raw", si.SDRawGB), bootCyan
		sdHint = "Ready to format / use"
	}
	DrawText(c, rx, 178, sdTitle, 14, true, ColMuted)
	DrawText(c, rx, 214, truncateText(sdVal, halfIn, 22, true), 22, true, sdCol)
	DrawProgressBar(c, rx, 232, halfIn-12, 10, sdPct, sdCol)
	DrawText(c, rx, 268, truncateText(sdHint, halfIn-8, 14, false), 14, false, ColDim)

	// Setup / Status strip (y=308..410)
	stripRect := Rect{X: 32, Y: 308, W: a.fb.Width - 64, H: 102}
	if busy {
		DrawGlassCard(c, stripRect.X, stripRect.Y, stripRect.W, stripRect.H, 22, ogAccentFill, ogAccentBd)
		DrawText(c, stripRect.X+24, stripRect.Y+42, "Working on storage...", 19, true, bootCyan)
		DrawText(c, stripRect.X+24, stripRect.Y+74, truncateText(firstNonEmpty(a.stMsg, "Please wait — do not power off or eject card."), stripRect.W-48, 15, false), 15, false, ColMuted)
	} else if si.SDDegraded {
		DrawGlassCard(c, stripRect.X, stripRect.Y, stripRect.W, stripRect.H, 22, ogErrFill, ogErrBd)
		DrawText(c, stripRect.X+24, stripRect.Y+42, "SD drive unavailable", 19, true, ColRose)
		DrawText(c, stripRect.X+24, stripRect.Y+74, "Reinsert card and retry mount.", 15, false, color.RGBA{254, 205, 211, 255})
		retryBtn := Rect{X: stripRect.X + stripRect.W - 180, Y: stripRect.Y + 22, W: 158, H: 58}
		FillRoundRect(c, retryBtn.X, retryBtn.Y, retryBtn.W, retryBtn.H, 16, bootCyan)
		DrawTextCenter(c, retryBtn.X+retryBtn.W/2, retryBtn.Y+36, "Retry Mount", 17, true, color.RGBA{5, 7, 12, 255})
		a.addHit(retryBtn, func() {
			a.runStorageOp("Mounting SD data drive...", "Mount retry finished", RetryMountSD)
		})
	} else if si.SDState == "EJECTED" && !si.SDMounted {
		DrawGlassCard(c, stripRect.X, stripRect.Y, stripRect.W, stripRect.H, 22, ogCardFill, ogAccentBd)
		DrawText(c, stripRect.X+24, stripRect.Y+42, "SD card safely ejected", 19, true, ColAmber)
		DrawText(c, stripRect.X+24, stripRect.Y+74, "Safe to remove, or remount below.", 15, false, ColMuted)
		remBtn := Rect{X: stripRect.X + stripRect.W - 166, Y: stripRect.Y + 22, W: 144, H: 58}
		FillRoundRect(c, remBtn.X, remBtn.Y, remBtn.W, remBtn.H, 16, bootCyan)
		DrawTextCenter(c, remBtn.X+remBtn.W/2, remBtn.Y+36, "Remount", 17, true, color.RGBA{5, 7, 12, 255})
		a.addHit(remBtn, func() {
			a.runStorageOp("Remounting SD data drive...", "SD card remounted!", RetryMountSD)
		})
	} else if !si.SDEnabled && len(devs) > 0 {
		dev := devs[0]
		devGB := float64(dev.SizeBytes) / (1 << 30)
		DrawGlassCard(c, stripRect.X, stripRect.Y, stripRect.W, stripRect.H, 22, ogCardFill, ogAccentBd)
		DrawText(c, stripRect.X+22, stripRect.Y+36, truncateText(fmt.Sprintf("%s · %.1fG (%s)", dev.Dev, devGB, firstNonEmpty(dev.FSType, "raw")), 310, 17, true), 17, true, ColText)
		devSub := firstNonEmpty(dev.Model, "External microSD")
		if len(devs) > 1 {
			devSub += fmt.Sprintf(" (+%d more)", len(devs)-1)
		}
		DrawText(c, stripRect.X+22, stripRect.Y+68, truncateText(devSub, 300, 14, false), 14, false, ColMuted)

		fmtBtn := Rect{X: stripRect.X + stripRect.W - 166, Y: stripRect.Y + 20, W: 146, H: 62}
		DrawGlassCard(c, fmtBtn.X, fmtBtn.Y, fmtBtn.W, fmtBtn.H, 16, color.RGBA{58, 16, 30, 230}, color.RGBA{244, 63, 94, 130})
		DrawTextCenter(c, fmtBtn.X+fmtBtn.W/2, fmtBtn.Y+38, "Format ext4", 16, true, color.RGBA{254, 205, 211, 255})
		targetDev := dev.Dev
		targetDisk := dev.Disk
		a.addHit(fmtBtn, func() {
			a.showConfirm("Erase & Format SD Card?", fmt.Sprintf("Device: %s (%.1f GB)\nALL files on this microSD card will be permanently erased.\n\nInternal eMMC (mmcblk0) is protected.", targetDisk, devGB), "Continue", true, func() {
				a.showConfirm("Final Erase Confirmation", fmt.Sprintf("Format %s as ext4 (PORTIX_DATA)?\nThis cannot be undone.", targetDisk), "Erase & Format", true, func() {
					a.runStorageOp("Formatting "+targetDisk+" as ext4...", "SD card formatted & mounted!", func() error {
						return FormatSDCard(targetDisk)
					})
				})
			})
		})

		if dev.UUID != "" && dev.FSType != "" {
			useBtn := Rect{X: fmtBtn.X - 134, Y: stripRect.Y + 20, W: 122, H: 62}
			FillRoundRect(c, useBtn.X, useBtn.Y, useBtn.W, useBtn.H, 16, bootCyan)
			DrawTextCenter(c, useBtn.X+useBtn.W/2, useBtn.Y+38, "Use As-Is", 16, true, color.RGBA{5, 7, 12, 255})
			a.addHit(useBtn, func() {
				a.showConfirm("Adopt Existing Drive?", fmt.Sprintf("Mount %s (%s) at /mnt/portix-data without erasing files?", targetDev, dev.FSType), "Adopt Drive", false, func() {
					a.runStorageOp("Adopting "+targetDev+"...", "Data drive mounted!", func() error {
						return AdoptSDCard(targetDev)
					})
				})
			})
		}
	} else {
		DrawGlassCard(c, stripRect.X, stripRect.Y, stripRect.W, stripRect.H, 22, ogCardFill, ogCardBorder)
		if si.SDMounted {
			uuidShort := st.UUID
			if len(uuidShort) > 16 {
				uuidShort = uuidShort[:16] + "…"
			}
			line1 := fmt.Sprintf("UUID %s · %s · %s", firstNonEmpty(uuidShort, "pinned"), firstNonEmpty(st.Label, si.SDLabel), boolLabel(st.ReadOnly, "READ-ONLY", "Healthy"))
			DrawText(c, stripRect.X+24, stripRect.Y+42, truncateText(line1, stripRect.W-48, 17, true), 17, true, boolLabelCol(st.ReadOnly, ColAmber, bootEmerald))
			DrawText(c, stripRect.X+24, stripRect.Y+74, truncateText(firstNonEmpty(a.stMsg, "Tap any category below to migrate data safely."), stripRect.W-48, 15, false), 15, false, ColMuted)
		} else {
			DrawText(c, stripRect.X+24, stripRect.Y+42, "Internal eMMC mode", 18, true, ColText)
			DrawText(c, stripRect.X+24, stripRect.Y+74, truncateText(firstNonEmpty(a.stMsg, "Insert a microSD card and tap Refresh to configure."), stripRect.W-48, 15, false), 15, false, ColMuted)
		}
	}

	// Category routing rows (y=456..954)
	DrawText(c, 36, 438, "DATA CATEGORIES  ·  TAP TO ROUTE & MIGRATE", 13, true, ColMuted)
	cats := st.Categories
	if len(cats) == 0 {
		cfg := LoadStorageConf()
		defaults := []struct {
			k, l, p string
			px      bool
		}{
			{"docker", "Docker", "/var/lib/docker", true},
			{"sites", "Websites", "/var/www", true},
			{"backups", "Backups", "/var/backups/portixos", false},
			{"mysql", "MariaDB", "/var/lib/mysql", true},
			{"apps", "Apps & Workers", "/var/lib/portix/apps", true},
		}
		for _, d := range defaults {
			cats = append(cats, StorageCategoryInfo{
				Key: d.k, Label: d.l, Path: d.p, Target: cfg.Targets[d.k], RequiresPOSIX: d.px,
			})
		}
	}
	for i, cat := range cats {
		if i >= 5 {
			break
		}
		ry := 456 + i*102
		r := Rect{X: 32, Y: ry, W: a.fb.Width - 64, H: 90}
		isSD := cat.Target == "sd"
		fill, bd := ogCardFill, ogCardBorder
		pillTxt, pillCol, pillBg := "INTERNAL", ColMuted, color.RGBA{148, 163, 184, 24}
		if isSD && cat.Mounted {
			fill, bd = ogAccentFill, ogAccentBd
			pillTxt, pillCol, pillBg = "SD CARD", bootEmerald, color.RGBA{16, 185, 129, 32}
		} else if isSD && !cat.Mounted {
			fill, bd = ogErrFill, ogErrBd
			pillTxt, pillCol, pillBg = "SD OFF", ColRose, color.RGBA{244, 63, 94, 38}
		}
		DrawGlassCard(c, r.X, r.Y, r.W, r.H, 20, fill, bd)
		DrawText(c, r.X+22, r.Y+38, cat.Label, 20, true, ColText)
		sub := cat.Path
		if cat.SizeKB > 0 {
			sub += "  ·  " + formatKBCompact(cat.SizeKB)
		}
		if cat.HasOld && cat.OldKB > 0 {
			sub += "  ·  old " + formatKBCompact(cat.OldKB)
		}
		DrawText(c, r.X+22, r.Y+68, truncateText(sub, r.W-180, 15, false), 15, false, ColDim)
		pW := MeasureText(pillTxt, 13, true) + 22
		DrawPill(c, r.X+r.W-20-pW, r.Y+28, pillTxt, 13, pillCol, pillBg, color.RGBA{pillCol.R, pillCol.G, pillCol.B, 96})

		if !busy {
			cc := cat
			nextTgt := "sd"
			nextLbl := "SD Card"
			if isSD {
				nextTgt = "internal"
				nextLbl = "Internal eMMC"
			}
			a.addHit(r, func() {
				if nextTgt == "sd" && !si.SDMounted {
					a.setToast("Mount/format an SD data drive first", true)
					return
				}
				warn := fmt.Sprintf("Moves %s (%s) to %s.\nAffected service briefly restarts.\nRollback copy is kept until you tap Clean Old.", cc.Label, cc.Path, nextLbl)
				if cc.Key == "mysql" && nextTgt == "sd" {
					warn += "\n\nNote: Pulling the SD card or losing power mid-write can corrupt MariaDB tables."
				}
				a.showConfirm("Move "+cc.Label+" → "+nextLbl+"?", warn, "Migrate Now", cc.Key == "mysql" && nextTgt == "sd", func() {
					a.runStorageOp("Migrating "+cc.Label+" → "+nextLbl+"...", cc.Label+" moved to "+nextLbl, func() error {
						return SetStorageTarget(cc.Key, nextTgt, true)
					})
				})
			})
		}
	}

	// Bottom 3-button action bar (y=974..1046)
	btnW := (a.fb.Width - 88) / 3
	moveBtn := Rect{X: 32, Y: 974, W: btnW, H: 72}
	canMove := !busy && si.SDMounted && !st.ReadOnly
	if canMove {
		FillRoundRect(c, moveBtn.X, moveBtn.Y, moveBtn.W, moveBtn.H, 18, bootCyan)
		DrawTextCenter(c, moveBtn.X+moveBtn.W/2, moveBtn.Y+43, "Move Safe → SD", 17, true, color.RGBA{5, 7, 12, 255})
		a.addHit(moveBtn, func() {
			a.showConfirm("Move Safe Data → SD?", "Migrates Docker, Websites, Backups & Apps to the SD card.\nMariaDB stays on internal eMMC (tap its row to move separately).\nRollback copies are kept until Clean Old.", "Migrate Safe", false, func() {
				a.runStorageOp("Migrating safe categories → SD...", "Safe categories moved to SD!", func() error {
					return SetStorageTarget("safe", "sd", true)
				})
			})
		})
	} else {
		DrawGlassCard(c, moveBtn.X, moveBtn.Y, moveBtn.W, moveBtn.H, 18, ogCardFill, ogCardBorder)
		DrawTextCenter(c, moveBtn.X+moveBtn.W/2, moveBtn.Y+43, "Move Safe → SD", 17, true, ColDim)
	}

	oldKB := st.TotalOldKB()
	cleanBtn := Rect{X: 32 + btnW + 12, Y: 974, W: btnW, H: 72}
	cleanLbl := "Clean Old"
	if oldKB > 0 {
		cleanLbl = "Clean " + formatKBCompact(oldKB)
	}
	if !busy && oldKB > 0 {
		DrawGlassCard(c, cleanBtn.X, cleanBtn.Y, cleanBtn.W, cleanBtn.H, 18, color.RGBA{245, 158, 11, 34}, color.RGBA{245, 158, 11, 120})
		DrawTextCenter(c, cleanBtn.X+cleanBtn.W/2, cleanBtn.Y+43, cleanLbl, 17, true, ColAmber)
		a.addHit(cleanBtn, func() {
			a.showConfirm("Delete Rollback Copies?", fmt.Sprintf("Deletes verified .pre-migrate copies (~%s) to free space immediately.\nOnly run after confirming your sites & Docker work normally.", formatKBCompact(oldKB)), "Free Space", true, func() {
				a.runStorageOp("Cleaning rollback copies...", "Old copies removed!", func() error {
					return CleanupOldStorage("all")
				})
			})
		})
	} else {
		DrawGlassCard(c, cleanBtn.X, cleanBtn.Y, cleanBtn.W, cleanBtn.H, 18, ogCardFill, ogCardBorder)
		DrawTextCenter(c, cleanBtn.X+cleanBtn.W/2, cleanBtn.Y+43, cleanLbl, 17, true, ColDim)
	}

	ejectBtn := Rect{X: 32 + 2*(btnW+12), Y: 974, W: btnW, H: 72}
	if !busy && si.SDMounted {
		DrawGlassCard(c, ejectBtn.X, ejectBtn.Y, ejectBtn.W, ejectBtn.H, 18, ogErrFill, ogErrBd)
		DrawTextCenter(c, ejectBtn.X+ejectBtn.W/2, ejectBtn.Y+43, "Safe Eject", 17, true, color.RGBA{254, 205, 211, 255})
		a.addHit(ejectBtn, func() {
			a.showConfirm("Safely Eject SD Card?", "Stops services routed to the SD card and unmounts /mnt/portix-data cleanly so you can remove the card.", "Stop & Eject", true, func() {
				a.runStorageOp("Stopping services & unmounting...", "Safe to remove SD card", SafeEjectSD)
			})
		})
	} else {
		DrawGlassCard(c, ejectBtn.X, ejectBtn.Y, ejectBtn.W, ejectBtn.H, 18, ogCardFill, ogCardBorder)
		DrawTextCenter(c, ejectBtn.X+ejectBtn.W/2, ejectBtn.Y+43, "Safe Eject", 17, true, ColDim)
	}

	DrawTextCenter(c, a.fb.Width/2, 1076, "OS rootfs & zram0 swap stay on internal eMMC for safe boot", 15, false, ColDim)
	DrawTextCenter(c, a.fb.Width/2, 1102, "Bind mounts keep Web Panel, Nginx, Docker & MariaDB compatible", 15, false, ColDim)
}

func (a *App) openUpdatesPage() {
	a.mu.Lock()
	a.page = PageUpdates
	a.dirty = true
	a.mu.Unlock()
	a.kickRender()
	a.refreshOTAAsync()
}

func (a *App) ensureOTAPollerLocked() {
	if a.otaPollActive {
		return
	}
	a.otaPollActive = true
	go func() {
		tk := time.NewTicker(400 * time.Millisecond)
		defer tk.Stop()
		for range tk.C {
			prog := ReadOTAProgress()
			logs := ReadOTALogTail(6)
			a.mu.Lock()
			if prog.Phase != "" {
				a.otaProg = prog
				if prog.Detail != "" && (a.otaBusy || prog.Active) {
					a.otaMsg = prog.Detail
				}
			}
			if len(logs) > 0 {
				a.otaLogs = logs
			}
			keep := a.otaBusy || (a.page == PageUpdates && prog.Active)
			if !keep {
				a.otaPollActive = false
			}
			a.dirty = true
			a.mu.Unlock()
			a.kickRender()
			if !keep {
				return
			}
		}
	}()
}

func (a *App) refreshOTAAsync() {
	a.mu.Lock()
	prev := a.info
	a.mu.Unlock()
	go func() {
		st, err := ReadDetailedOTAStatus()
		prog := ReadOTAProgress()
		logs := ReadOTALogTail(6)
		info := ReadFastSysInfo(prev)
		a.mu.Lock()
		a.info = info
		a.otaProg = prog
		a.otaLogs = logs
		if err == nil {
			a.otaStatus = st
		} else if !a.otaBusy {
			a.otaMsg = truncateText(err.Error(), 540, 15, false)
		}
		if prog.Active && a.page == PageUpdates {
			a.ensureOTAPollerLocked()
		}
		a.dirty = true
		a.mu.Unlock()
		a.kickRender()
	}()
}

func (a *App) runOTAOp(busyMsg, okMsg string, fn func() (OTAStatus, error)) {
	a.mu.Lock()
	if a.otaBusy {
		a.mu.Unlock()
		return
	}
	prev := a.info
	a.otaBusy = true
	a.otaMsg = busyMsg
	a.otaProg = OTAProgress{Phase: "checking", Percent: 5, Detail: busyMsg, Active: true}
	a.ensureOTAPollerLocked()
	a.dirty = true
	a.mu.Unlock()
	a.kickRender()

	go func() {
		st, err := fn()
		if st.Version == "" {
			if ref, rerr := ReadDetailedOTAStatus(); rerr == nil {
				st = ref
			}
		}
		prog := ReadOTAProgress()
		logs := ReadOTALogTail(6)
		info := ReadFastSysInfo(prev)
		a.mu.Lock()
		a.otaBusy = false
		a.info = info
		a.otaProg = prog
		if len(logs) > 0 {
			a.otaLogs = logs
		}
		if st.Version != "" {
			a.otaStatus = st
		}
		if err != nil {
			a.otaProg.Active = false
			a.otaProg.Phase = "error"
			a.otaMsg = truncateText(err.Error(), 540, 15, false)
			a.setToastLocked(truncateText(err.Error(), 340, 16, false), true)
		} else {
			a.otaMsg = okMsg
			a.setToastLocked(okMsg, false)
		}
		a.dirty = true
		a.mu.Unlock()
		a.kickRender()
	}()
}

func otaPhaseTitle(prog OTAProgress, busy, avail bool, latVer string) (string, color.RGBA) {
	switch prog.Phase {
	case "checking":
		return "Checking for updates...", bootCyan
	case "verifying":
		return "Verifying signature...", bootCyan
	case "downloading":
		return "Downloading update...", bootCyan
	case "verifying_sha":
		return "Verifying checksum...", bootCyan
	case "extracting":
		return "Preparing package...", bootCyan
	case "installing":
		return "Installing update...", bootCyan
	case "migrating":
		return "Updating services...", bootCyan
	case "restarting":
		return "Restarting PortixOS...", bootCyan
	case "rolling_back":
		return "Rolling back...", ColAmber
	case "done":
		return firstNonEmpty(prog.Detail, "Update complete!"), bootEmerald
	case "error":
		return "Update failed", color.RGBA{251, 113, 133, 255}
	}
	if busy {
		return "Updating PortixOS...", bootCyan
	}
	if avail {
		return "Update ready: " + latVer, bootEmerald
	}
	return "System is up to date", ColText
}

func (a *App) drawUpdatesPage() {
	c := a.fb.Canvas
	si := a.info
	st := a.otaStatus
	prog := a.otaProg
	busy := a.otaBusy || prog.Active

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
	DrawText(c, 162, 112, "Updates", 30, true, ColText)

	refBtn := Rect{X: a.fb.Width - 154, Y: 78, W: 122, H: 46}
	DrawGlassCard(c, refBtn.X, refBtn.Y, refBtn.W, refBtn.H, 16, ogAccentFill, ogAccentBd)
	DrawTextCenter(c, refBtn.X+refBtn.W/2, refBtn.Y+30, "Check", 17, true, boolLabelCol(busy, ColDim, bootCyan))
	if !busy {
		a.addHit(refBtn, func() {
			if !si.InternetOK && si.NetChecked {
				a.setToast("No internet — connect Wi-Fi first", true)
				return
			}
			a.runOTAOp("Checking GitHub Releases...", "Update check complete", CheckOTAUpdates)
		})
	}

	curVer := firstNonEmpty(st.Version, si.OSVersion, defaultOSVersionFallback)
	curCode := firstNonEmpty(st.Codename, si.OSCodename)
	latVer := firstNonEmpty(st.Latest, si.OTALatest, curVer)
	latCode := firstNonEmpty(st.LatestCodename, si.OTALatestCode)
	if latCode == "" && latVer == curVer {
		latCode = curCode
	}
	curHero := formatVersionWithCodename(curVer, curCode)
	latHero := formatVersionWithCodename(latVer, latCode)
	avail := (st.Available || si.OTAAvailable) && isVersionNewer(latVer, curVer)
	offline := si.NetChecked && !si.InternetOK && !busy
	// Hide stale "done" state when a newer update is ready or after moving on.
	dispProg := prog
	if !busy && dispProg.Phase == "done" && avail {
		dispProg = OTAProgress{Phase: "idle"}
	}
	channel := firstNonEmpty(st.Channel, "stable")
	pkgSize := formatOTASize(st.SizeBytes)

	// Optional inline offline notice banner (keeps layout crisp without overlapping hero card)
	yShift := 0
	if offline {
		offBar := Rect{X: 32, Y: 136, W: a.fb.Width - 64, H: 46}
		DrawGlassCard(c, offBar.X, offBar.Y, offBar.W, offBar.H, 14, color.RGBA{120, 53, 15, 115}, color.RGBA{245, 158, 11, 130})
		DrawText(c, offBar.X+18, offBar.Y+29, "No internet — connect Wi-Fi to check updates", 14, true, color.RGBA{253, 230, 138, 255})
		wifiChip := Rect{X: offBar.X + offBar.W - 102, Y: offBar.Y + 7, W: 88, H: 32}
		DrawPill(c, wifiChip.X, wifiChip.Y, "Wi-Fi ›", 13, ColAmber, color.RGBA{245, 158, 11, 44}, color.RGBA{245, 158, 11, 128})
		a.addHit(wifiChip, func() {
			saved := LoadSavedWifis(wpaConfPath)
			a.mu.Lock()
			a.prevPage = PageUpdates
			a.wizardMode = false
			a.savedWifis = saved
			a.page = PageWifiList
			a.mu.Unlock()
			a.triggerWifiScan()
		})
		yShift = 56
	}

	// 1. Version Hero card
	badgeTxt, badgeCol, badgeBg := "UP TO DATE", bootEmerald, color.RGBA{16, 185, 129, 32}
	if busy {
		badgeTxt = "UPDATING"
		switch prog.Phase {
		case "checking":
			badgeTxt = "CHECKING"
		case "downloading":
			badgeTxt = "DOWNLOADING"
		case "verifying", "verifying_sha":
			badgeTxt = "VERIFYING"
		case "extracting", "installing", "restarting":
			badgeTxt = "INSTALLING"
		}
		badgeCol, badgeBg = bootCyan, color.RGBA{34, 211, 238, 36}
	} else if offline {
		badgeTxt, badgeCol, badgeBg = "OFFLINE", ColAmber, color.RGBA{245, 158, 11, 34}
	} else if avail {
		badgeTxt, badgeCol, badgeBg = "UPDATE READY", bootCyan, color.RGBA{34, 211, 238, 36}
	}
	heroY := 138 + yShift
	DrawGlassCard(c, 32, heroY, a.fb.Width-64, 170-yShift/3, 24, ogAccentFill, ogAccentBd)
	DrawText(c, 56, heroY+34, "INSTALLED", 13, true, ColMuted)
	bpW := MeasureText(badgeTxt, 12, true) + 22
	DrawPill(c, a.fb.Width-56-bpW, heroY+18, badgeTxt, 12, badgeCol, badgeBg, color.RGBA{badgeCol.R, badgeCol.G, badgeCol.B, 96})

	sigTxt, sigCol, sigBg := "NO PUBKEY", ColAmber, color.RGBA{245, 158, 11, 30}
	if st.SigPinned {
		sigTxt, sigCol, sigBg = "ED25519 OK", bootEmerald, color.RGBA{16, 185, 129, 28}
	}
	spW := MeasureText(sigTxt, 12, true) + 20
	DrawPill(c, a.fb.Width-56-spW, heroY+56, sigTxt, 12, sigCol, sigBg, color.RGBA{sigCol.R, sigCol.G, sigCol.B, 92})

	heroMaxW := a.fb.Width - 112 - max(bpW, spW) - 16
	DrawText(c, 56, heroY+80, truncateText(curHero, max(160, heroMaxW), 30, true), 30, true, ColText)

	FillRoundRect(c, 56, heroY+98, a.fb.Width-112, 1, 0, ogDivider)
	DrawText(c, 56, heroY+124, truncateText("Latest: "+latHero+"  ·  Size: "+pkgSize+"  ·  "+strings.ToUpper(channel), a.fb.Width-112, 15, true), 15, true, ColText)
	chkRel := formatRelativeTime(st.CheckedAt, time.Now())
	DrawText(c, 56, heroY+148, truncateText("Last check: "+chkRel+"  ·  "+firstNonEmpty(st.Repo, "hashir-one/portix-os"), a.fb.Width-112, 13, false), 13, false, ColDim)

	// 2. Release Notes card (tappable for full release notes modal!)
	notesY := heroY + 184 - yShift/3
	notesRect := Rect{X: 32, Y: notesY, W: a.fb.Width - 64, H: 118}
	DrawGlassCard(c, notesRect.X, notesRect.Y, notesRect.W, notesRect.H, 22, ogCardFill, ogCardBorder)
	DrawText(c, 56, notesY+30, "WHAT'S NEW", 13, true, ColMuted)
	DrawText(c, a.fb.Width-150, notesY+30, "Full notes ›", 13, true, bootCyan)
	notes := firstNonEmpty(st.Notes, "Tap Check to query GitHub Releases for a newer signed in-place PortixOS bundle. Data, Docker & DBs stay untouched.")
	for i, wl := range wrapText(notes, a.fb.Width-112, 15, false, 3) {
		DrawText(c, 56, notesY+56+i*21, wl, 15, false, ColText)
	}
	a.addHit(notesRect, func() {
		body := "Target: " + latHero + "\nPackage: " + pkgSize + "\nChannel: " + strings.ToUpper(channel) + "\nLast check: " + chkRel + "\n\n" + notes
		a.showModal("Release Notes", body, []modalAction{{label: "Close", primary: true, fn: func() {}}})
	})

	// 3. Release Channel selector
	chY := notesY + 132
	DrawGlassCard(c, 32, chY, a.fb.Width-64, 90, 20, ogCardFill, ogCardBorder)
	DrawText(c, 56, chY+26, "CHANNEL", 12, true, ColMuted)
	chw := (a.fb.Width - 128) / 2
	chs := []struct{ id, lbl string }{{"stable", "Stable"}, {"beta", "Beta (Pre-release)"}}
	for i, ch := range chs {
		r := Rect{X: 56 + i*(chw+16), Y: chY + 36, W: chw, H: 42}
		act := channel == ch.id
		fill, bd, fg := color.RGBA{255, 255, 255, 10}, ogCardBorder, ColMuted
		if act {
			fill, bd, fg = ogAccentFill, ogAccentBd, bootCyan
		}
		DrawGlassCard(c, r.X, r.Y, r.W, r.H, 13, fill, bd)
		DrawTextCenter(c, r.X+r.W/2, r.Y+27, ch.lbl, 16, act, fg)
		if !busy && !act {
			cid := ch.id
			a.addHit(r, func() {
				a.runOTAOp("Switching channel to "+cid+"...", "Channel set to "+strings.ToUpper(cid), func() (OTAStatus, error) {
					if err := SetOTAChannel(cid); err != nil {
						return OTAStatus{}, err
					}
					return ReadDetailedOTAStatus()
				})
			})
		}
	}

	// 4. Android-Style Update Progress Card (smooth indeterminate highlight when checking!)
	progY := chY + 102
	DrawGlassCard(c, 32, progY, a.fb.Width-64, 126, 22, ogCardFill, ogCardBorder)
	pTitle, pCol := otaPhaseTitle(dispProg, busy, avail, latHero)
	pct := dispProg.Percent
	if !busy && dispProg.Phase == "done" {
		pct = 100
	}
	isIndet := busy && (dispProg.Phase == "" || dispProg.Phase == "checking" || dispProg.Phase == "verifying" || dispProg.Phase == "verifying_sha" || dispProg.Phase == "extracting" || dispProg.Phase == "restarting")
	pctStr := fmt.Sprintf("%d%%", pct)
	if isIndet {
		pctStr = "•••"
	} else if !busy && (dispProg.Phase == "" || dispProg.Phase == "idle") {
		if avail && st.SizeBytes > 0 {
			pctStr = pkgSize
		} else {
			pctStr = "—"
		}
	} else if !busy && dispProg.Phase == "done" {
		pctStr = "100%"
	}
	maxTitleW := a.fb.Width - 112 - MeasureText(pctStr, 18, true) - 20
	DrawText(c, 56, progY+34, truncateText(pTitle, max(120, maxTitleW), 18, true), 18, true, pCol)
	DrawText(c, a.fb.Width-56-MeasureText(pctStr, 18, true), progY+34, pctStr, 18, true, pCol)

	barX, barY, barW, barH := 56, progY+54, a.fb.Width-112, 16
	FillRoundRect(c, barX, barY, barW, barH, 8, color.RGBA{255, 255, 255, 18})
	if isIndet {
		segW := barW / 3
		sx := barX + int(float64(barW+segW)*(a.otaPulseT/1.6)) - segW
		x0 := max(barX, sx)
		x1 := min(barX+barW, sx+segW)
		if x1 > x0 {
			FillRoundRect(c, x0, barY, x1-x0, barH, 8, bootCyan)
		}
	} else {
		fillPct := pct
		if busy && fillPct < 4 {
			fillPct = 4
		}
		if fillPct > 0 {
			barCol := bootCyan
			if dispProg.Phase == "done" {
				barCol = bootEmerald
			} else if dispProg.Phase == "error" {
				barCol = color.RGBA{251, 113, 133, 255}
			} else if dispProg.Phase == "rolling_back" {
				barCol = ColAmber
			}
			fw := barW * fillPct / 100
			if fw < 16 {
				fw = 16
			}
			FillRoundRect(c, barX, barY, fw, barH, 8, barCol)
		}
	}

	subLine := formatDownloadSubline(dispProg, firstNonEmpty(a.otaMsg, "Signed with Ed25519 + SHA-256 · Automatic rollback on failure"))
	DrawText(c, 56, progY+100, truncateText(subLine, a.fb.Width-112, 14, false), 14, false, ColMuted)

	// 5. Live Update Log Card
	logY := progY + 140
	logH := max(116, 898-logY-14)
	DrawGlassCard(c, 32, logY, a.fb.Width-64, logH, 20, color.RGBA{6, 10, 18, 235}, ogCardBorder)
	DrawText(c, 56, logY+28, "UPDATE LOG", 12, true, ColMuted)
	logs := a.otaLogs
	if len(logs) == 0 {
		if busy {
			DrawText(c, 56, logY+64, "Live operation in progress...", 13, false, bootCyan)
			DrawText(c, 56, logY+86, "Detailed steps appear here as portixos-ota reports them.", 13, false, ColDim)
		} else {
			DrawText(c, 56, logY+64, "No OTA activity logged yet.", 13, false, ColDim)
			DrawText(c, 56, logY+86, "Live download, Ed25519, SHA-256 & install logs appear here.", 13, false, ColDim)
		}
	} else {
		maxRows := max(1, (logH-46)/18)
		startIdx := 0
		if len(logs) > maxRows {
			startIdx = len(logs) - maxRows
		}
		for i, ln := range logs[startIdx:] {
			lCol := color.RGBA{186, 205, 224, 255}
			if strings.Contains(ln, "ERROR") || strings.Contains(ln, "FAILED") {
				lCol = color.RGBA{254, 154, 168, 255}
			} else if strings.Contains(ln, "OK") || strings.Contains(ln, "verified") {
				lCol = bootEmerald
			}
			DrawText(c, 56, logY+54+i*18, truncateText(ln, a.fb.Width-112, 13, false), 13, false, lCol)
		}
	}

	// 6. Action Buttons (y=898..1062)
	halfW := (a.fb.Width - 80) / 2
	chkBtn := Rect{X: 32, Y: 898, W: halfW, H: 66}
	if !busy {
		DrawGlassCard(c, chkBtn.X, chkBtn.Y, chkBtn.W, chkBtn.H, 18, ogAccentFill, ogAccentBd)
		DrawTextCenter(c, chkBtn.X+chkBtn.W/2, chkBtn.Y+40, "Check Updates", 18, true, bootCyan)
		a.addHit(chkBtn, func() {
			a.runOTAOp("Checking GitHub Releases...", "Update check complete", CheckOTAUpdates)
		})
	} else {
		DrawGlassCard(c, chkBtn.X, chkBtn.Y, chkBtn.W, chkBtn.H, 18, ogCardFill, ogCardBorder)
		DrawTextCenter(c, chkBtn.X+chkBtn.W/2, chkBtn.Y+40, "Check Updates", 18, true, ColDim)
	}

	rbBtn := Rect{X: 48 + halfW, Y: 898, W: halfW, H: 66}
	if !busy && st.HasRollback {
		rbLbl := "Rollback " + firstNonEmpty(st.RollbackVersion, "Prev")
		DrawGlassCard(c, rbBtn.X, rbBtn.Y, rbBtn.W, rbBtn.H, 18, ogErrFill, ogErrBd)
		DrawTextCenter(c, rbBtn.X+rbBtn.W/2, rbBtn.Y+40, rbLbl, 18, true, color.RGBA{254, 205, 211, 255})
		a.addHit(rbBtn, func() {
			a.showConfirm("Rollback PortixOS?", "Restores previous OS binaries & scripts ("+firstNonEmpty(st.RollbackVersion, "snapshot")+").\nUser data & databases stay untouched.", "Rollback Now", true, func() {
				a.runOTAOp("Rolling back previous OS files...", "Rollback complete!", func() (OTAStatus, error) {
					if err := RollbackOTAUpdate(); err != nil {
						return OTAStatus{}, err
					}
					return ReadDetailedOTAStatus()
				})
			})
		})
	} else {
		DrawGlassCard(c, rbBtn.X, rbBtn.Y, rbBtn.W, rbBtn.H, 18, ogCardFill, ogCardBorder)
		DrawTextCenter(c, rbBtn.X+rbBtn.W/2, rbBtn.Y+40, "No Rollback", 17, true, ColDim)
	}

	insBtn := Rect{X: 32, Y: 980, W: a.fb.Width - 64, H: 76}
	if !busy && avail {
		ctaLbl := "Download & Install " + latVer
		if st.SizeBytes > 0 {
			ctaLbl += " (" + pkgSize + ")"
		}
		FillRoundRect(c, insBtn.X, insBtn.Y, insBtn.W, insBtn.H, 20, bootCyan)
		DrawTextCenter(c, insBtn.X+insBtn.W/2, insBtn.Y+46, ctaLbl, 20, true, color.RGBA{5, 7, 12, 255})
		a.addHit(insBtn, func() {
			a.showConfirm("Install PortixOS "+latHero+"?", "Package size: "+pkgSize+"\nZero-wipe in-place OTA update.\nVerifies Ed25519 + SHA-256, keeps rollback snapshot, and never wipes /var/www, Docker, DBs, or SSH.", "Download & Install", false, func() {
				a.runOTAOp("Downloading "+latHero+"...", "Updated to "+latHero+"!", func() (OTAStatus, error) {
					if err := ApplyOTAUpdate(); err != nil {
						return OTAStatus{}, err
					}
					return ReadDetailedOTAStatus()
				})
			})
		})
	} else {
		DrawGlassCard(c, insBtn.X, insBtn.Y, insBtn.W, insBtn.H, 20, ogCardFill, ogCardBorder)
		DrawTextCenter(c, insBtn.X+insBtn.W/2, insBtn.Y+46, boolLabel(busy, fmt.Sprintf("Updating... %d%%", pct), "No Update Pending"), 20, true, ColDim)
	}

	DrawTextCenter(c, a.fb.Width/2, 1088, "Zero-wipe OTA · Data, Docker, DBs & SSH stay untouched", 14, false, ColDim)
	DrawTextCenter(c, a.fb.Width/2, 1114, "Hold Back (1.2s) Sleep · Hold Home (1.6s) Power Menu", 14, false, ColDim)
}

func boolLabelCol(cond bool, t, f color.RGBA) color.RGBA {
	if cond {
		return t
	}
	return f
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
