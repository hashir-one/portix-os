package main

import (
	"fmt"
	"image"
	"image/color"
	"math"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

const bootStageFile = "/run/portixos-boot-stage"

type ptF struct{ x, y float64 }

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

func readBootStage() (float64, string) {
	b, err := os.ReadFile(bootStageFile)
	if err != nil {
		return 0.12, "Loading kernel modules..."
	}
	line := strings.TrimSpace(string(b))
	parts := strings.SplitN(line, "|", 2)
	if len(parts) == 2 {
		p, _ := strconv.ParseFloat(strings.TrimSpace(parts[0]), 64)
		return p / 100.0, strings.TrimSpace(parts[1])
	}
	return 0.5, line
}

func bakeBootBg(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	cx := float64(w) * 0.5
	cy := float64(h) * 0.34
	invMaxR := 1.0 / (float64(w) * 0.72)
	for y := 0; y < h; y++ {
		dy := float64(y) - cy
		dy2 := dy * dy
		off := y * img.Stride
		for x := 0; x < w; x++ {
			dx := float64(x) - cx
			d := math.Sqrt(dx*dx+dy2) * invMaxR
			g := 1.0 - d
			if g < 0 {
				g = 0
			}
			g = g * g * 0.22
			p := off + x*4
			img.Pix[p] = uint8(min(255, 5+int(g*46)))
			img.Pix[p+1] = uint8(min(255, 7+int(g*124)))
			img.Pix[p+2] = uint8(min(255, 13+int(g*255)))
			img.Pix[p+3] = 255
		}
	}
	return img
}

// bakeGlowSprite precomputes a radial glow alpha map once so per-frame glows use integer blit only.
type glowSprite struct {
	size  int
	alpha []uint8
	col   color.RGBA
}

func makeGlowSprite(radius int, c color.RGBA) *glowSprite {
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

	y0 := max(0, -by)
	y1 := min(g.size, dh-by)
	x0 := max(0, -bx)
	x1 := min(g.size, dw-bx)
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

// blitSpriteAlpha composites an RGBA overlay (e.g. baked hexagon or finished wordmark letters) onto dst.
func blitSpriteAlpha(dst, src *image.RGBA) {
	dw := dst.Bounds().Dx()
	dh := dst.Bounds().Dy()
	for y := 0; y < dh; y++ {
		off := y * dst.Stride
		for x := 0; x < dw; x++ {
			p := off + x*4
			a := uint32(src.Pix[p+3])
			if a == 0 {
				continue
			}
			if a == 255 {
				dst.Pix[p] = src.Pix[p]
				dst.Pix[p+1] = src.Pix[p+1]
				dst.Pix[p+2] = src.Pix[p+2]
				dst.Pix[p+3] = 255
				continue
			}
			inv := 255 - a
			dst.Pix[p] = uint8((uint32(src.Pix[p])*a + uint32(dst.Pix[p])*inv) >> 8)
			dst.Pix[p+1] = uint8((uint32(src.Pix[p+1])*a + uint32(dst.Pix[p+1])*inv) >> 8)
			dst.Pix[p+2] = uint8((uint32(src.Pix[p+2])*a + uint32(dst.Pix[p+2])*inv) >> 8)
			dst.Pix[p+3] = 255
		}
	}
}

// drawSegAA draws a fast anti-aliased round-capped line segment (no math.Hypot inside loop).
func drawSegAA(dst *image.RGBA, x0, y0, x1, y1, radius float64, c color.RGBA) {
	if c.A == 0 {
		return
	}
	pad := radius + 1.2
	bx0 := max(0, int(math.Floor(math.Min(x0, x1)-pad)))
	by0 := max(0, int(math.Floor(math.Min(y0, y1)-pad)))
	bx1 := min(dst.Bounds().Dx()-1, int(math.Ceil(math.Max(x0, x1)+pad)))
	by1 := min(dst.Bounds().Dy()-1, int(math.Ceil(math.Max(y0, y1)+pad)))
	dx, dy := x1-x0, y1-y0
	l2 := dx*dx + dy*dy
	invL2 := 0.0
	if l2 > 1e-6 {
		invL2 = 1.0 / l2
	}
	rOut := radius + 0.7
	rOut2 := rOut * rOut
	rIn := radius - 0.7
	if rIn < 0 {
		rIn = 0
	}
	rIn2 := rIn * rIn

	for py := by0; py <= by1; py++ {
		fy := float64(py)
		ry := fy - y0
		for px := bx0; px <= bx1; px++ {
			fx := float64(px)
			rx := fx - x0
			var d2 float64
			if invL2 == 0 {
				d2 = rx*rx + ry*ry
			} else {
				t := (rx*dx + ry*dy) * invL2
				if t < 0 {
					t = 0
				} else if t > 1 {
					t = 1
				}
				ex := rx - t*dx
				ey := ry - t*dy
				d2 = ex*ex + ey*ey
			}
			if d2 >= rOut2 {
				continue
			}
			if d2 <= rIn2 {
				blendPx(dst, px, py, c)
				continue
			}
			cov := rOut - math.Sqrt(d2)
			if cov > 1 {
				cov = 1
			}
			blendPx(dst, px, py, color.RGBA{c.R, c.G, c.B, uint8(float64(c.A) * cov)})
		}
	}
}

func drawDotAA(dst *image.RGBA, cx, cy, radius float64, c color.RGBA) {
	if c.A == 0 {
		return
	}
	pad := radius + 1.2
	bx0 := max(0, int(math.Floor(cx-pad)))
	by0 := max(0, int(math.Floor(cy-pad)))
	bx1 := min(dst.Bounds().Dx()-1, int(math.Ceil(cx+pad)))
	by1 := min(dst.Bounds().Dy()-1, int(math.Ceil(cy+pad)))
	rOut := radius + 0.65
	rOut2 := rOut * rOut
	rIn := radius - 0.65
	if rIn < 0 {
		rIn = 0
	}
	rIn2 := rIn * rIn
	for py := by0; py <= by1; py++ {
		dy := float64(py) - cy
		dy2 := dy * dy
		for px := bx0; px <= bx1; px++ {
			dx := float64(px) - cx
			d2 := dx*dx + dy2
			if d2 >= rOut2 {
				continue
			}
			if d2 <= rIn2 {
				blendPx(dst, px, py, c)
				continue
			}
			cov := rOut - math.Sqrt(d2)
			if cov > 1 {
				cov = 1
			}
			blendPx(dst, px, py, color.RGBA{c.R, c.G, c.B, uint8(float64(c.A) * cov)})
		}
	}
}

// drawArcFast samples points parametrically along the arc — ~1000x faster than full-bbox atan2/sqrt!
func drawArcFast(dst *image.RGBA, cx, cy, radius, thick, startAng, sweep float64, c color.RGBA) {
	if c.A == 0 || radius <= 0 || sweep <= 0 {
		return
	}
	// Step slightly smaller than 1.5 px so strokes stay continuous and smooth
	step := 1.4 / radius
	if step > 0.06 {
		step = 0.06
	}
	if step < 0.004 {
		step = 0.004
	}
	dotR := thick * 0.55
	for a := 0.0; a <= sweep; a += step {
		ang := startAng + a
		x := cx + math.Cos(ang)*radius
		y := cy + math.Sin(ang)*radius
		ix, iy := int(x), int(y)
		if dotR <= 1.25 {
			blendPx(dst, ix, iy, c)
			blendPx(dst, ix+1, iy, color.RGBA{c.R, c.G, c.B, c.A / 2})
			blendPx(dst, ix, iy+1, color.RGBA{c.R, c.G, c.B, c.A / 2})
		} else {
			blendPx(dst, ix, iy, c)
			blendPx(dst, ix-1, iy, c)
			blendPx(dst, ix+1, iy, c)
			blendPx(dst, ix, iy-1, c)
			blendPx(dst, ix, iy+1, c)
			ha := color.RGBA{c.R, c.G, c.B, uint8(int(c.A) * 3 / 5)}
			blendPx(dst, ix-1, iy-1, ha)
			blendPx(dst, ix+1, iy-1, ha)
			blendPx(dst, ix-1, iy+1, ha)
			blendPx(dst, ix+1, iy+1, ha)
		}
	}
}

func drawDashedArcFast(dst *image.RGBA, cx, cy, radius, thick, startAng, dashAng, gapAng float64, c color.RGBA) {
	period := dashAng + gapAng
	if period <= 0 {
		return
	}
	for a := 0.0; a < 2*math.Pi-0.01; a += period {
		sw := dashAng
		if a+sw > 2*math.Pi {
			sw = 2*math.Pi - a
		}
		drawArcFast(dst, cx, cy, radius, thick, startAng+a, sw, c)
	}
}

func drawPolylinePartial(dst *image.RGBA, pts []ptF, frac, radius float64, colFn func(t float64) color.RGBA) {
	if len(pts) < 2 || frac <= 0 {
		return
	}
	if frac > 1 {
		frac = 1
	}
	segLens := make([]float64, len(pts)-1)
	total := 0.0
	for i := 0; i < len(pts)-1; i++ {
		l := math.Hypot(pts[i+1].x-pts[i].x, pts[i+1].y-pts[i].y)
		segLens[i] = l
		total += l
	}
	if total <= 0 {
		return
	}
	target := total * frac
	acc := 0.0
	for i, l := range segLens {
		if acc >= target {
			break
		}
		remain := target - acc
		segFrac := 1.0
		if remain < l {
			segFrac = remain / l
		}
		x1 := pts[i].x + (pts[i+1].x-pts[i].x)*segFrac
		y1 := pts[i].y + (pts[i+1].y-pts[i].y)*segFrac
		tMid := (acc + l*segFrac*0.5) / total
		drawSegAA(dst, pts[i].x, pts[i].y, x1, y1, radius, colFn(tMid))
		acc += l
	}
}

func drawGradProgressBar(dst *image.RGBA, x, y, w, h int, pct float64, ready bool) {
	if pct < 0 {
		pct = 0
	}
	if pct > 1 {
		pct = 1
	}
	FillRoundRect(dst, x, y, w, h, h/2, bootTrack)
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

// buildWordmarkPaths returns exact scaled polyline paths for the user's SVG "PORTIX" wordmark.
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

// evaluateBootHealth derives truthful chip states (0=off, 1=warn/partial, 2=ok) and honest status text.
// Never reports "Online · <panelDom>" unless Wi-Fi/IPv6 has internet AND the panel tunnel /ready probe returns 200.
func evaluateBootHealth(wifiIP, ipv6Global, usbIP, panelDom string, internetOK, dockerUp, nginxUp, phpUp, tunnelSvcUp, tunnelReady, panelUp bool) (chips [5]int, status string, col color.RGBA, allHealthy bool) {
	hasWAN := wifiIP != "" || ipv6Global != ""
	if hasWAN && internetOK {
		chips[0] = 2
	} else if hasWAN || usbIP != "" {
		chips[0] = 1
	}
	if dockerUp {
		chips[1] = 2
	}
	if nginxUp && phpUp {
		chips[2] = 2
	} else if nginxUp || phpUp {
		chips[2] = 1
	}
	if tunnelSvcUp && internetOK && tunnelReady {
		chips[3] = 2
	} else if tunnelSvcUp {
		chips[3] = 1
	}
	if panelUp {
		chips[4] = 2
	}

	if hasWAN && internetOK && chips[3] == 2 && panelUp {
		if panelDom != "" {
			return chips, "Online · " + panelDom, bootEmerald, true
		}
		return chips, "Online · System ready", bootEmerald, true
	}
	if hasWAN && !internetOK {
		return chips, "Offline · No internet", ColAmber, false
	}
	if !hasWAN && usbIP != "" {
		return chips, "No Wi-Fi · USB " + usbIP, ColAmber, false
	}
	if !hasWAN {
		return chips, "No network · Local mode", ColRose, false
	}
	if chips[3] != 2 {
		return chips, "Ready · Tunnel offline", ColAmber, false
	}
	if !panelUp {
		return chips, "Started · Panel offline", ColAmber, false
	}
	return chips, "System ready", bootEmerald, false
}

// RunBootAnim renders the custom Portix OS gateway hexagon + data stream + wordmark + truthful checklist at ~30 FPS.
func RunBootAnim(fb *Framebuffer, demo bool) {
	fb.Wake(LoadUIPrefs().Brightness)
	w, h := fb.Width, fb.Height
	bg := bakeBootBg(w, h)
	// Keep a static layer where completed hex & wordmark strokes are stamped once (zero re-rasterizing!).
	staticCanvas := image.NewRGBA(image.Rect(0, 0, w, h))
	copy(staticCanvas.Pix, bg.Pix)

	cx := float64(w) * 0.5
	cy := float64(h) * 0.34
	s := float64(w) / 370.0

	// Precompute glow sprites ONCE (pure integer blitting per frame!).
	cyanGlow := makeGlowSprite(int(110*s), bootCyan)
	emGlow := makeGlowSprite(int(110*s), bootEmerald)
	ambGlow := makeGlowSprite(int(110*s), ColAmber)
	chipGlow := makeGlowSprite(18, bootEmerald)
	chipWarnGlow := makeGlowSprite(18, ColAmber)

	hexPts := []ptF{
		{cx + 0*s, cy - 58*s},
		{cx + 50*s, cy - 29*s},
		{cx + 50*s, cy + 29*s},
		{cx + 0*s, cy + 58*s},
		{cx - 50*s, cy + 29*s},
		{cx - 50*s, cy - 29*s},
		{cx + 0*s, cy - 58*s},
	}
	hexBaked := false

	coreChevron := []ptF{{cx - 20*s, cy - 20*s}, {cx, cy}, {cx - 20*s, cy + 20*s}}
	coreCursor := []ptF{{cx + 8*s, cy + 20*s}, {cx + 26*s, cy + 20*s}}

	wmScale := 1.50
	wmX := cx - (310*wmScale)/2
	wmY := cy + 126*s
	wmPaths := buildWordmarkPaths(wmX, wmY, wmScale)
	wmDelays := []float64{2.05, 2.24, 2.43, 2.72, 2.66, 2.86, 2.94, 3.12, 3.26}
	wmBaked := make([]bool, len(wmPaths))
	// Pre-bake version, codename & author footer onto staticCanvas once.
	ri := ReadReleaseInfo()
	bootTitle := "PORTIX OS " + formatVersionWithCodename(ri.Version, ri.Codename)
	if ri.PrettyName != "" {
		bootTitle = ri.PrettyName
	}
	DrawTextCenter(staticCanvas, int(cx), h-56, truncateText(bootTitle+"  •  by Muhammed Hashir M", w-40, 14, false), 14, false, bootVer)
	DrawTextCenter(staticCanvas, int(cx), h-32, "hashir.one  •  github.com/hashir-one/portix-os", 14, false, bootTag)
	if demo {
		DrawPill(staticCanvas, int(cx)-58, 34, "LIVE CHECK", 12, bootCyan, color.RGBA{34, 211, 238, 22}, color.RGBA{34, 211, 238, 86})
	}

	type streamDef struct{ cosA, sinA, delay float64 }
	streams := make([]streamDef, 12)
	for n := 0; n < 12; n++ {
		deg := float64(n*30 + (n%2)*11)
		ang := deg * math.Pi / 180.0
		streams[n] = streamDef{cosA: math.Cos(ang), sinA: math.Sin(ang), delay: 1.80 + float64((n*7)%12)*0.30}
	}

	chipLabels := []string{"Network", "Docker", "PHP", "Tunnel", "Panel"}
	previewSteps := []struct {
		t   float64
		pct float64
		msg string
	}{
		{0.0, 0.10, "Checking kernel & storage"},
		{1.3, 0.28, "Checking Wi-Fi & internet"},
		{2.8, 0.50, "Checking Docker Engine"},
		{4.1, 0.70, "Checking Nginx & PHP-FPM"},
		{5.4, 0.88, "Checking Cloudflare Tunnel"},
		{6.7, 1.00, "Checking Portix web panel"},
	}

	panelDom := ""
	if ph := parseTunnelHosts("/etc/portix/portix-panel.yml"); len(ph) > 0 {
		panelDom = ph[0]
	}

	// Background service poller so rc-service / network probes NEVER stall animation frames!
	var stMu sync.Mutex
	stagePct, stageMsg := readBootStage()
	var liveChips [5]int
	liveSummary := "Starting services..."
	liveSummaryCol := bootMuted
	liveHealthy := false
	liveChecked := false
	stopPoll := make(chan struct{})
	defer close(stopPoll)
	go func() {
		for {
			p, m := readBootStage()
			wifiIP := ifaceIPv4("wlan0")
			v6Glob := ifaceGlobalIPv6("wlan0")
			usbIP := ifaceIPv4("rndis0")
			if usbIP == "" {
				usbIP = ifaceIPv4("usb0")
			}
			internetOK := false
			if wifiIP != "" || v6Glob != "" {
				internetOK = checkInternetReachable()
			}
			dockerUp := isSvcActive("docker")
			nginxUp := isSvcActive("nginx")
			_, _, phpUp := detectActivePHP()
			tunSvc := isSvcActive("portix-panel-tunnel")
			tunReady := false
			if tunSvc && internetOK {
				tunReady = checkTunnelReadyHTTP("http://127.0.0.1:20241/ready")
			}
			panelUp := isSvcActive("portix")
			chips, sumTxt, sumCol, allOK := evaluateBootHealth(wifiIP, v6Glob, usbIP, panelDom, internetOK, dockerUp, nginxUp, phpUp, tunSvc, tunReady, panelUp)
			readyCnt := 0
			for _, st := range chips {
				if st == 2 {
					readyCnt++
				}
			}
			if !demo {
				if float64(readyCnt)/5.0 > p {
					p = float64(readyCnt) / 5.0
				}
				if panelUp && !internetOK && p < 0.85 && m != "" {
					// Stay truthful without hanging 45s on offline boots.
					p = math.Max(p, 0.88)
				}
				if allOK {
					p = 1.0
				}
			}
			stMu.Lock()
			stagePct, stageMsg, liveChips, liveSummary, liveSummaryCol, liveHealthy, liveChecked = p, m, chips, sumTxt, sumCol, allOK, true
			stMu.Unlock()
			select {
			case <-stopPoll:
				return
			case <-time.After(900 * time.Millisecond):
			}
		}
	}()

	start := time.Now()
	curPct := 0.04
	readyAt := -1.0
	tagBaked := false
	barW := int(float64(w) * 0.72)
	barX := (w - barW) / 2
	barY := int(float64(h) * 0.77)

	ticker := time.NewTicker(33 * time.Millisecond) // silky 30 fps target
	defer ticker.Stop()

	for range ticker.C {
		touchUIHeartbeat()
		elapsed := time.Since(start).Seconds()
		var targetPct float64
		var statusText string
		var chips [5]int
		var sumTxt string
		var sumCol color.RGBA
		var allOK, checked bool

		stMu.Lock()
		targetPct, statusText, chips, sumTxt, sumCol, allOK, checked = stagePct, stageMsg, liveChips, liveSummary, liveSummaryCol, liveHealthy, liveChecked
		stMu.Unlock()

		if demo {
			targetPct = 0.10
			statusText = "Checking kernel & storage"
			for _, st := range previewSteps {
				if elapsed >= st.t {
					targetPct = st.pct
					statusText = st.msg
				}
			}
		}

		curPct += (targetPct - curPct) * 0.075
		if targetPct >= 1.0 && curPct > 0.988 {
			curPct = 1.0
		}
		// Finish cleanly on healthy boot OR when panel is up / preview finishes (never fake green!).
		isFinished := (allOK && curPct >= 0.999) ||
			(demo && elapsed >= 7.6 && checked) ||
			(!demo && checked && curPct >= 0.88 && elapsed >= 11.5)
		if isFinished && readyAt < 0 {
			readyAt = elapsed
		}
		statusCol := bootMuted
		if isFinished && checked {
			statusText = sumTxt
			statusCol = sumCol
		} else if checked && !allOK && curPct >= 0.85 {
			statusText = sumTxt
			statusCol = sumCol
		}

		// Stamp completed wordmark strokes once onto staticCanvas so we never re-draw them.
		for i, pts := range wmPaths {
			if wmBaked[i] {
				continue
			}
			f := easeInOut((elapsed - wmDelays[i]) / 0.95)
			if f >= 1.0 {
				drawPolylinePartial(staticCanvas, pts, 1.0, 4.6, func(float64) color.RGBA { return bootWord })
				wmBaked[i] = true
			}
		}
		// Stamp completed hexagon stroke once onto staticCanvas.
		hexFrac := easeInOut((elapsed - 0.40) / 2.00)
		if !hexBaked && hexFrac >= 1.0 {
			drawPolylinePartial(staticCanvas, hexPts, 1.0, 5.8, func(t float64) color.RGBA {
				return lerpColor(bootBlue, bootCyan, t)
			})
			hexBaked = true
		}
		if !tagBaked && elapsed > 4.65 {
			DrawTextCenter(staticCanvas, int(cx), int(wmY+124), "P  O  C  K  E  T     S  E  R  V  E  R", 19, false, bootTag)
			tagBaked = true
		}

		// Fast base copy from pre-baked staticCanvas (zero background math!)
		copy(fb.Canvas.Pix, staticCanvas.Pix)

		// 1. Soft pulsing glow behind hexagon (integer blit!)
		glowAmt := 0.10 + 0.13*(0.5+0.5*math.Sin(elapsed*1.55))
		if isFinished && allOK {
			emGlow.blitAdd(fb.Canvas, int(cx), int(cy), 0.28)
		} else if isFinished && !allOK {
			ambGlow.blitAdd(fb.Canvas, int(cx), int(cy), 0.24)
		} else {
			cyanGlow.blitAdd(fb.Canvas, int(cx), int(cy), glowAmt)
		}

		// 2. Streaming data particles flying inward toward gateway
		for _, st := range streams {
			if elapsed < st.delay {
				continue
			}
			lt := math.Mod(elapsed-st.delay, 3.8) / 3.8
			dist := (220 - 122*lt) * s
			tail := dist + 42*s
			pa := math.Sin(lt * math.Pi) * 0.72
			drawSegAA(fb.Canvas, cx+st.cosA*tail, cy+st.sinA*tail, cx+st.cosA*dist, cy+st.sinA*dist, 1.25, color.RGBA{34, 211, 238, uint8(pa * 255)})
		}

		// 3. Fast parametric pulse ring + counter-rotating dashed tunnel rings
		ringAlpha := math.Min(0.65, elapsed/1.2*0.65)
		if elapsed > 2.4 && !isFinished {
			pt := math.Mod(elapsed-2.4, 3.6) / 3.6
			pr := (52 + pt*58) * s
			pa := (1.0 - pt) * 0.55
			drawArcFast(fb.Canvas, cx, cy, pr, 1.4, 0, math.Pi*2, color.RGBA{34, 211, 238, uint8(pa * 255)})
		}
		drawDashedArcFast(fb.Canvas, cx, cy, 88*s, 2.4, elapsed*0.36, 0.75, 0.45, color.RGBA{46, 124, 255, uint8(ringAlpha * 255)})
		drawDashedArcFast(fb.Canvas, cx, cy, 74*s, 2.4, -elapsed*0.52+0.4, 0.48, 0.36, color.RGBA{34, 211, 238, uint8(ringAlpha * 255)})

		// 4. Completion burst ring (emerald if fully healthy, amber if offline/degraded)
		if isFinished && readyAt >= 0 {
			bt := elapsed - readyAt
			if bt < 2.0 {
				u := bt / 2.0
				br := (55 + 68*cubicEaseOut(u)) * s
				ba := (1.0 - u) * 0.85
				bCol := bootEmerald
				if !allOK {
					bCol = ColAmber
				}
				drawArcFast(fb.Canvas, cx, cy, br, 2.6, 0, math.Pi*2, color.RGBA{bCol.R, bCol.G, bCol.B, uint8(ba * 255)})
			}
		}

		// 5. Partial hexagon draw-in while still animating
		if !hexBaked {
			drawPolylinePartial(fb.Canvas, hexPts, hexFrac, 5.8, func(t float64) color.RGBA {
				return lerpColor(bootBlue, bootCyan, t)
			})
		}

		// 6. Terminal prompt core `>_` (emerald only if fully healthy, amber if offline/degraded!)
		coreCol := color.RGBA{255, 255, 255, 255}
		if isFinished {
			if allOK {
				coreCol = bootEmerald
			} else {
				coreCol = ColAmber
			}
		}
		coreFrac := easeInOut((elapsed - 1.80) / 1.20)
		if coreFrac > 0 {
			drawPolylinePartial(fb.Canvas, coreChevron, math.Min(1, coreFrac*1.25), 6.0, func(float64) color.RGBA { return coreCol })
			if coreFrac > 0.55 {
				curF := (coreFrac - 0.55) / 0.45
				drawPolylinePartial(fb.Canvas, coreCursor, curF, 6.0, func(float64) color.RGBA { return coreCol })
			}
		}

		// 7. Orbiting gateway dots
		if elapsed > 1.9 {
			oa := math.Min(1.0, (elapsed-1.9)/0.9)
			oAng := elapsed * 0.95
			ox1, oy1 := cx+math.Cos(oAng)*88*s, cy+math.Sin(oAng)*88*s
			ox2, oy2 := cx+math.Cos(oAng+math.Pi)*88*s, cy+math.Sin(oAng+math.Pi)*88*s
			drawDotAA(fb.Canvas, ox1, oy1, 5.2, color.RGBA{34, 211, 238, uint8(oa * 255)})
			drawDotAA(fb.Canvas, ox2, oy2, 4.2, color.RGBA{46, 124, 255, uint8(oa * 255)})
		}

		// 8. Partial wordmark letters still drawing
		for i, pts := range wmPaths {
			if wmBaked[i] {
				continue
			}
			f := easeInOut((elapsed - wmDelays[i]) / 0.95)
			if f > 0 {
				drawPolylinePartial(fb.Canvas, pts, f, 4.6, func(float64) color.RGBA { return bootWord })
			}
		}

		// 9. Rising "POCKET SERVER" while fading in
		if !tagBaked && elapsed > 3.50 {
			ta := easeInOut((elapsed - 3.50) / 1.15)
			yOff := int((1.0 - ta) * 16)
			DrawTextCenter(fb.Canvas, int(cx), int(wmY+124)+yOff, "P  O  C  K  E  T     S  E  R  V  E  R", 19, false, color.RGBA{bootTag.R, bootTag.G, bootTag.B, uint8(ta * 255)})
		}

		// 10. Footer: progress bar, truthful status + pct, truthful 5 checklist chips
		if elapsed > 1.8 {
			barColorReady := isFinished && allOK
			drawGradProgressBar(fb.Canvas, barX, barY, barW, 5, curPct, barColorReady)
			if isFinished && !allOK {
				fw := int(float64(barW) * curPct)
				if fw > 0 {
					FillRoundRect(fb.Canvas, barX, barY, max(fw, 5), 5, 2, statusCol)
				}
			}

			DrawText(fb.Canvas, barX, barY+40, truncateText(statusText, barW-82, 20, false), 20, isFinished, statusCol)
			pctStr := fmt.Sprintf("%d%%", int(math.Round(curPct*100)))
			pw := MeasureText(pctStr, 20, true)
			DrawText(fb.Canvas, barX+barW-pw, barY+40, pctStr, 20, true, bootText)

			chipY := barY + 88
			stepW := barW / len(chipLabels)
			activeMarked := false
			for k, lbl := range chipLabels {
				ccx := barX + stepW*k + stepW/2
				dotCol := bootDotOff
				txtCol := bootDimChip
				stVal := chips[k]
				if checked && stVal == 2 {
					dotCol = bootEmerald
					txtCol = bootMuted
					chipGlow.blitAdd(fb.Canvas, ccx, chipY, 0.48)
				} else if checked && stVal == 1 {
					dotCol = ColAmber
					txtCol = ColAmber
					chipWarnGlow.blitAdd(fb.Canvas, ccx, chipY, 0.40)
				} else if !isFinished && !activeMarked && curPct >= 0.22 {
					activeMarked = true
					blink := 0.35 + 0.65*(0.5+0.5*math.Sin(elapsed*4.8))
					dotCol = color.RGBA{34, 211, 238, uint8(blink * 255)}
					txtCol = color.RGBA{207, 224, 255, 255}
				}
				drawDotAA(fb.Canvas, float64(ccx), float64(chipY), 7.0, dotCol)
				DrawTextCenter(fb.Canvas, ccx, chipY+32, lbl, 16, stVal == 2, txtCol)
			}
		}

		// Smooth eased fade-out exit
		exitT := 0.0
		if readyAt >= 0 && elapsed-readyAt > 1.8 {
			exitT = (elapsed - readyAt - 1.8) / 0.55
		}
		if exitT > 0 {
			FillDimOverlay(fb.Canvas, uint8(easeInOut(math.Min(1, exitT))*255))
		}

		fb.Present()

		if (readyAt >= 0 && elapsed-readyAt >= 2.35) || elapsed >= 38.0 {
			return
		}
	}
}

// RunPostUpdateAnim renders a smooth ~3.0s emerald upgrade celebration splash after an OTA update installs.
func RunPostUpdateAnim(fb *Framebuffer, info PostUpdateInfo, in *InputManager) {
	fb.Wake(LoadUIPrefs().Brightness)
	w, h := fb.Width, fb.Height
	cx, cy := float64(w)*0.5, float64(h)*0.39
	s := float64(w) / 360.0 * 0.58

	bg := bakeBootBg(w, h)
	staticLayer := image.NewRGBA(image.Rect(0, 0, w, h))
	copy(staticLayer.Pix, bg.Pix)

	hex := []ptF{
		{cx, cy - 72*s}, {cx + 62*s, cy - 36*s}, {cx + 62*s, cy + 36*s},
		{cx, cy + 72*s}, {cx - 62*s, cy + 36*s}, {cx - 62*s, cy - 36*s}, {cx, cy - 72*s},
	}
	drawPolylinePartial(staticLayer, hex, 1.0, 4.8, func(t float64) color.RGBA {
		return lerpColor(bootCyan, bootEmerald, t)
	})
	// Checkmark inside hexagon
	drawSegAA(staticLayer, cx-24*s, cy+2*s, cx-6*s, cy+20*s, 5.2, bootEmerald)
	drawSegAA(staticLayer, cx-6*s, cy+20*s, cx+28*s, cy-18*s, 5.2, bootEmerald)

	newLbl := formatVersionWithCodename(info.NewVersion, info.Codename)
	verTransition := newLbl
	if info.PrevVersion != "" && info.PrevVersion != info.NewVersion {
		verTransition = info.PrevVersion + "  →  " + newLbl
	}
	DrawTextCenter(staticLayer, int(cx), int(cy+118*s), "PortixOS Updated", 30, true, bootWord)
	pillW := MeasureText(verTransition, 18, true) + 34
	DrawPill(staticLayer, int(cx)-pillW/2, int(cy+138*s), verTransition, 18, bootEmerald, color.RGBA{16, 185, 129, 34}, color.RGBA{52, 211, 153, 120})
	DrawTextCenter(staticLayer, int(cx), int(cy+206*s), "All data, sites & services preserved", 17, false, bootMuted)
	DrawTextCenter(staticLayer, int(cx), h-52, "Tap anywhere to continue", 14, false, bootDimChip)

	emGlow := makeGlowSprite(int(130*s), bootEmerald)
	start := time.Now()
	ticker := time.NewTicker(33 * time.Millisecond)
	defer ticker.Stop()

	for now := range ticker.C {
		touchUIHeartbeat()
		elapsed := now.Sub(start).Seconds()
		if in != nil {
			select {
			case ev := <-in.Events:
				if ev.Kind == EventTap || ev.Kind == EventKeyHome || ev.Kind == EventKeyBack {
					if elapsed > 0.35 {
						FillDimOverlay(fb.Canvas, 255)
						fb.Present()
						return
					}
				}
			default:
			}
		}

		copy(fb.Canvas.Pix, staticLayer.Pix)
		breathe := 0.22 + 0.14*(0.5+0.5*math.Sin(elapsed*3.2))
		emGlow.blitAdd(fb.Canvas, int(cx), int(cy), breathe)
		if elapsed < 1.8 {
			u := elapsed / 1.8
			br := (68 + 86*cubicEaseOut(u)) * s
			ba := (1.0 - u) * 0.90
			drawArcFast(fb.Canvas, cx, cy, br, 2.8, 0, math.Pi*2, color.RGBA{52, 211, 153, uint8(ba * 255)})
		}
		drawDashedArcFast(fb.Canvas, cx, cy, 88*s, 2.4, elapsed*0.9, 0.72, 0.42, color.RGBA{52, 211, 153, 170})

		if elapsed < 0.40 {
			FillDimOverlay(fb.Canvas, uint8((1.0-cubicEaseOut(elapsed/0.40))*255))
		} else if elapsed > 2.45 {
			FillDimOverlay(fb.Canvas, uint8(easeInOut(math.Min(1, (elapsed-2.45)/0.55))*255))
		}
		fb.Present()
		if elapsed >= 3.0 {
			return
		}
	}
}

const shutdownStageFile = "/run/portixos-shutdown-stage"

func readShutdownStage() (float64, string) {
	b, err := os.ReadFile(shutdownStageFile)
	if err != nil {
		return 0.08, "Preparing shutdown..."
	}
	line := strings.TrimSpace(string(b))
	parts := strings.SplitN(line, "|", 2)
	if len(parts) == 2 {
		p, _ := strconv.ParseFloat(strings.TrimSpace(parts[0]), 64)
		return math.Max(0, math.Min(1, p/100.0)), strings.TrimSpace(parts[1])
	}
	return 0.5, line
}

// RunExitAnim renders a smooth reverse Hexagon Gateway splash for shutdown, reboot, or recovery.
func RunExitAnim(fb *Framebuffer, mode string) {
	fb.Wake(LoadUIPrefs().Brightness)
	w, h := fb.Width, fb.Height
	cx, cy := float64(w)*0.5, float64(h)*0.39
	s := float64(w) / 360.0 * 0.56

	accent := ColRose
	title := "Shutting down PortixOS"
	subDone := "Safe to power off"
	if mode == "reboot" {
		accent = bootCyan
		title = "Restarting PortixOS"
		subDone = "Restarting now..."
	} else if mode == "recovery" {
		accent = ColAmber
		title = "Entering TWRP Recovery"
		subDone = "Rebooting to recovery..."
	}

	bg := bakeBootBg(w, h)
	staticLayer := image.NewRGBA(image.Rect(0, 0, w, h))
	copy(staticLayer.Pix, bg.Pix)
	// Pre-bake static hexagon outline & title so each frame blits fast
	hex := []ptF{
		{cx, cy - 72*s}, {cx + 62*s, cy - 36*s}, {cx + 62*s, cy + 36*s},
		{cx, cy + 72*s}, {cx - 62*s, cy + 36*s}, {cx - 62*s, cy - 36*s}, {cx, cy - 72*s},
	}
	drawPolylinePartial(staticLayer, hex, 1.0, 4.0, func(t float64) color.RGBA {
		return lerpColor(color.RGBA{accent.R / 2, accent.G / 2, accent.B / 2, 210}, accent, t)
	})
	drawSegAA(staticLayer, cx-22*s, cy-21*s, cx-1*s, cy, 4.4, color.RGBA{241, 245, 249, 255})
	drawSegAA(staticLayer, cx-1*s, cy, cx-22*s, cy+21*s, 4.4, color.RGBA{241, 245, 249, 255})
	drawSegAA(staticLayer, cx+10*s, cy+21*s, cx+30*s, cy+21*s, 4.4, color.RGBA{241, 245, 249, 255})
	DrawTextCenter(staticLayer, int(cx), int(cy+118*s), title, 28, true, bootWord)
	DrawTextCenter(staticLayer, int(cx), int(cy+152*s), "P  O  C  K  E  T     S  E  R  V  E  R", 16, false, bootTag)
	DrawTextCenter(staticLayer, int(cx), h-36, "by Muhammed Hashir M  •  hashir.one", 14, false, bootVer)

	haloGlow := makeGlowSprite(int(120*s), accent)
	chipGlow := makeGlowSprite(22, accent)

	barW := min(w-120, 500)
	barX := (w - barW) / 2
	barY := int(float64(h) * 0.72)
	chipLabels := []string{"Tunnels", "Panel", "Docker", "DB", "Sync"}
	doneAt := []float64{0.18, 0.36, 0.56, 0.80, 0.96}

	start := time.Now()
	doneAtTime := -1.0
	curPct := 0.0
	targetPct := 0.08
	statusText := "Preparing shutdown..."
	lastPoll := time.Time{}

	ticker := time.NewTicker(33 * time.Millisecond)
	defer ticker.Stop()

	for now := range ticker.C {
		touchUIHeartbeat()
		elapsed := now.Sub(start).Seconds()
		if lastPoll.IsZero() || now.Sub(lastPoll) >= 180*time.Millisecond {
			lastPoll = now
			p, msg := readShutdownStage()
			if p > targetPct {
				targetPct = p
			}
			if msg != "" {
				statusText = msg
			}
		}
		curPct += (targetPct - curPct) * 0.20
		isDone := targetPct >= 0.99 && curPct >= 0.96
		if isDone && doneAtTime < 0 {
			doneAtTime = elapsed
			statusText = subDone
		}

		copy(fb.Canvas.Pix, staticLayer.Pix)
		breathe := 0.16 + 0.14*(0.5+0.5*math.Sin(elapsed*2.6))
		haloGlow.blitAdd(fb.Canvas, int(cx), int(cy), breathe)

		// Rotating outer arc
		drawDashedArcFast(fb.Canvas, cx, cy, 88*s, 3.0, elapsed*1.6, 0.75, 0.55, color.RGBA{accent.R, accent.G, accent.B, 175})
		drawArcFast(fb.Canvas, cx, cy, 88*s, 2.0, -math.Pi/2, curPct*2*math.Pi, accent)

		// Progress bar (tinted with mode accent)
		FillRoundRect(fb.Canvas, barX, barY, barW, 5, 2, bootTrack)
		fw := int(float64(barW) * curPct)
		if fw > 0 {
			FillRoundRect(fb.Canvas, barX, barY, max(fw, 5), 5, 2, accent)
		}

		DrawText(fb.Canvas, barX, barY+40, truncateText(statusText, barW-82, 20, false), 20, isDone, bootMuted)
		pctStr := fmt.Sprintf("%d%%", int(math.Round(curPct*100)))
		DrawText(fb.Canvas, barX+barW-MeasureText(pctStr, 20, true), barY+40, pctStr, 20, true, bootText)

		chipY := barY + 88
		stepW := barW / len(chipLabels)
		activeMarked := false
		for k, lbl := range chipLabels {
			ccx := barX + stepW*k + stepW/2
			done := curPct >= doneAt[k]
			dotCol := bootDotOff
			txtCol := bootDimChip
			if done {
				dotCol = accent
				txtCol = bootMuted
				chipGlow.blitAdd(fb.Canvas, ccx, chipY, 0.42)
			} else if !activeMarked {
				activeMarked = true
				blink := 0.35 + 0.65*(0.5+0.5*math.Sin(elapsed*5.2))
				dotCol = color.RGBA{accent.R, accent.G, accent.B, uint8(blink * 255)}
				txtCol = bootText
			}
			drawDotAA(fb.Canvas, float64(ccx), float64(chipY), 6.5, dotCol)
			DrawTextCenter(fb.Canvas, ccx, chipY+32, lbl, 16, done, txtCol)
		}

		if doneAtTime >= 0 {
			fade := (elapsed - doneAtTime - 0.55) / 0.75
			if fade > 0 {
				FillDimOverlay(fb.Canvas, uint8(easeInOut(math.Min(1, fade))*255))
			}
		}

		fb.Present()

		if doneAtTime >= 0 && elapsed-doneAtTime >= 1.35 {
			return
		}
		if elapsed >= 28.0 {
			return
		}
	}
}
