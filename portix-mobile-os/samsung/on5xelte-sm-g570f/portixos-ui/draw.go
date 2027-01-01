package main

import (
	"embed"
	"image"
	"image/color"
	"math"
	"strings"
	"sync"

	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
)

//go:embed fonts/DejaVuSans.ttf fonts/DejaVuSans-Bold.ttf
var fontFS embed.FS

// Obsidian Liquid Glass palette (RGBA byte order verified on SM-G570F decon_7570!)
var (
	ColBg        = color.RGBA{6, 9, 15, 255}      // #06090f
	ColSurface   = color.RGBA{13, 21, 36, 225}    // frosted glass fill
	ColSurfaceHi = color.RGBA{22, 34, 56, 240}    // elevated glass
	ColBorder    = color.RGBA{56, 189, 248, 52}   // subtle cyan hairline
	ColBorderDim = color.RGBA{148, 163, 184, 42}  // neutral glass hairline
	ColCyan      = color.RGBA{56, 189, 248, 255}  // #38bdf8
	ColCyanDark  = color.RGBA{14, 116, 178, 255}
	ColEmerald   = color.RGBA{16, 185, 129, 255}  // #10b981
	ColAmber     = color.RGBA{245, 158, 11, 255}  // #f59e0b
	ColRose      = color.RGBA{244, 63, 94, 255}   // #f43f5e
	ColText      = color.RGBA{241, 245, 249, 255} // #f1f5f9
	ColMuted     = color.RGBA{148, 163, 184, 255} // #94a3b8
	ColDim       = color.RGBA{100, 116, 139, 255} // #64748b
)

type fontKey struct {
	bold bool
	size int
}

type FontStore struct {
	mu      sync.Mutex
	regular *opentype.Font
	bold    *opentype.Font
	faces   map[fontKey]font.Face
}

var Fonts = loadFonts()

func loadFonts() *FontStore {
	regB, _ := fontFS.ReadFile("fonts/DejaVuSans.ttf")
	boldB, _ := fontFS.ReadFile("fonts/DejaVuSans-Bold.ttf")
	reg, _ := opentype.Parse(regB)
	bold, _ := opentype.Parse(boldB)
	return &FontStore{regular: reg, bold: bold, faces: make(map[fontKey]font.Face)}
}

func (fs *FontStore) Face(size int, bold bool) font.Face {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	k := fontKey{bold: bold, size: size}
	if f, ok := fs.faces[k]; ok {
		return f
	}
	src := fs.regular
	if bold && fs.bold != nil {
		src = fs.bold
	}
	face, err := opentype.NewFace(src, &opentype.FaceOptions{
		Size:    float64(size),
		DPI:     72,
		Hinting: font.HintingNone,
	})
	if err != nil {
		return nil
	}
	fs.faces[k] = face
	return face
}

func blendPx(dst *image.RGBA, x, y int, c color.RGBA) {
	if x < 0 || y < 0 || x >= dst.Bounds().Dx() || y >= dst.Bounds().Dy() || c.A == 0 {
		return
	}
	off := y*dst.Stride + x*4
	if c.A >= 253 {
		dst.Pix[off] = c.R
		dst.Pix[off+1] = c.G
		dst.Pix[off+2] = c.B
		dst.Pix[off+3] = 255
		return
	}
	a := uint32(c.A)
	inv := 255 - a
	r := uint32(c.R)*a + uint32(dst.Pix[off])*inv
	g := uint32(c.G)*a + uint32(dst.Pix[off+1])*inv
	b := uint32(c.B)*a + uint32(dst.Pix[off+2])*inv
	dst.Pix[off] = uint8((r + 1 + (r >> 8)) >> 8)
	dst.Pix[off+1] = uint8((g + 1 + (g >> 8)) >> 8)
	dst.Pix[off+2] = uint8((b + 1 + (b >> 8)) >> 8)
	dst.Pix[off+3] = 255
}

// blendSpan fills a horizontal slice of pixels with zero per-pixel bounds checks or divisions.
func blendSpan(pix []byte, startOff, count int, c color.RGBA) {
	if count <= 0 || c.A == 0 {
		return
	}
	row := pix[startOff : startOff+count*4]
	if c.A >= 253 {
		cr, cg, cb := c.R, c.G, c.B
		for i := 0; i < len(row); i += 4 {
			row[i] = cr
			row[i+1] = cg
			row[i+2] = cb
			row[i+3] = 255
		}
		return
	}
	a := uint32(c.A)
	inv := 255 - a
	ra := uint32(c.R) * a
	ga := uint32(c.G) * a
	ba := uint32(c.B) * a
	for i := 0; i < len(row); i += 4 {
		r := ra + uint32(row[i])*inv
		g := ga + uint32(row[i+1])*inv
		b := ba + uint32(row[i+2])*inv
		row[i] = uint8((r + 1 + (r >> 8)) >> 8)
		row[i+1] = uint8((g + 1 + (g >> 8)) >> 8)
		row[i+2] = uint8((b + 1 + (b >> 8)) >> 8)
		row[i+3] = 255
	}
}

func BakeObsidianBg(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	cx1, cy1 := float64(w)*0.22, float64(h)*0.08
	cx2, cy2 := float64(w)*0.78, float64(h)*0.12
	cx3, cy3 := float64(w)*0.50, float64(h)*0.96
	invW := 1.0 / float64(w)
	for y := 0; y < h; y++ {
		dy1, dy2, dy3 := float64(y)-cy1, float64(y)-cy2, float64(y)-cy3
		off := y * img.Stride
		for x := 0; x < w; x++ {
			dx1, dx2, dx3 := float64(x)-cx1, float64(x)-cx2, float64(x)-cx3
			d1 := math.Sqrt(dx1*dx1+dy1*dy1) * invW
			g1 := math.Max(0, 1.0-d1*1.35)
			g1 *= g1 * 0.16

			d2 := math.Sqrt(dx2*dx2+dy2*dy2) * invW
			g2 := math.Max(0, 1.0-d2*1.45)
			g2 *= g2 * 0.13

			d3 := math.Sqrt(dx3*dx3+dy3*dy3) * invW
			g3 := math.Max(0, 1.0-d3*1.25)
			g3 *= g3 * 0.07

			p := off + x*4
			img.Pix[p] = uint8(min(255, 5+int(g1*46+g2*34+g3*16)))
			img.Pix[p+1] = uint8(min(255, 7+int(g1*124+g2*211+g3*185)))
			img.Pix[p+2] = uint8(min(255, 12+int(g1*255+g2*238+g3*129)))
			img.Pix[p+3] = 255
		}
	}
	return img
}

func roundRectInset(py, y, h, rad int, r2 float64) int {
	if rad <= 0 {
		return 0
	}
	var dy float64
	if py < y+rad {
		dy = float64((y + rad) - py)
	} else if py >= y+h-rad {
		dy = float64(py - (y + h - rad - 1))
	} else {
		return 0
	}
	rem := r2 - dy*dy
	if rem <= 0 {
		return rad
	}
	ins := rad - int(math.Sqrt(rem)+0.5)
	if ins < 0 {
		return 0
	}
	return ins
}

func FillRoundRect(dst *image.RGBA, x, y, w, h, rad int, c color.RGBA) {
	if w <= 0 || h <= 0 || c.A == 0 {
		return
	}
	if rad > w/2 {
		rad = w / 2
	}
	if rad > h/2 {
		rad = h / 2
	}
	bounds := dst.Bounds()
	dw, dh := bounds.Dx(), bounds.Dy()
	y0 := max(y, 0)
	y1 := min(y+h, dh)
	r2 := float64(rad * rad)
	for py := y0; py < y1; py++ {
		ins := roundRectInset(py, y, h, rad, r2)
		lx := max(x+ins, 0)
		rx := min(x+w-ins, dw)
		if rx > lx {
			blendSpan(dst.Pix, py*dst.Stride+lx*4, rx-lx, c)
		}
	}
}

// DrawGlassCard fills the interior once and draws only the 1px rounded border rim (>2x faster than double FillRoundRect).
func DrawGlassCard(dst *image.RGBA, x, y, w, h, rad int, fill, border color.RGBA) {
	if w <= 2 || h <= 2 {
		return
	}
	if rad > w/2 {
		rad = w / 2
	}
	if rad > h/2 {
		rad = h / 2
	}
	FillRoundRect(dst, x+1, y+1, w-2, h-2, max(1, rad-1), fill)
	if border.A > 0 {
		bounds := dst.Bounds()
		dw, dh := bounds.Dx(), bounds.Dy()
		y0 := max(y, 0)
		y1 := min(y+h, dh)
		r2 := float64(rad * rad)
		rIn := max(0, rad-1)
		rIn2 := float64(rIn * rIn)
		for py := y0; py < y1; py++ {
			outIns := roundRectInset(py, y, h, rad, r2)
			olx := x + outIns
			orx := x + w - outIns
			if py == y || py == y+h-1 {
				lx := max(olx, 0)
				rx := min(orx, dw)
				if rx > lx {
					blendSpan(dst.Pix, py*dst.Stride+lx*4, rx-lx, border)
				}
				continue
			}
			inIns := roundRectInset(py, y+1, h-2, rIn, rIn2)
			ilx := x + 1 + inIns
			irx := x + w - 1 - inIns
			// Left rim segment
			lx0, lx1 := max(olx, 0), min(ilx, dw)
			if lx1 > lx0 {
				blendSpan(dst.Pix, py*dst.Stride+lx0*4, lx1-lx0, border)
			}
			// Right rim segment
			rx0, rx1 := max(irx, 0), min(orx, dw)
			if rx1 > rx0 {
				blendSpan(dst.Pix, py*dst.Stride+rx0*4, rx1-rx0, border)
			}
		}
	}
	// Subtle specular top highlight
	top := color.RGBA{255, 255, 255, 26}
	if y+1 >= 0 && y+1 < dst.Bounds().Dy() {
		lx := max(x+rad, 0)
		rx := min(x+w-rad, dst.Bounds().Dx())
		if rx > lx {
			blendSpan(dst.Pix, (y+1)*dst.Stride+lx*4, rx-lx, top)
		}
	}
}

func DrawCircleGlow(dst *image.RGBA, cx, cy int, radius float64, c color.RGBA, maxAlpha float64) {
	x0 := max(0, cx-int(radius))
	y0 := max(0, cy-int(radius))
	x1 := min(dst.Bounds().Dx(), cx+int(radius)+1)
	y1 := min(dst.Bounds().Dy(), cy+int(radius)+1)
	for py := y0; py < y1; py++ {
		for px := x0; px < x1; px++ {
			dx, dy := float64(px-cx), float64(py-cy)
			d := math.Sqrt(dx*dx + dy*dy)
			if d >= radius {
				continue
			}
			t := 1.0 - d/radius
			a := uint8(t * t * maxAlpha * 255)
			if a > 0 {
				blendPx(dst, px, py, color.RGBA{c.R, c.G, c.B, a})
			}
		}
	}
}

func DrawArc(dst *image.RGBA, cx, cy int, radius, thick, startAng, sweep float64, c color.RGBA) {
	pad := radius + thick + 2
	x0 := max(0, cx-int(pad))
	y0 := max(0, cy-int(pad))
	x1 := min(dst.Bounds().Dx(), cx+int(pad)+1)
	y1 := min(dst.Bounds().Dy(), cy+int(pad)+1)
	half := thick / 2
	for py := y0; py < y1; py++ {
		for px := x0; px < x1; px++ {
			dx, dy := float64(px-cx), float64(py-cy)
			d := math.Sqrt(dx*dx + dy*dy)
			if math.Abs(d-radius) > half+1 {
				continue
			}
			ang := math.Atan2(dy, dx)
			rel := math.Mod(ang-startAng+4*math.Pi, 2*math.Pi)
			if rel > sweep {
				continue
			}
			edge := half + 0.7 - math.Abs(d-radius)
			if edge <= 0 {
				continue
			}
			a := math.Min(1.0, edge)
			blendPx(dst, px, py, color.RGBA{c.R, c.G, c.B, uint8(a * float64(c.A))})
		}
	}
}

func DrawPortixEmblem(dst *image.RGBA, cx, cy, size int) {
	half := size / 2
	x, y := cx-half, cy-half
	rad := size / 4
	// Outer cyan glass rounded square
	DrawGlassCard(dst, x, y, size, size, rad, color.RGBA{12, 26, 48, 240}, color.RGBA{56, 189, 248, 175})
	// Geometric crisp "P"
	pad := size * 27 / 100
	stemW := size * 16 / 100
	px := x + pad
	py := y + pad - size/28
	ph := size - pad*2 + size/14
	FillRoundRect(dst, px, py, stemW, ph, stemW/3, ColCyan)
	// Upper bowl of "P"
	bowlH := ph * 56 / 100
	bowlW := size - pad*2
	FillRoundRect(dst, px, py, bowlW, bowlH, bowlH/2, ColCyan)
	// Cutout inside bowl
	cutX := px + stemW
	cutY := py + stemW*78/100
	cutW := bowlW - stemW - stemW*78/100
	cutH := bowlH - stemW*156/100
	if cutW > 2 && cutH > 2 {
		FillRoundRect(dst, cutX, cutY, cutW, cutH, cutH/2, color.RGBA{12, 26, 48, 255})
	}
}

func DrawText(dst *image.RGBA, x, y int, text string, size int, bold bool, c color.RGBA) {
	face := Fonts.Face(size, bold)
	if face == nil {
		return
	}
	// Convert to NRGBA so non-premultiplied alpha (e.g. pulsing colon) never overflows channels in draw.Over.
	d := &font.Drawer{
		Dst:  dst,
		Src:  image.NewUniform(color.NRGBA{R: c.R, G: c.G, B: c.B, A: c.A}),
		Face: face,
		Dot:  fixed.P(x, y),
	}
	d.DrawString(text)
}

func MeasureText(text string, size int, bold bool) int {
	face := Fonts.Face(size, bold)
	if face == nil {
		return len(text) * size / 2
	}
	d := &font.Drawer{Face: face}
	return d.MeasureString(text).Round()
}

func DrawTextCenter(dst *image.RGBA, cx, y int, text string, size int, bold bool, c color.RGBA) {
	w := MeasureText(text, size, bold)
	DrawText(dst, cx-w/2, y, text, size, bold, c)
}

func DrawProgressBar(dst *image.RGBA, x, y, w, h int, pct float64, fill color.RGBA) {
	if pct < 0 {
		pct = 0
	}
	if pct > 1 {
		pct = 1
	}
	FillRoundRect(dst, x, y, w, h, h/2, color.RGBA{30, 41, 59, 220})
	fw := int(float64(w) * pct)
	if fw > 0 {
		// Use a slim 4px sliver for tiny non-zero percentages instead of a floating rounded dot.
		FillRoundRect(dst, x, y, max(fw, min(4, h)), h, h/2, fill)
	}
}

func DrawWifiBars(dst *image.RGBA, x, y, signalDbm int, active color.RGBA) {
	bars := 1
	if signalDbm >= -55 {
		bars = 4
	} else if signalDbm >= -67 {
		bars = 3
	} else if signalDbm >= -78 {
		bars = 2
	}
	for i := 0; i < 4; i++ {
		bh := 7 + i*6
		bx := x + i*8
		by := y + (25 - bh)
		col := color.RGBA{71, 85, 105, 180}
		if i < bars {
			col = active
		}
		FillRoundRect(dst, bx, by, 5, bh, 2, col)
	}
}

type Rect struct {
	X, Y, W, H int
}

func (r Rect) Contains(px, py int) bool {
	return px >= r.X && px < r.X+r.W && py >= r.Y && py < r.Y+r.H
}

func DrawButton(dst *image.RGBA, r Rect, label string, size int, primary bool, danger bool) {
	if primary {
		FillRoundRect(dst, r.X, r.Y, r.W, r.H, r.H/3, color.RGBA{14, 165, 233, 255})
		FillRoundRect(dst, r.X+2, r.Y+2, r.W-4, r.H/2, r.H/3, color.RGBA{125, 211, 252, 42})
		DrawTextCenter(dst, r.X+r.W/2, r.Y+r.H/2+size/3, label, size, true, color.RGBA{6, 9, 15, 255})
	} else if danger {
		DrawGlassCard(dst, r.X, r.Y, r.W, r.H, r.H/3, color.RGBA{69, 10, 26, 220}, color.RGBA{244, 63, 94, 120})
		DrawTextCenter(dst, r.X+r.W/2, r.Y+r.H/2+size/3, label, size, true, ColRose)
	} else {
		DrawGlassCard(dst, r.X, r.Y, r.W, r.H, r.H/3, ColSurfaceHi, ColBorderDim)
		DrawTextCenter(dst, r.X+r.W/2, r.Y+r.H/2+size/3, label, size, false, ColText)
	}
}

func truncateText(s string, maxPx, size int, bold bool) string {
	if MeasureText(s, size, bold) <= maxPx {
		return s
	}
	runes := []rune(s)
	for len(runes) > 1 {
		runes = runes[:len(runes)-1]
		cand := string(runes) + "..."
		if MeasureText(cand, size, bold) <= maxPx {
			return cand
		}
	}
	if MeasureText("...", size, bold) <= maxPx {
		return "..."
	}
	return string(runes[:min(len(runes), 1)])
}

func FillDimOverlay(dst *image.RGBA, alpha uint8) {
	if alpha == 0 {
		return
	}
	c := color.RGBA{3, 6, 12, alpha}
	bounds := dst.Bounds()
	w := bounds.Dx()
	for y := 0; y < bounds.Dy(); y++ {
		blendSpan(dst.Pix, y*dst.Stride, w, c)
	}
}

func DrawPill(dst *image.RGBA, x, y int, label string, size int, fg, bg, border color.RGBA) int {
	w := MeasureText(label, size, true) + 24
	h := size + 16
	DrawGlassCard(dst, x, y, w, h, h/2, bg, border)
	DrawTextCenter(dst, x+w/2, y+h/2+size/3, label, size, true, fg)
	return w
}

func wrapText(s string, maxPx, size int, bold bool, maxLines int) []string {
	if s == "" {
		return []string{}
	}
	lines := []string{}
	for _, para := range strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n") {
		words := strings.Fields(para)
		if len(words) == 0 {
			if len(lines) > 0 && (maxLines <= 0 || len(lines) < maxLines) {
				lines = append(lines, "")
			}
			continue
		}
		cur := ""
		for _, w := range words {
			cand := w
			if cur != "" {
				cand = cur + " " + w
			}
			if MeasureText(cand, size, bold) <= maxPx {
				cur = cand
				continue
			}
			if cur != "" {
				lines = append(lines, cur)
				if maxLines > 0 && len(lines) >= maxLines {
					lines[len(lines)-1] = truncateText(lines[len(lines)-1]+" "+w, maxPx, size, bold)
					return lines
				}
				cur = w
			} else {
				lines = append(lines, truncateText(w, maxPx, size, bold))
				cur = ""
				if maxLines > 0 && len(lines) >= maxLines {
					return lines
				}
			}
		}
		if cur != "" {
			lines = append(lines, truncateText(cur, maxPx, size, bold))
			if maxLines > 0 && len(lines) >= maxLines {
				return lines
			}
		}
	}
	return lines
}

// DrawRingGauge draws a crisp circular progress arc using parametric sampling (fast on Exynos 7570).
func DrawRingGauge(dst *image.RGBA, cx, cy, radius, thick, frac float64, trackCol, fillCol color.RGBA) {
	if frac < 0 {
		frac = 0
	}
	if frac > 1 {
		frac = 1
	}
	drawArcFast(dst, cx, cy, radius, thick, 0, math.Pi*2, trackCol)
	if frac > 0.005 {
		sweep := frac * math.Pi * 2
		start := -math.Pi / 2
		drawArcFast(dst, cx, cy, radius, thick, start, sweep, fillCol)
		// Crisp round end caps
		dotR := thick * 0.50
		drawDotAA(dst, cx+math.Cos(start)*radius, cy+math.Sin(start)*radius, dotR, fillCol)
		drawDotAA(dst, cx+math.Cos(start+sweep)*radius, cy+math.Sin(start+sweep)*radius, dotR, fillCol)
	}
}

// DrawSparkline renders a subtle filled area + AA polyline over rolling telemetry samples (0..100).
func DrawSparkline(dst *image.RGBA, x, y, w, h int, vals []float64, col color.RGBA) {
	if len(vals) < 2 || w <= 4 || h <= 4 {
		return
	}
	var ptsBuf [32]ptF
	pts := ptsBuf[:0]
	if len(vals) > len(ptsBuf) {
		pts = make([]ptF, 0, len(vals))
	}
	stepX := float64(w) / float64(len(vals)-1)
	for i, v := range vals {
		if v < 0 {
			v = 0
		}
		if v > 100 {
			v = 100
		}
		px := float64(x) + float64(i)*stepX
		py := float64(y+h-3) - (v/100.0)*float64(h-6)
		pts = append(pts, ptF{px, py})
	}
	// Fast translucent vertical fill under line (no per-pixel bounds checks or divisions)
	dw, dh := dst.Bounds().Dx(), dst.Bounds().Dy()
	botY := min(y+h, dh)
	cr, cg, cb := uint32(col.R), uint32(col.G), uint32(col.B)
	for i := 0; i < len(pts)-1; i++ {
		p0, p1 := pts[i], pts[i+1]
		sx0, sx1 := max(0, int(p0.x)), min(dw, int(p1.x))
		if sx1 <= sx0 {
			continue
		}
		invDx := 1.0 / (p1.x - p0.x)
		dySeg := p1.y - p0.y
		for px := sx0; px < sx1; px++ {
			t := (float64(px) - p0.x) * invDx
			topY := max(0, int(p0.y+dySeg*t))
			span := botY - topY
			if span <= 0 {
				continue
			}
			for py := topY; py < botY; py++ {
				a := uint32((botY - py) * 58 / span)
				if a == 0 {
					continue
				}
				inv := 255 - a
				p := py*dst.Stride + px*4
				dst.Pix[p] = uint8((cr*a + uint32(dst.Pix[p])*inv) >> 8)
				dst.Pix[p+1] = uint8((cg*a + uint32(dst.Pix[p+1])*inv) >> 8)
				dst.Pix[p+2] = uint8((cb*a + uint32(dst.Pix[p+2])*inv) >> 8)
			}
		}
	}
	for i := 0; i < len(pts)-1; i++ {
		drawSegAA(dst, pts[i].x, pts[i].y, pts[i+1].x, pts[i+1].y, 1.5, col)
	}
	last := pts[len(pts)-1]
	drawDotAA(dst, last.x, last.y, 4.2, col)
}

// DrawMiniHexIcon draws the boot-animation hexagon gateway emblem at any size.
func DrawMiniHexIcon(dst *image.RGBA, cx, cy, s float64) {
	hex := []ptF{
		{cx, cy - 11*s}, {cx + 9.5*s, cy - 5.5*s}, {cx + 9.5*s, cy + 5.5*s},
		{cx, cy + 11*s}, {cx - 9.5*s, cy + 5.5*s}, {cx - 9.5*s, cy - 5.5*s}, {cx, cy - 11*s},
	}
	drawPolylinePartial(dst, hex, 1.0, 1.4*s, func(t float64) color.RGBA { return lerpColor(bootBlue, bootCyan, t) })
	drawSegAA(dst, cx-3.4*s, cy-3.2*s, cx-0.2*s, cy, 1.2*s, color.RGBA{226, 232, 240, 255})
	drawSegAA(dst, cx-0.2*s, cy, cx-3.4*s, cy+3.2*s, 1.2*s, color.RGBA{226, 232, 240, 255})
	drawSegAA(dst, cx+1.5*s, cy+3.2*s, cx+4.6*s, cy+3.2*s, 1.2*s, color.RGBA{226, 232, 240, 255})
}

// DrawNavIcon renders crisp pure-Go geometric vector icons for the bottom tab bar.
func DrawNavIcon(dst *image.RGBA, kind string, cx, cy float64, col color.RGBA) {
	switch kind {
	case "hud":
		// 2x2 bento grid
		FillRoundRect(dst, int(cx-12), int(cy-12), 10, 10, 3, col)
		FillRoundRect(dst, int(cx+2), int(cy-12), 10, 7, 3, col)
		FillRoundRect(dst, int(cx+2), int(cy-2), 10, 14, 3, col)
		FillRoundRect(dst, int(cx-12), int(cy+1), 10, 11, 3, col)
	case "services":
		hex := []ptF{
			{cx, cy - 13}, {cx + 11.5, cy - 6.5}, {cx + 11.5, cy + 6.5},
			{cx, cy + 13}, {cx - 11.5, cy + 6.5}, {cx - 11.5, cy - 6.5}, {cx, cy - 13},
		}
		drawPolylinePartial(dst, hex, 1.0, 1.5, func(float64) color.RGBA { return col })
		drawArcFast(dst, cx, cy, 4.0, 2.0, 0, math.Pi*2, col)
	case "logs":
		// Terminal prompt box >_
		box := []ptF{{cx - 13, cy - 10}, {cx + 13, cy - 10}, {cx + 13, cy + 10}, {cx - 13, cy + 10}, {cx - 13, cy - 10}}
		drawPolylinePartial(dst, box, 1.0, 1.4, func(float64) color.RGBA { return col })
		drawSegAA(dst, cx-7, cy-4, cx-2, cy, 1.4, col)
		drawSegAA(dst, cx-2, cy, cx-7, cy+4, 1.4, col)
		drawSegAA(dst, cx+1, cy+4, cx+7, cy+4, 1.4, col)
	case "system":
		// Crisp gear ring + 8 ticks
		drawArcFast(dst, cx, cy, 8.2, 2.4, 0, math.Pi*2, col)
		drawArcFast(dst, cx, cy, 3.2, 1.9, 0, math.Pi*2, col)
		for i := 0; i < 8; i++ {
			a := float64(i) * math.Pi / 4
			drawSegAA(dst, cx+math.Cos(a)*9.5, cy+math.Sin(a)*9.5, cx+math.Cos(a)*13.2, cy+math.Sin(a)*13.2, 1.4, col)
		}
	}
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}
func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
