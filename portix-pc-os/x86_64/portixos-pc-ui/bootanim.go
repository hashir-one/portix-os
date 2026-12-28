package main

import (
	"fmt"
	"image"
	"image/color"
	"math"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Exact 1:1 widescreen port of PortixOS Mobile's bootanim.go (hexagon gateway +
// streaming particles + counter-rotating dashed rings + `>_` core + letter-by-letter
// PORTIX wordmark + gradient progress bar + 5 checklist chips + reverse exit splash).

const (
	bootStageFile     = "/run/portixos-boot-stage"
	shutdownStageFile = "/run/portixos-shutdown-stage"
)

var (
	bootBlue    = color.RGBA{46, 124, 255, 255}  // #2e7cff
	bootCyan    = color.RGBA{34, 211, 238, 255}  // #22d3ee
	bootEmerald = color.RGBA{52, 211, 153, 255}  // #34d399
	bootText    = color.RGBA{232, 238, 252, 255} // #e8eefc
	bootWord    = color.RGBA{244, 247, 255, 255} // #f4f7ff
	bootTag     = color.RGBA{127, 141, 176, 255} // #7f8db0
	bootMuted   = color.RGBA{141, 154, 189, 255} // #8d9abd
	bootDimChip = color.RGBA{74, 85, 122, 255}   // #4a557a
	bootVer     = color.RGBA{61, 72, 106, 255}   // #3d486a
	bootTrack   = color.RGBA{23, 32, 58, 255}    // #17203a
	bootDotOff  = color.RGBA{29, 39, 70, 255}    // #1d2746
)

func lerpColor(a, b color.RGBA, t float64) color.RGBA {
	if t <= 0 {
		return a
	}
	if t >= 1 {
		return b
	}
	return color.RGBA{
		R: uint8(float64(a.R) + (float64(b.R)-float64(a.R))*t),
		G: uint8(float64(a.G) + (float64(b.G)-float64(a.G))*t),
		B: uint8(float64(a.B) + (float64(b.B)-float64(a.B))*t),
		A: uint8(float64(a.A) + (float64(b.A)-float64(a.A))*t),
	}
}

func cubicEaseOut(t float64) float64 {
	if t <= 0 {
		return 0
	}
	if t >= 1 {
		return 1
	}
	u := 1 - t
	return 1 - u*u*u
}

func easeInOut(t float64) float64 {
	if t <= 0 {
		return 0
	}
	if t >= 1 {
		return 1
	}
	return t * t * (3 - 2*t)
}

type glowSprite struct {
	size  int
	alpha []uint8
	col   color.RGBA
}

func makeGlowSprite(radius int, c color.RGBA) *glowSprite {
	if radius < 4 {
		radius = 4
	}
	sz := radius * 2
	buf := make([]uint8, sz*sz)
	r := float64(radius)
	for y := 0; y < sz; y++ {
		dy := float64(y) - r
		for x := 0; x < sz; x++ {
			dx := float64(x) - r
			d := math.Sqrt(dx*dx + dy*dy)
			if d >= r {
				continue
			}
			t := 1.0 - d/r
			buf[y*sz+x] = uint8(t * t * 255)
		}
	}
	return &glowSprite{size: sz, alpha: buf, col: c}
}

func (g *glowSprite) blitAdd(dst *image.RGBA, cx, cy int, strength float64) {
	if strength <= 0.005 {
		return
	}
	scale := uint32(math.Min(1.0, strength) * 256)
	half := g.size / 2
	bx, by := cx-half, cy-half
	dw, dh := dst.Bounds().Dx(), dst.Bounds().Dy()
	cr, cg, cb := uint32(g.col.R), uint32(g.col.G), uint32(g.col.B)
	y0, y1 := max(0, -by), min(g.size, dh-by)
	x0, x1 := max(0, -bx), min(g.size, dw-bx)
	for sy := y0; sy < y1; sy++ {
		srow := sy * g.size
		drow := (by + sy) * dst.Stride
		for sx := x0; sx < x1; sx++ {
			a := (uint32(g.alpha[srow+sx]) * scale) >> 8
			if a == 0 {
				continue
			}
			inv := 255 - a
			p := drow + (bx+sx)*4
			dst.Pix[p] = uint8((cr*a + uint32(dst.Pix[p])*inv) >> 8)
			dst.Pix[p+1] = uint8((cg*a + uint32(dst.Pix[p+1])*inv) >> 8)
			dst.Pix[p+2] = uint8((cb*a + uint32(dst.Pix[p+2])*inv) >> 8)
		}
	}
}

func bakeBootBg(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	cx := float64(w) * 0.5
	cy := float64(h) * 0.34
	invMaxR := 1.0 / (float64(max(w, h)) * 0.65)
	for y := 0; y < h; y++ {
		dy := float64(y) - cy
		dy2 := dy * dy
		off := y * img.Stride
		for x := 0; x < w; x++ {
			dx := float64(x) - cx
			d := math.Sqrt(dx*dx+dy2) * invMaxR
			g := math.Max(0, 1.0-d)
			g = g * g * 0.24
			p := off + x*4
			img.Pix[p] = uint8(min(255, 5+int(g*46)))
			img.Pix[p+1] = uint8(min(255, 7+int(g*124)))
			img.Pix[p+2] = uint8(min(255, 13+int(g*255)))
			img.Pix[p+3] = 255
		}
	}
	return img
}

func drawGradProgressBar(dst *image.RGBA, x, y, w, h int, pct float64, ready bool) {
	if pct < 0 {
		pct = 0
	}
	if pct > 1 {
		pct = 1
	}
	fillRoundRect(dst, x, y, w, h, h/2, bootTrack)
	fw := int(float64(w) * pct)
	if fw <= 0 {
		return
	}
	if fw < h {
		fw = h
	}
	for px := 0; px < fw; px++ {
		t := float64(px) / float64(max(1, w))
		col := lerpColor(bootBlue, bootCyan, t)
		if ready {
			col = bootEmerald
		}
		for py := 0; py < h; py++ {
			blendPx(dst, x+px, y+py, col)
		}
	}
}

func buildWordmarkPaths(x0, y0, scale float64) [][]ptF {
	arcPts := func(cx, cy, r, a0, a1 float64, steps int) []ptF {
		pts := make([]ptF, 0, steps+1)
		for i := 0; i <= steps; i++ {
			a := a0 + (a1-a0)*float64(i)/float64(steps)
			pts = append(pts, ptF{x0 + (cx+r*math.Cos(a))*scale, y0 + (cy+r*math.Sin(a))*scale})
		}
		return pts
	}
	p := func(x, y float64) ptF { return ptF{x0 + x*scale, y0 + y*scale} }

	pathP := append([]ptF{p(0, 56), p(0, 0), p(24, 0)}, arcPts(24, 16, 16, -math.Pi/2, math.Pi/2, 10)...)
	pathP = append(pathP, p(0, 32))
	pathO := append(arcPts(82, 20, 20, -math.Pi/2, 0, 6), arcPts(82, 36, 20, 0, math.Pi, 12)...)
	pathO = append(pathO, arcPts(82, 20, 20, math.Pi, 1.5*math.Pi, 6)...)
	pathR1 := append([]ptF{p(124, 56), p(124, 0), p(148, 0)}, arcPts(148, 16, 16, -math.Pi/2, math.Pi/2, 10)...)
	pathR1 = append(pathR1, p(124, 32))
	pathR2 := []ptF{p(146, 32), p(164, 56)}
	pathT1 := []ptF{p(186, 0), p(226, 0)}
	pathT2 := []ptF{p(206, 0), p(206, 56)}
	pathI := []ptF{p(248, 0), p(248, 56)}
	pathX1 := []ptF{p(270, 0), p(310, 56)}
	pathX2 := []ptF{p(310, 0), p(270, 56)}
	return [][]ptF{pathP, pathO, pathR1, pathR2, pathT1, pathT2, pathI, pathX1, pathX2}
}

func readStageFile(path string, defPct float64, defMsg string) (float64, string) {
	b, err := os.ReadFile(path)
	if err != nil {
		return defPct, defMsg
	}
	line := strings.TrimSpace(string(b))
	parts := strings.SplitN(line, "|", 2)
	if len(parts) == 2 {
		p, _ := strconv.ParseFloat(strings.TrimSpace(parts[0]), 64)
		return math.Max(0, math.Min(1, p/100.0)), strings.TrimSpace(parts[1])
	}
	return 0.5, line
}

func isSvcActiveQuick(name string) bool {
	return exec.Command("rc-service", name, "status").Run() == nil
}

// RenderBootFrame renders a single static snapshot of the mobile hexagon gateway animation (for PNG tests).
func RenderBootFrame(fb *Framebuffer, frac float64, stage string, title string) {
	w, h := fb.Width, fb.Height
	copy(fb.Canvas.Pix, bakeBootBg(w, h).Pix)
	s := float64(min(w, h)) / 480.0
	cx, cy := float64(w)*0.5, float64(h)*0.33
	isReady := frac >= 0.99

	cyanGlow := makeGlowSprite(int(110*s), bootCyan)
	emGlow := makeGlowSprite(int(110*s), bootEmerald)
	if isReady {
		emGlow.blitAdd(fb.Canvas, int(cx), int(cy), 0.28)
	} else {
		cyanGlow.blitAdd(fb.Canvas, int(cx), int(cy), 0.22)
	}

	hexPts := []ptF{
		{cx, cy - 58*s}, {cx + 50*s, cy - 29*s}, {cx + 50*s, cy + 29*s},
		{cx, cy + 58*s}, {cx - 50*s, cy + 29*s}, {cx - 50*s, cy - 29*s}, {cx, cy - 58*s},
	}
	drawDashedArcFast(fb.Canvas, cx, cy, 88*s, 2.2, 0.4, 0.75, 0.45, color.RGBA{46, 124, 255, 165})
	drawDashedArcFast(fb.Canvas, cx, cy, 74*s, 2.2, -0.9, 0.48, 0.36, color.RGBA{34, 211, 238, 165})
	drawDotAA(fb.Canvas, cx+math.Cos(0.7)*88*s, cy+math.Sin(0.7)*88*s, 4.8, bootCyan)
	drawDotAA(fb.Canvas, cx+math.Cos(0.7+math.Pi)*88*s, cy+math.Sin(0.7+math.Pi)*88*s, 4.0, bootBlue)
	drawPolylinePartial(fb.Canvas, hexPts, math.Min(1, frac*1.4), 5.0, func(t float64) color.RGBA {
		return lerpColor(bootBlue, bootCyan, t)
	})

	coreCol := color.RGBA{255, 255, 255, 255}
	if isReady {
		coreCol = bootEmerald
	}
	drawPolylinePartial(fb.Canvas, []ptF{{cx - 20*s, cy - 20*s}, {cx, cy}, {cx - 20*s, cy + 20*s}}, 1, 5.2, func(float64) color.RGBA { return coreCol })
	drawPolylinePartial(fb.Canvas, []ptF{{cx + 8*s, cy + 20*s}, {cx + 26*s, cy + 20*s}}, 1, 5.2, func(float64) color.RGBA { return coreCol })

	wmScale := 0.86 * s
	wmX := cx - (310*wmScale)/2
	wmY := cy + 106*s
	for _, pts := range buildWordmarkPaths(wmX, wmY, wmScale) {
		drawPolylinePartial(fb.Canvas, pts, 1.0, 4.2, func(float64) color.RGBA { return bootWord })
	}
	drawTextCenter(fb.Canvas, int(cx), int(wmY+76*s), "S  E  R  V  E  R     O  S", 14, false, bootTag)

	barW := min(680, w*60/100)
	barX := (w - barW) / 2
	barY := int(float64(h) * 0.77)
	drawGradProgressBar(fb.Canvas, barX, barY, barW, 5, frac, isReady)
	drawText(fb.Canvas, barX, barY+32, truncateText(stage, barW-70, 15, false), 15, isReady, bootMuted)
	drawTextRight(fb.Canvas, barX+barW, barY+32, fmt.Sprintf("%d%%", int(math.Round(frac*100))), 15, true, bootText)

	chipLabels := []string{"Network", "Docker", "Web", "Tunnel", "Panel"}
	doneAt := []float64{0.35, 0.55, 0.72, 0.88, 0.99}
	stepW := barW / len(chipLabels)
	for k, lbl := range chipLabels {
		ccx := barX + stepW*k + stepW/2
		done := frac >= doneAt[k]
		dotCol, txtCol := bootDotOff, bootDimChip
		if done {
			dotCol, txtCol = bootEmerald, bootMuted
		}
		drawDotAA(fb.Canvas, float64(ccx), float64(barY+66), 6.0, dotCol)
		drawTextCenter(fb.Canvas, ccx, barY+90, lbl, 13, done, txtCol)
	}
	drawTextCenter(fb.Canvas, int(cx), h-36, "PORTIX OS PC  •  by Muhammed Hashir M  •  hashir.one", 12, false, bootVer)
	_ = title
}

// RunBootAnim plays the exact mobile PortixOS gateway hexagon animation on PC at ~30 FPS.
func RunBootAnim(fb *Framebuffer) {
	fb.SetCursorState(0, 0, false)
	w, h := fb.Width, fb.Height
	bg := bakeBootBg(w, h)
	staticCanvas := image.NewRGBA(image.Rect(0, 0, w, h))
	copy(staticCanvas.Pix, bg.Pix)

	s := float64(min(w, h)) / 480.0
	cx, cy := float64(w)*0.5, float64(h)*0.33

	cyanGlow := makeGlowSprite(int(110*s), bootCyan)
	emGlow := makeGlowSprite(int(110*s), bootEmerald)
	chipGlow := makeGlowSprite(16, bootEmerald)

	hexPts := []ptF{
		{cx, cy - 58*s}, {cx + 50*s, cy - 29*s}, {cx + 50*s, cy + 29*s},
		{cx, cy + 58*s}, {cx - 50*s, cy + 29*s}, {cx - 50*s, cy - 29*s}, {cx, cy - 58*s},
	}
	hexBaked := false
	coreChevron := []ptF{{cx - 20*s, cy - 20*s}, {cx, cy}, {cx - 20*s, cy + 20*s}}
	coreCursor := []ptF{{cx + 8*s, cy + 20*s}, {cx + 26*s, cy + 20*s}}

	wmScale := 0.86 * s
	wmX := cx - (310*wmScale)/2
	wmY := cy + 106*s
	wmPaths := buildWordmarkPaths(wmX, wmY, wmScale)
	wmDelays := []float64{1.25, 1.40, 1.55, 1.75, 1.70, 1.85, 1.92, 2.05, 2.18}
	wmBaked := make([]bool, len(wmPaths))
	tagBaked := false

	drawTextCenter(staticCanvas, int(cx), h-44, "PORTIX OS PC  •  by Muhammed Hashir M", 13, false, bootVer)
	drawTextCenter(staticCanvas, int(cx), h-24, "hashir.one  •  github.com/hashir-one/portix-os", 12, false, bootTag)

	type streamDef struct{ cosA, sinA, delay float64 }
	streams := make([]streamDef, 12)
	for n := 0; n < 12; n++ {
		ang := float64(n*30+(n%2)*11) * math.Pi / 180.0
		streams[n] = streamDef{cosA: math.Cos(ang), sinA: math.Sin(ang), delay: 0.90 + float64((n*7)%12)*0.22}
	}

	chipLabels := []string{"Network", "Docker", "Web", "Tunnel", "Panel"}
	doneAt := []float64{0.35, 0.55, 0.72, 0.88, 0.99}

	var stMu sync.Mutex
	stagePct, stageMsg := readStageFile(bootStageFile, 0.12, "Loading kernel & hardware drivers...")
	var liveStates [5]bool
	stopPoll := make(chan struct{})
	defer close(stopPoll)
	go func() {
		for {
			p, m := readStageFile(bootStageFile, 0.12, "Starting PortixOS PC services...")
			_, ip := readPrimaryIP()
			ls := [5]bool{
				ip != "Offline" && ip != "",
				isSvcActiveQuick("docker"),
				isSvcActiveQuick("php-fpm83") || isSvcActiveQuick("nginx"),
				isSvcActiveQuick("portix-panel-tunnel"),
				isSvcActiveQuick("portix"),
			}
			readyCnt := 0
			for _, ok := range ls {
				if ok {
					readyCnt++
				}
			}
			if float64(readyCnt)/5.0 > p {
				p = float64(readyCnt) / 5.0
			}
			if readyCnt == 5 {
				p = 1.0
			}
			stMu.Lock()
			stagePct, stageMsg, liveStates = p, m, ls
			stMu.Unlock()
			select {
			case <-stopPoll:
				return
			case <-time.After(650 * time.Millisecond):
			}
		}
	}()

	start := time.Now()
	curPct := 0.04
	readyAt := -1.0
	barW := min(680, w*60/100)
	barX := (w - barW) / 2
	barY := int(float64(h) * 0.77)

	ticker := time.NewTicker(33 * time.Millisecond)
	defer ticker.Stop()

	for range ticker.C {
		elapsed := time.Since(start).Seconds()
		stMu.Lock()
		targetPct, statusText, ls := stagePct, stageMsg, liveStates
		stMu.Unlock()

		// Play at least ~4.5s smoothly so the wordmark & rings finish cleanly
		if elapsed < 4.5 && targetPct > 0.92 {
			targetPct = 0.92
		}
		curPct += (targetPct - curPct) * 0.08
		if targetPct >= 1.0 && curPct > 0.985 {
			curPct = 1.0
		}
		isReady := curPct >= 0.999
		if isReady && readyAt < 0 {
			readyAt = elapsed
		}
		if isReady {
			statusText = "System ready"
		}

		for i, pts := range wmPaths {
			if wmBaked[i] {
				continue
			}
			if easeInOut((elapsed-wmDelays[i])/0.75) >= 1.0 {
				drawPolylinePartial(staticCanvas, pts, 1.0, 4.2, func(float64) color.RGBA { return bootWord })
				wmBaked[i] = true
			}
		}
		hexFrac := easeInOut((elapsed - 0.20) / 1.50)
		if !hexBaked && hexFrac >= 1.0 {
			drawPolylinePartial(staticCanvas, hexPts, 1.0, 5.0, func(t float64) color.RGBA {
				return lerpColor(bootBlue, bootCyan, t)
			})
			hexBaked = true
		}
		if !tagBaked && elapsed > 3.1 {
			drawTextCenter(staticCanvas, int(cx), int(wmY+76*s), "S  E  R  V  E  R     O  S", 14, false, bootTag)
			tagBaked = true
		}

		copy(fb.Canvas.Pix, staticCanvas.Pix)

		glowAmt := 0.12 + 0.14*(0.5+0.5*math.Sin(elapsed*1.8))
		if isReady {
			emGlow.blitAdd(fb.Canvas, int(cx), int(cy), 0.30)
		} else {
			cyanGlow.blitAdd(fb.Canvas, int(cx), int(cy), glowAmt)
		}

		for _, st := range streams {
			if elapsed < st.delay {
				continue
			}
			lt := math.Mod(elapsed-st.delay, 3.2) / 3.2
			dist := (220 - 122*lt) * s
			tail := dist + 38*s
			pa := math.Sin(lt*math.Pi) * 0.72
			drawSegAA(fb.Canvas, cx+st.cosA*tail, cy+st.sinA*tail, cx+st.cosA*dist, cy+st.sinA*dist, 1.25, color.RGBA{34, 211, 238, uint8(pa * 255)})
		}

		ringAlpha := math.Min(0.68, elapsed/1.0*0.68)
		if elapsed > 1.4 && !isReady {
			pt := math.Mod(elapsed-1.4, 3.2) / 3.2
			drawArcFast(fb.Canvas, cx, cy, (52+pt*58)*s, 1.4, 0, math.Pi*2, color.RGBA{34, 211, 238, uint8((1.0 - pt) * 0.55 * 255)})
		}
		drawDashedArcFast(fb.Canvas, cx, cy, 88*s, 2.2, elapsed*0.42, 0.75, 0.45, color.RGBA{46, 124, 255, uint8(ringAlpha * 255)})
		drawDashedArcFast(fb.Canvas, cx, cy, 74*s, 2.2, -elapsed*0.58+0.4, 0.48, 0.36, color.RGBA{34, 211, 238, uint8(ringAlpha * 255)})

		if isReady && readyAt >= 0 {
			bt := elapsed - readyAt
			if bt < 1.6 {
				u := bt / 1.6
				drawArcFast(fb.Canvas, cx, cy, (55+68*cubicEaseOut(u))*s, 2.6, 0, math.Pi*2, color.RGBA{52, 211, 153, uint8((1.0 - u) * 0.85 * 255)})
			}
		}

		if !hexBaked {
			drawPolylinePartial(fb.Canvas, hexPts, hexFrac, 5.0, func(t float64) color.RGBA {
				return lerpColor(bootBlue, bootCyan, t)
			})
		}

		coreCol := color.RGBA{255, 255, 255, 255}
		if isReady {
			coreCol = bootEmerald
		}
		coreFrac := easeInOut((elapsed - 1.1) / 0.9)
		if coreFrac > 0 {
			drawPolylinePartial(fb.Canvas, coreChevron, math.Min(1, coreFrac*1.25), 5.2, func(float64) color.RGBA { return coreCol })
			if coreFrac > 0.55 {
				drawPolylinePartial(fb.Canvas, coreCursor, (coreFrac-0.55)/0.45, 5.2, func(float64) color.RGBA { return coreCol })
			}
		}

		if elapsed > 1.2 {
			oa := math.Min(1.0, (elapsed-1.2)/0.8)
			oAng := elapsed * 1.05
			drawDotAA(fb.Canvas, cx+math.Cos(oAng)*88*s, cy+math.Sin(oAng)*88*s, 4.8, color.RGBA{34, 211, 238, uint8(oa * 255)})
			drawDotAA(fb.Canvas, cx+math.Cos(oAng+math.Pi)*88*s, cy+math.Sin(oAng+math.Pi)*88*s, 4.0, color.RGBA{46, 124, 255, uint8(oa * 255)})
		}

		for i, pts := range wmPaths {
			if wmBaked[i] {
				continue
			}
			f := easeInOut((elapsed - wmDelays[i]) / 0.75)
			if f > 0 {
				drawPolylinePartial(fb.Canvas, pts, f, 4.2, func(float64) color.RGBA { return bootWord })
			}
		}

		if !tagBaked && elapsed > 2.2 {
			ta := easeInOut((elapsed - 2.2) / 0.9)
			yOff := int((1.0 - ta) * 14)
			drawTextCenter(fb.Canvas, int(cx), int(wmY+76*s)+yOff, "S  E  R  V  E  R     O  S", 14, false, color.RGBA{bootTag.R, bootTag.G, bootTag.B, uint8(ta * 255)})
		}

		if elapsed > 0.9 {
			drawGradProgressBar(fb.Canvas, barX, barY, barW, 5, curPct, isReady)
			stCol := bootMuted
			if isReady {
				stCol = bootEmerald
			}
			drawText(fb.Canvas, barX, barY+32, truncateText(statusText, barW-70, 15, false), 15, isReady, stCol)
			drawTextRight(fb.Canvas, barX+barW, barY+32, fmt.Sprintf("%d%%", int(math.Round(curPct*100))), 15, true, bootText)

			stepW := barW / len(chipLabels)
			activeMarked := false
			for k, lbl := range chipLabels {
				ccx := barX + stepW*k + stepW/2
				done := curPct >= doneAt[k] || ls[k]
				dotCol, txtCol := bootDotOff, bootDimChip
				if done {
					dotCol, txtCol = bootEmerald, bootMuted
					chipGlow.blitAdd(fb.Canvas, ccx, barY+66, 0.45)
				} else if !activeMarked && curPct >= 0.16 {
					activeMarked = true
					blink := 0.35 + 0.65*(0.5+0.5*math.Sin(elapsed*4.8))
					dotCol = color.RGBA{34, 211, 238, uint8(blink * 255)}
					txtCol = color.RGBA{207, 224, 255, 255}
				}
				drawDotAA(fb.Canvas, float64(ccx), float64(barY+66), 6.0, dotCol)
				drawTextCenter(fb.Canvas, ccx, barY+90, lbl, 13, done, txtCol)
			}
		}

		if readyAt >= 0 && elapsed-readyAt > 1.2 {
			fade := (elapsed - readyAt - 1.2) / 0.70
			FillDimOverlay(fb.Canvas, uint8(easeInOut(math.Min(1, fade))*255))
		}

		fb.Present()

		if (readyAt >= 0 && elapsed-readyAt >= 1.95) || elapsed >= 22.0 {
			return
		}
	}
}

// RunExitAnim plays the matching mobile reverse Hexagon Gateway splash for reboot or shutdown.
func RunExitAnim(fb *Framebuffer, mode string) {
	fb.SetCursorState(0, 0, false)
	w, h := fb.Width, fb.Height
	s := float64(min(w, h)) / 480.0
	cx, cy := float64(w)*0.5, float64(h)*0.36

	accent := ColRose
	title := "Shutting down PortixOS PC"
	subDone := "Safe to power off"
	if mode == "reboot" {
		accent = bootCyan
		title = "Restarting PortixOS PC"
		subDone = "Restarting now..."
	}

	staticLayer := image.NewRGBA(image.Rect(0, 0, w, h))
	copy(staticLayer.Pix, bakeBootBg(w, h).Pix)
	hex := []ptF{
		{cx, cy - 58*s}, {cx + 50*s, cy - 29*s}, {cx + 50*s, cy + 29*s},
		{cx, cy + 58*s}, {cx - 50*s, cy + 29*s}, {cx - 50*s, cy - 29*s}, {cx, cy - 58*s},
	}
	drawPolylinePartial(staticLayer, hex, 1.0, 4.4, func(t float64) color.RGBA {
		return lerpColor(color.RGBA{accent.R / 2, accent.G / 2, accent.B / 2, 220}, accent, t)
	})
	drawSegAA(staticLayer, cx-20*s, cy-20*s, cx, cy, 4.4, ColText)
	drawSegAA(staticLayer, cx, cy, cx-20*s, cy+20*s, 4.4, ColText)
	drawSegAA(staticLayer, cx+8*s, cy+20*s, cx+26*s, cy+20*s, 4.4, ColText)
	drawTextCenter(staticLayer, int(cx), int(cy+102*s), title, 24, true, bootWord)
	drawTextCenter(staticLayer, int(cx), int(cy+128*s), "S  E  R  V  E  R     O  S", 13, false, bootTag)
	drawTextCenter(staticLayer, int(cx), h-28, "by Muhammed Hashir M  •  hashir.one", 12, false, bootVer)

	haloGlow := makeGlowSprite(int(105*s), accent)
	chipGlow := makeGlowSprite(16, accent)

	barW := min(620, w*55/100)
	barX := (w - barW) / 2
	barY := int(float64(h) * 0.72)
	chipLabels := []string{"Tunnels", "Panel", "Docker", "DB", "Sync"}
	doneAt := []float64{0.18, 0.36, 0.56, 0.80, 0.96}

	start := time.Now()
	ticker := time.NewTicker(33 * time.Millisecond)
	defer ticker.Stop()

	for now := range ticker.C {
		elapsed := now.Sub(start).Seconds()
		curPct := math.Min(1.0, elapsed/1.8)
		msg := "Stopping services & syncing disks..."
		if p, m := readStageFile(shutdownStageFile, 0, ""); p > curPct {
			curPct = p
			if m != "" {
				msg = m
			}
		}
		if curPct >= 0.99 {
			msg = subDone
		}

		copy(fb.Canvas.Pix, staticLayer.Pix)
		haloGlow.blitAdd(fb.Canvas, int(cx), int(cy), 0.16+0.14*(0.5+0.5*math.Sin(elapsed*3.0)))
		drawDashedArcFast(fb.Canvas, cx, cy, 80*s, 2.6, elapsed*1.8, 0.75, 0.55, color.RGBA{accent.R, accent.G, accent.B, 175})
		drawArcFast(fb.Canvas, cx, cy, 80*s, 2.0, -math.Pi/2, curPct*2*math.Pi, accent)

		fillRoundRect(fb.Canvas, barX, barY, barW, 5, 2, bootTrack)
		fw := int(float64(barW) * curPct)
		if fw > 0 {
			fillRoundRect(fb.Canvas, barX, barY, max(fw, 5), 5, 2, accent)
		}
		drawText(fb.Canvas, barX, barY+32, msg, 15, curPct >= 0.99, bootMuted)
		drawTextRight(fb.Canvas, barX+barW, barY+32, fmt.Sprintf("%d%%", int(math.Round(curPct*100))), 15, true, bootText)

		stepW := barW / len(chipLabels)
		for k, lbl := range chipLabels {
			ccx := barX + stepW*k + stepW/2
			done := curPct >= doneAt[k]
			dotCol, txtCol := bootDotOff, bootDimChip
			if done {
				dotCol, txtCol = accent, bootMuted
				chipGlow.blitAdd(fb.Canvas, ccx, barY+66, 0.42)
			}
			drawDotAA(fb.Canvas, float64(ccx), float64(barY+66), 6.0, dotCol)
			drawTextCenter(fb.Canvas, ccx, barY+90, lbl, 13, done, txtCol)
		}

		if elapsed > 1.75 {
			fade := (elapsed - 1.75) / 0.55
			FillDimOverlay(fb.Canvas, uint8(easeInOut(math.Min(1, fade))*255))
		}
		fb.Present()
		if elapsed >= 2.35 {
			if mode == "shutdown" {
				fb.Sleep()
			}
			return
		}
	}
}
