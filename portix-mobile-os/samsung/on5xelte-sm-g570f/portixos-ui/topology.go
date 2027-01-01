package main

import (
	"image"
	"image/color"
	"math"
)

func evalQuadBezier(x0, y0, cx, cy, x1, y1, t float64) (float64, float64) {
	inv := 1.0 - t
	x := inv*inv*x0 + 2*inv*t*cx + t*t*x1
	y := inv*inv*y0 + 2*inv*t*cy + t*t*y1
	return x, y
}

func drawQuadBezier(c *image.RGBA, x0, y0, cx, cy, x1, y1, radius float64, col color.RGBA, dashed bool) {
	const steps = 18
	px, py := x0, y0
	for i := 1; i <= steps; i++ {
		t := float64(i) / float64(steps)
		nx, ny := evalQuadBezier(x0, y0, cx, cy, x1, y1, t)
		if !dashed || i%2 == 1 {
			drawSegAA(c, px, py, nx, ny, radius, col)
		}
		px, py = nx, ny
	}
}

func drawCometOnQuad(c *image.RGBA, x0, y0, cx, cy, x1, y1, prog float64, headCol color.RGBA, glow *glowSprite) {
	const tailSteps = 6
	for i := tailSteps; i >= 0; i-- {
		u := math.Mod(prog-float64(i)*0.036+1.0, 1.0)
		x, y := evalQuadBezier(x0, y0, cx, cy, x1, y1, u)
		k := 1.0 - float64(i)/float64(tailSteps+1)
		if i == 0 && glow != nil {
			glow.blitAdd(c, int(x), int(y), 0.22)
		}
		rad := 1.6 + k*1.7
		alpha := uint8(k * 235)
		if i == 0 {
			rad = 4.2
			alpha = 255
		}
		drawDotAA(c, x, y, rad, color.RGBA{headCol.R, headCol.G, headCol.B, alpha})
	}
}

func drawGlobeIcon(c *image.RGBA, cx, cy, r float64, col color.RGBA) {
	drawArcFast(c, cx, cy, r, 1.6, 0, math.Pi*2, col)
	drawSegAA(c, cx-r+0.8, cy, cx+r-0.8, cy, 0.75, col)
	// Vertical meridian ellipse
	const segs = 16
	rx := r * 0.48
	px, py := cx+rx, cy
	for i := 1; i <= segs; i++ {
		ang := float64(i) * (math.Pi * 2 / float64(segs))
		nx := cx + math.Cos(ang)*rx
		ny := cy + math.Sin(ang)*r
		drawSegAA(c, px, py, nx, ny, 0.72, col)
		px, py = nx, ny
	}
	// Subtle latitude chords
	dy := r * 0.48
	dx := math.Sqrt(math.Max(0, r*r-dy*dy)) - 0.8
	drawSegAA(c, cx-dx, cy-dy, cx+dx, cy-dy, 0.65, color.RGBA{col.R, col.G, col.B, 175})
	drawSegAA(c, cx-dx, cy+dy, cx+dx, cy+dy, 0.65, color.RGBA{col.R, col.G, col.B, 175})
}

func drawCloudIcon(c *image.RGBA, cx, cy, s float64, col color.RGBA) {
	// Soft interior body fill
	FillRoundRect(c, int(cx-s*0.62), int(cy-s*0.18), int(s*1.24), int(s*0.60), int(s*0.28), color.RGBA{col.R, col.G, col.B, 42})
	// Crisp 3-lobe cloud outline + flat base
	drawArcFast(c, cx-s*0.42, cy+s*0.12, s*0.30, 1.5, math.Pi*0.5, math.Pi*0.98, col)
	drawArcFast(c, cx-s*0.02, cy-s*0.14, s*0.40, 1.5, math.Pi*0.98, math.Pi*1.02, col)
	drawArcFast(c, cx+s*0.40, cy+s*0.12, s*0.30, 1.5, -math.Pi*0.48, math.Pi*0.98, col)
	drawSegAA(c, cx-s*0.42, cy+s*0.42, cx+s*0.40, cy+s*0.42, 0.8, col)
}

func drawPhoneServerIcon(c *image.RGBA, cx, cy int, ledCol color.RGBA, elapsed float64) {
	pw, ph := 15, 22
	x, y := cx-pw/2, cy-ph/2
	DrawGlassCard(c, x, y, pw, ph, 4, color.RGBA{10, 18, 32, 235}, ColCyan)
	// Inner screen glow tint
	FillRoundRect(c, x+3, y+3, pw-6, ph-9, 2, color.RGBA{ledCol.R, ledCol.G, ledCol.B, 56})
	// Tiny pulsing server LED at chin
	pulse := uint8(140 + 115*(0.5+0.5*math.Sin(elapsed*4.0)))
	drawDotAA(c, float64(cx), float64(y+ph-3), 1.8, color.RGBA{ledCol.R, ledCol.G, ledCol.B, pulse})
}

type topologyLayout struct {
	lx, cx, rx int
	ny         int
	legendY    int
	divY       int
	rowBaseY   int
	rowStep    int
}

func calcTopologyLayout(fbW, gy int) topologyLayout {
	return topologyLayout{
		lx:       92,
		cx:       fbW / 2,
		rx:       fbW - 92,
		ny:       gy + 36,
		legendY:  gy + 74,
		divY:     gy + 86,
		rowBaseY: gy + 114,
		rowStep:  46,
	}
}

func (a *App) drawTopologyPipeline(c *image.RGBA, gy int, elapsed float64, si SysInfo, offline bool) {
	lay := calcTopologyLayout(a.fb.Width, gy)
	tunnelOk := si.SvcPanelTunnel && si.SvcAppsTunnel
	dualActive := !offline && tunnelOk && si.DirectIPv6Active && si.IPv6Global != ""

	wanCol := ColCyan
	midCol := ColCyan
	j5Col := bootEmerald
	legend := "CF TUNNEL ONLY"
	midGlow := a.glowCyan

	if offline {
		wanCol, midCol, j5Col = ColRose, ColRose, ColRose
		legend = "NO INTERNET"
		if si.WifiIP == "" && si.IPv6Global == "" {
			legend = "NO WI-FI"
		}
		midGlow = a.glowRose
	} else if !tunnelOk {
		wanCol, midCol, j5Col = ColAmber, ColAmber, ColRose
		legend = "TUNNEL DISCONNECTED"
		midGlow = a.glowAmber
	} else if dualActive {
		wanCol, midCol, j5Col = ColCyan, bootEmerald, bootEmerald
		legend = "IPv6 DIRECT  +  CF TUNNEL"
		midGlow = a.glowEmerald
	}

	// Node wells (left WAN Globe, right J5 Phone-Server)
	drawNodeWell := func(nx int, col color.RGBA) {
		drawArcFast(c, float64(nx), float64(lay.ny), 20, 1.5, 0, math.Pi*2, color.RGBA{col.R, col.G, col.B, 118})
		drawDotAA(c, float64(nx), float64(lay.ny), 18.8, color.RGBA{col.R, col.G, col.B, 22})
	}
	drawNodeWell(lay.lx, wanCol)
	drawNodeWell(lay.rx, j5Col)

	// Offline expanding radar ring on WAN globe
	if offline {
		ph := math.Mod(elapsed*0.55, 1.0)
		rad := 21.0 + ph*14.0
		al := uint8((1.0 - ph) * 145)
		drawArcFast(c, float64(lay.lx), float64(lay.ny), rad, 1.5, 0, math.Pi*2, color.RGBA{244, 63, 94, al})
	}

	pLx0 := float64(lay.lx + 22)
	pLx1 := float64(lay.cx - 29)
	pRx0 := float64(lay.cx + 29)
	pRx1 := float64(lay.rx - 22)
	midLX := (pLx0 + pLx1) / 2
	midRX := (pRx0 + pRx1) / 2
	fNy := float64(lay.ny)

	if dualActive {
		// Top lane: Direct IPv6 (emerald curved arc)
		emRail := color.RGBA{16, 185, 129, 86}
		drawQuadBezier(c, pLx0, fNy-5, midLX, fNy-26, pLx1, fNy-6, 0.9, emRail, false)
		drawQuadBezier(c, pRx0, fNy-6, midRX, fNy-26, pRx1, fNy-5, 0.9, emRail, false)
		tFast := math.Mod(elapsed*0.46, 1.0)
		drawCometOnQuad(c, pLx0, fNy-5, midLX, fNy-26, pLx1, fNy-6, tFast, bootEmerald, a.glowEmerald)
		drawCometOnQuad(c, pRx0, fNy-6, midRX, fNy-26, pRx1, fNy-5, math.Mod(tFast+0.48, 1.0), bootEmerald, a.glowEmerald)

		// Bottom lane: CF Tunnel (cyan curved arc — steady return/fallback flow)
		cyRail := color.RGBA{34, 211, 238, 72}
		drawQuadBezier(c, pLx0, fNy+5, midLX, fNy+26, pLx1, fNy+6, 0.85, cyRail, false)
		drawQuadBezier(c, pRx0, fNy+6, midRX, fNy+26, pRx1, fNy+5, 0.85, cyRail, false)
		tSlow := math.Mod(elapsed*0.32, 1.0)
		drawCometOnQuad(c, pRx1, fNy+5, midRX, fNy+26, pRx0, fNy+6, tSlow, bootCyan, a.glowCyan)
		drawCometOnQuad(c, pLx1, fNy+6, midLX, fNy+26, pLx0, fNy+5, math.Mod(tSlow+0.48, 1.0), bootCyan, a.glowCyan)
	} else if offline {
		dash := color.RGBA{244, 63, 94, 130}
		drawQuadBezier(c, pLx0, fNy, midLX, fNy, pLx1, fNy, 0.95, dash, true)
		drawQuadBezier(c, pRx0, fNy, midRX, fNy, pRx1, fNy, 0.95, dash, true)
	} else if !tunnelOk {
		// Left leg still reaches CF edge (amber); right leg broken (pulsing dashed rose + X)
		drawQuadBezier(c, pLx0, fNy, midLX, fNy, pLx1, fNy, 0.95, color.RGBA{245, 158, 11, 92}, false)
		drawCometOnQuad(c, pLx0, fNy, midLX, fNy, pLx1, fNy, math.Mod(elapsed*0.36, 1.0), ColAmber, a.glowAmber)
		blinkA := uint8(115 + 115*(0.5+0.5*math.Sin(elapsed*4.2)))
		drawQuadBezier(c, pRx0, fNy, midRX, fNy, pRx1, fNy, 0.95, color.RGBA{244, 63, 94, blinkA}, true)
		// Clear X break mark centered on right leg
		drawSegAA(c, midRX-6, fNy-6, midRX+6, fNy+6, 1.25, ColRose)
		drawSegAA(c, midRX+6, fNy-6, midRX-6, fNy+6, 1.25, ColRose)
	} else {
		// Single centered CF Tunnel arc (gentle subtle upward arch)
		cyRail := color.RGBA{34, 211, 238, 86}
		drawQuadBezier(c, pLx0, fNy, midLX, fNy-10, pLx1, fNy, 0.95, cyRail, false)
		drawQuadBezier(c, pRx0, fNy, midRX, fNy-10, pRx1, fNy, 0.95, cyRail, false)
		tMid := math.Mod(elapsed*0.42, 1.0)
		drawCometOnQuad(c, pLx0, fNy, midLX, fNy-10, pLx1, fNy, tMid, bootCyan, a.glowCyan)
		drawCometOnQuad(c, pRx0, fNy, midRX, fNy-10, pRx1, fNy, math.Mod(tMid+0.46, 1.0), bootCyan, a.glowCyan)
	}

	// Center Cloudflare Edge cloud pill
	if !offline {
		midGlow.blitAdd(c, lay.cx, lay.ny, 0.14)
	}
	DrawGlassCard(c, lay.cx-26, lay.ny-16, 52, 32, 16, color.RGBA{10, 20, 36, 240}, color.RGBA{midCol.R, midCol.G, midCol.B, 145})
	drawCloudIcon(c, float64(lay.cx), float64(lay.ny+1), 13.5, midCol)

	// Node glyphs drawn cleanly above wells
	drawGlobeIcon(c, float64(lay.lx), fNy, 10.5, wanCol)
	drawPhoneServerIcon(c, lay.rx, lay.ny, j5Col, elapsed)

	// Legend row below pipeline
	DrawTextCenter(c, lay.lx, lay.legendY, "WAN", 12, true, ColMuted)
	DrawTextCenter(c, lay.cx, lay.legendY, legend, 11, true, midCol)
	DrawTextCenter(c, lay.rx, lay.legendY, "J5", 12, true, bootCyan)

	// Tapping the live pipeline opens IPv6 & SIM WAN directly
	a.addHit(Rect{32, gy, a.fb.Width - 64, lay.divY - gy}, func() {
		a.requireUnlock(func() {
			a.openNetworkPage()
		})
	})
}
