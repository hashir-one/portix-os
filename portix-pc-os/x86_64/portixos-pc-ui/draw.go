package main

import (
	"embed"
	"image"
	"image/color"
	"math"
	"strings"
	"sync"

	"github.com/skip2/go-qrcode"
	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
)

//go:embed fonts/DejaVuSans.ttf fonts/DejaVuSans-Bold.ttf
var fontFS embed.FS

// Obsidian Liquid Glass palette — matched 1:1 with PortixOS Mobile (portixos-ui)!
var (
	ColBg        = color.RGBA{6, 9, 15, 255}      // #06090f deep obsidian
	ColSidebar   = color.RGBA{9, 14, 26, 238}     // frosted obsidian rail
	ColContent   = color.RGBA{10, 15, 26, 224}    // frosted glass window
	ColSurface   = color.RGBA{13, 21, 36, 225}    // frosted glass card
	ColSurfaceHi = color.RGBA{22, 34, 56, 240}    // elevated glass card
	ColCard      = color.RGBA{12, 18, 30, 198}    // ogCardFill
	ColCardHi    = color.RGBA{20, 30, 50, 225}    // hover/elevated
	ColBorder    = color.RGBA{56, 189, 248, 56}   // subtle cyan hairline
	ColBorderDim = color.RGBA{148, 163, 184, 42}  // neutral glass hairline
	ColDivider   = color.RGBA{255, 255, 255, 16}  // subtle divider
	ColBlue      = color.RGBA{46, 124, 255, 255}  // #2e7cff electric blue
	ColCyan      = color.RGBA{56, 189, 248, 255}  // #38bdf8 ice cyan
	ColCyanSoft  = color.RGBA{56, 189, 248, 38}   // soft cyan glass tint
	ColCyanDark  = color.RGBA{6, 9, 15, 255}      // dark text on cyan button
	ColBootCyan  = color.RGBA{34, 211, 238, 255}  // #22d3ee
	ColEmerald   = color.RGBA{16, 185, 129, 255}  // #10b981
	ColEmeraldBg = color.RGBA{16, 185, 129, 36}
	ColBootEm    = color.RGBA{52, 211, 153, 255}  // #34d399
	ColAmber     = color.RGBA{245, 158, 11, 255}  // #f59e0b
	ColAmberBg   = color.RGBA{245, 158, 11, 36}
	ColRose      = color.RGBA{244, 63, 94, 255}   // #f43f5e
	ColRoseBg    = color.RGBA{244, 63, 94, 36}
	ColText      = color.RGBA{241, 245, 249, 255} // #f1f5f9
	ColMuted     = color.RGBA{148, 163, 184, 255} // #94a3b8
	ColDim       = color.RGBA{100, 116, 139, 255} // #64748b
)

type ptF struct{ x, y float64 }

// HitRect stores a clickable UI rectangle.
type HitRect struct {
	X, Y, W, H int
}

func (r HitRect) Contains(px, py int) bool {
	return px >= r.X && px < r.X+r.W && py >= r.Y && py < r.Y+r.H
}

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
	rb, _ := fontFS.ReadFile("fonts/DejaVuSans.ttf")
	bb, _ := fontFS.ReadFile("fonts/DejaVuSans-Bold.ttf")
	reg, _ := opentype.Parse(rb)
	bld, _ := opentype.Parse(bb)
	return &FontStore{regular: reg, bold: bld, faces: make(map[fontKey]font.Face)}
}

// noKernFace suppresses golang.org/x/image/font/opentype's oversized negative kern pairs
// on DejaVuSans (e.g. 'r'->'.' kern=-5px at 12px, 'L'->'T' kern=-5px, 'T'->'u' kern=-5px).
type noKernFace struct {
	font.Face
}

func (noKernFace) Kern(r0, r1 rune) fixed.Int26_6 { return 0 }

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
	if src == nil {
		return nil
	}
	face, err := opentype.NewFace(src, &opentype.FaceOptions{
		Size:    float64(size),
		DPI:     72,
		Hinting: font.HintingNone,
	})
	if err != nil {
		return nil
	}
	wrapped := noKernFace{Face: face}
	fs.faces[k] = wrapped
	return wrapped
}

func blendPx(dst *image.RGBA, x, y int, c color.RGBA) {
	if x < 0 || y < 0 || x >= dst.Bounds().Dx() || y >= dst.Bounds().Dy() || c.A == 0 {
		return
	}
	off := y*dst.Stride + x*4
	if c.A >= 253 {
		dst.Pix[off], dst.Pix[off+1], dst.Pix[off+2], dst.Pix[off+3] = c.R, c.G, c.B, 255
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

func blendSpan(pix []byte, startOff, count int, c color.RGBA) {
	if count <= 0 || c.A == 0 {
		return
	}
	row := pix[startOff : startOff+count*4]
	if c.A >= 253 {
		cr, cg, cb := c.R, c.G, c.B
		for i := 0; i < len(row); i += 4 {
			row[i], row[i+1], row[i+2], row[i+3] = cr, cg, cb, 255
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

var (
	bgCacheMu sync.Mutex
	bgCacheW  int
	bgCacheH  int
	bgCache   *image.RGBA
)

// getObsidianBg returns the cached Mobile Obsidian Liquid Glass aurora backdrop.
func getObsidianBg(w, h int) *image.RGBA {
	bgCacheMu.Lock()
	defer bgCacheMu.Unlock()
	if bgCache != nil && bgCacheW == w && bgCacheH == h {
		return bgCache
	}
	img := BakeObsidianBg(w, h)
	bgCacheW, bgCacheH, bgCache = w, h, img
	return img
}

// BakeObsidianBg matches mobile portixos-ui exactly: Electric Blue + Cyan + subtle Emerald aurora.
func BakeObsidianBg(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	cx1, cy1 := float64(w)*0.22, float64(h)*0.10
	cx2, cy2 := float64(w)*0.80, float64(h)*0.14
	cx3, cy3 := float64(w)*0.52, float64(h)*0.96
	invW := 1.0 / float64(max(1, w))
	for y := 0; y < h; y++ {
		dy1, dy2, dy3 := float64(y)-cy1, float64(y)-cy2, float64(y)-cy3
		off := y * img.Stride
		for x := 0; x < w; x++ {
			dx1, dx2, dx3 := float64(x)-cx1, float64(x)-cx2, float64(x)-cx3
			d1 := math.Sqrt(dx1*dx1+dy1*dy1) * invW
			g1 := math.Max(0, 1.0-d1*1.35)
			g1 *= g1 * 0.19

			d2 := math.Sqrt(dx2*dx2+dy2*dy2) * invW
			g2 := math.Max(0, 1.0-d2*1.45)
			g2 *= g2 * 0.15

			d3 := math.Sqrt(dx3*dx3+dy3*dy3) * invW
			g3 := math.Max(0, 1.0-d3*1.25)
			g3 *= g3 * 0.08

			p := off + x*4
			img.Pix[p] = uint8(min(255, 5+int(g1*46+g2*34+g3*16)))
			img.Pix[p+1] = uint8(min(255, 7+int(g1*124+g2*211+g3*185)))
			img.Pix[p+2] = uint8(min(255, 13+int(g1*255+g2*238+g3*129)))
			img.Pix[p+3] = 255
		}
	}
	return img
}

func blitAmbientBg(dst *image.RGBA) {
	b := dst.Bounds()
	copy(dst.Pix, getObsidianBg(b.Dx(), b.Dy()).Pix)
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

func fillRect(dst *image.RGBA, x, y, w, h int, c color.RGBA) {
	b := dst.Bounds()
	x0, y0 := max(0, x), max(0, y)
	x1, y1 := min(b.Dx(), x+w), min(b.Dy(), y+h)
	if x0 >= x1 || y0 >= y1 || c.A == 0 {
		return
	}
	cnt := x1 - x0
	for py := y0; py < y1; py++ {
		blendSpan(dst.Pix, py*dst.Stride+x0*4, cnt, c)
	}
}

func fillRoundRect(dst *image.RGBA, x, y, w, h, rad int, c color.RGBA) {
	if w <= 0 || h <= 0 || c.A == 0 {
		return
	}
	rad = min(rad, min(w/2, h/2))
	b := dst.Bounds()
	dw, dh := b.Dx(), b.Dy()
	y0, y1 := max(0, y), min(dh, y+h)
	r2 := float64(rad * rad)
	for py := y0; py < y1; py++ {
		ins := roundRectInset(py, y, h, rad, r2)
		lx, rx := max(0, x+ins), min(dw, x+w-ins)
		if rx > lx {
			blendSpan(dst.Pix, py*dst.Stride+lx*4, rx-lx, c)
		}
	}
}

// drawGlassCard renders a frosted Obsidian Liquid Glass panel with 1px rim & specular top sheen.
func drawGlassCard(dst *image.RGBA, x, y, w, h, rad int, fill, border color.RGBA) {
	if w <= 2 || h <= 2 {
		return
	}
	rad = min(rad, min(w/2, h/2))
	fillRoundRect(dst, x+1, y+1, w-2, h-2, max(1, rad-1), fill)
	if border.A > 0 {
		b := dst.Bounds()
		dw, dh := b.Dx(), b.Dy()
		y0, y1 := max(0, y), min(dh, y+h)
		r2 := float64(rad * rad)
		rIn := max(0, rad-1)
		rIn2 := float64(rIn * rIn)
		for py := y0; py < y1; py++ {
			outIns := roundRectInset(py, y, h, rad, r2)
			olx, orx := x+outIns, x+w-outIns
			if py == y || py == y+h-1 {
				lx, rx := max(0, olx), min(dw, orx)
				if rx > lx {
					blendSpan(dst.Pix, py*dst.Stride+lx*4, rx-lx, border)
				}
				continue
			}
			inIns := roundRectInset(py, y+1, h-2, rIn, rIn2)
			ilx, irx := x+1+inIns, x+w-1-inIns
			lx0, lx1 := max(0, olx), min(dw, ilx)
			if lx1 > lx0 {
				blendSpan(dst.Pix, py*dst.Stride+lx0*4, lx1-lx0, border)
			}
			rx0, rx1 := max(0, irx), min(dw, orx)
			if rx1 > rx0 {
				blendSpan(dst.Pix, py*dst.Stride+rx0*4, rx1-rx0, border)
			}
		}
	}
	// Specular glass top highlight (signature Liquid Glass feel!)
	if y+1 >= 0 && y+1 < dst.Bounds().Dy() {
		lx := max(0, x+rad)
		rx := min(dst.Bounds().Dx(), x+w-rad)
		if rx > lx {
			blendSpan(dst.Pix, (y+1)*dst.Stride+lx*4, rx-lx, color.RGBA{255, 255, 255, 28})
		}
	}
}

func drawCard(dst *image.RGBA, x, y, w, h, r int, fill, border color.RGBA) {
	drawGlassCard(dst, x, y, w, h, r, fill, border)
}

func drawShadowedWindow(dst *image.RGBA, x, y, w, h, r int, fill, border color.RGBA) {
	for i := 6; i >= 1; i-- {
		a := uint8(20 - i*2)
		fillRoundRect(dst, x-i, y+i+2, w+i*2, h+i*2, r+i, color.RGBA{0, 0, 0, a})
	}
	drawGlassCard(dst, x, y, w, h, r, fill, border)
}

func FillDimOverlay(dst *image.RGBA, alpha uint8) {
	if alpha == 0 {
		return
	}
	c := color.RGBA{3, 6, 12, alpha}
	b := dst.Bounds()
	w := b.Dx()
	for y := 0; y < b.Dy(); y++ {
		blendSpan(dst.Pix, y*dst.Stride, w, c)
	}
}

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
	rIn := math.Max(0, radius-0.7)
	rIn2 := rIn * rIn
	for py := by0; py <= by1; py++ {
		ry := float64(py) - y0
		for px := bx0; px <= bx1; px++ {
			rx := float64(px) - x0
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
				ex, ey := rx-t*dx, ry-t*dy
				d2 = ex*ex + ey*ey
			}
			if d2 >= rOut2 {
				continue
			}
			if d2 <= rIn2 {
				blendPx(dst, px, py, c)
				continue
			}
			cov := math.Min(1.0, rOut-math.Sqrt(d2))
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
	rIn := math.Max(0, radius-0.65)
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
			cov := math.Min(1.0, rOut-math.Sqrt(d2))
			blendPx(dst, px, py, color.RGBA{c.R, c.G, c.B, uint8(float64(c.A) * cov)})
		}
	}
}

func drawArcFast(dst *image.RGBA, cx, cy, radius, thick, startAng, sweep float64, c color.RGBA) {
	if c.A == 0 || radius <= 0 || sweep <= 0 {
		return
	}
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
		ix, iy := int(cx+math.Cos(ang)*radius), int(cy+math.Sin(ang)*radius)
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

// DrawRingGaugeAA renders a crisp SDF-antialiased circular progress arc clipped strictly to its bounding box.
func DrawRingGaugeAA(dst *image.RGBA, cx, cy, radius, thick, frac float64, trackCol, fillCol color.RGBA) {
	if frac < 0 {
		frac = 0
	}
	if frac > 1 {
		frac = 1
	}
	half := thick * 0.5
	outer := radius + half + 1.0
	pad := int(math.Ceil(outer))
	b := dst.Bounds()
	x0, y0 := max(0, int(math.Floor(cx))-pad), max(0, int(math.Floor(cy))-pad)
	x1, y1 := min(b.Dx()-1, int(math.Ceil(cx))+pad), min(b.Dy()-1, int(math.Ceil(cy))+pad)
	sweep := frac * math.Pi * 2
	for py := y0; py <= y1; py++ {
		dy := float64(py) - cy
		for px := x0; px <= x1; px++ {
			dx := float64(px) - cx
			d := math.Hypot(dx, dy)
			edgeDist := math.Abs(d - radius)
			if edgeDist >= half+0.9 {
				continue
			}
			cov := 1.0
			if edgeDist > half-0.7 {
				cov = (half + 0.9 - edgeDist) / 1.6
				if cov < 0 {
					cov = 0
				} else if cov > 1 {
					cov = 1
				}
			}
			if trackCol.A > 0 {
				blendPx(dst, px, py, color.RGBA{trackCol.R, trackCol.G, trackCol.B, uint8(float64(trackCol.A) * cov)})
			}
			if frac > 0.005 {
				ang := math.Atan2(dy, dx) + math.Pi/2
				if ang < 0 {
					ang += math.Pi * 2
				}
				if ang <= sweep {
					blendPx(dst, px, py, color.RGBA{fillCol.R, fillCol.G, fillCol.B, uint8(float64(fillCol.A) * cov)})
				}
			}
		}
	}
	if frac > 0.005 && frac < 0.999 {
		start := -math.Pi / 2
		drawDotAA(dst, cx+math.Cos(start)*radius, cy+math.Sin(start)*radius, half, fillCol)
		drawDotAA(dst, cx+math.Cos(start+sweep)*radius, cy+math.Sin(start+sweep)*radius, half, fillCol)
	}
}

// DrawDashedArcAA renders a silky-smooth rotating SDF-antialiased dashed radar arc (zero pixel crawl!).
func DrawDashedArcAA(dst *image.RGBA, cx, cy, radius, thick, startAng float64, segments int, duty float64, c color.RGBA) {
	if c.A == 0 || segments <= 0 || radius <= 0 {
		return
	}
	half := thick * 0.5
	pad := int(math.Ceil(radius + half + 1.2))
	b := dst.Bounds()
	x0, y0 := max(0, int(math.Floor(cx))-pad), max(0, int(math.Floor(cy))-pad)
	x1, y1 := min(b.Dx()-1, int(math.Ceil(cx))+pad), min(b.Dy()-1, int(math.Ceil(cy))+pad)
	period := (math.Pi * 2) / float64(segments)
	dash := period * duty
	feather := 0.06
	for py := y0; py <= y1; py++ {
		dy := float64(py) - cy
		for px := x0; px <= x1; px++ {
			dx := float64(px) - cx
			d := math.Hypot(dx, dy)
			edgeDist := math.Abs(d - radius)
			if edgeDist >= half+0.9 {
				continue
			}
			rcov := 1.0
			if edgeDist > half-0.6 {
				rcov = (half + 0.9 - edgeDist) / 1.5
			}
			ang := math.Mod(math.Atan2(dy, dx)-startAng, math.Pi*2)
			if ang < 0 {
				ang += math.Pi * 2
			}
			phase := math.Mod(ang, period)
			if phase > dash+feather && phase < period-feather {
				continue
			}
			acov := 1.0
			if phase > dash {
				acov = 1.0 - (phase-dash)/feather
			} else if phase > period-feather {
				acov = (phase - (period - feather)) / feather
			} else if phase < feather {
				acov = 0.5 + 0.5*(phase/feather)
			}
			cov := rcov * acov
			if cov > 0.02 {
				blendPx(dst, px, py, color.RGBA{c.R, c.G, c.B, uint8(float64(c.A) * cov)})
			}
		}
	}
}

// DrawRingGauge draws a crisp circular progress arc with rounded end caps (now SDF-AA!).
func DrawRingGauge(dst *image.RGBA, cx, cy, radius, thick, frac float64, trackCol, fillCol color.RGBA) {
	DrawRingGaugeAA(dst, cx, cy, radius, thick, frac, trackCol, fillCol)
}

// DrawSparklineAuto renders a translucent area + AA polyline auto-scaled nicely for idle/active loads.
func DrawSparklineAuto(dst *image.RGBA, x, y, w, h int, vals []float64, col color.RGBA) {
	if len(vals) < 2 || w <= 4 || h <= 4 {
		return
	}
	hi := 30.0
	for _, v := range vals {
		if v > hi {
			hi = v
		}
	}
	hi = math.Min(100.0, hi*1.22)
	scaled := make([]float64, len(vals))
	for i, v := range vals {
		if v < 0 {
			v = 0
		}
		scaled[i] = math.Min(100.0, (v/hi)*100.0)
	}
	DrawSparkline(dst, x, y, w, h, scaled, col)
}

// DrawSparkline renders a translucent filled area + AA polyline over rolling telemetry samples (0..100).
func DrawSparkline(dst *image.RGBA, x, y, w, h int, vals []float64, col color.RGBA) {
	if len(vals) < 2 || w <= 4 || h <= 4 {
		return
	}
	pts := make([]ptF, 0, len(vals))
	stepX := float64(w) / float64(len(vals)-1)
	for i, v := range vals {
		if v < 0 {
			v = 0
		}
		if v > 100 {
			v = 100
		}
		pts = append(pts, ptF{float64(x) + float64(i)*stepX, float64(y+h-3) - (v/100.0)*float64(h-6)})
	}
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
				a := uint32((botY - py) * 56 / span)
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
	drawDotAA(dst, last.x, last.y, 4.0, col)
}

// DrawMiniHexIcon draws the mobile OS hexagon gateway `>_` emblem at any size.
func DrawMiniHexIcon(dst *image.RGBA, cx, cy, s float64) {
	hex := []ptF{
		{cx, cy - 11*s}, {cx + 9.5*s, cy - 5.5*s}, {cx + 9.5*s, cy + 5.5*s},
		{cx, cy + 11*s}, {cx - 9.5*s, cy + 5.5*s}, {cx - 9.5*s, cy - 5.5*s}, {cx, cy - 11*s},
	}
	drawPolylinePartial(dst, hex, 1.0, 1.4*s, func(t float64) color.RGBA { return lerpColor(ColBlue, ColBootCyan, t) })
	drawSegAA(dst, cx-3.4*s, cy-3.2*s, cx-0.2*s, cy, 1.2*s, color.RGBA{226, 232, 240, 255})
	drawSegAA(dst, cx-0.2*s, cy, cx-3.4*s, cy+3.2*s, 1.2*s, color.RGBA{226, 232, 240, 255})
	drawSegAA(dst, cx+1.5*s, cy+3.2*s, cx+4.6*s, cy+3.2*s, 1.2*s, color.RGBA{226, 232, 240, 255})
}

func drawPortixLogo(dst *image.RGBA, x, y, size int) {
	DrawMiniHexIcon(dst, float64(x+size/2), float64(y+size/2), float64(size)/24.0)
}

// DrawWifiBars draws crisp 4-bar signal strength indicators.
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
		bh := 5 + i*4
		bx := x + i*6
		by := y + (17 - bh)
		col := color.RGBA{71, 85, 105, 180}
		if i < bars {
			col = active
		}
		fillRoundRect(dst, bx, by, 4, bh, 1, col)
	}
}

func DrawNavIcon(dst *image.RGBA, kind string, cx, cy float64, col color.RGBA) {
	switch kind {
	case "overview":
		fillRoundRect(dst, int(cx-8), int(cy-8), 7, 7, 2, col)
		fillRoundRect(dst, int(cx+1), int(cy-8), 7, 5, 2, col)
		fillRoundRect(dst, int(cx+1), int(cy-1), 7, 9, 2, col)
		fillRoundRect(dst, int(cx-8), int(cy+1), 7, 7, 2, col)
	case "services":
		hex := []ptF{
			{cx, cy - 8}, {cx + 7, cy - 4}, {cx + 7, cy + 4},
			{cx, cy + 8}, {cx - 7, cy + 4}, {cx - 7, cy - 4}, {cx, cy - 8},
		}
		drawPolylinePartial(dst, hex, 1.0, 1.2, func(float64) color.RGBA { return col })
		drawDotAA(dst, cx, cy, 2.2, col)
	case "network":
		drawArcFast(dst, cx, cy, 7.2, 1.4, 0, math.Pi*2, col)
		drawSegAA(dst, cx-7, cy, cx+7, cy, 1.1, col)
		drawArcFast(dst, cx, cy, 3.6, 1.1, -math.Pi/2, math.Pi, col)
	case "storage":
		box := []ptF{{cx - 8, cy - 6}, {cx + 8, cy - 6}, {cx + 8, cy + 6}, {cx - 8, cy + 6}, {cx - 8, cy - 6}}
		drawPolylinePartial(dst, box, 1.0, 1.2, func(float64) color.RGBA { return col })
		drawSegAA(dst, cx-8, cy+1, cx+8, cy+1, 1.1, col)
		drawDotAA(dst, cx+4.5, cy+3.5, 1.2, col)
	case "logs":
		box := []ptF{{cx - 8, cy - 6}, {cx + 8, cy - 6}, {cx + 8, cy + 6}, {cx - 8, cy + 6}, {cx - 8, cy - 6}}
		drawPolylinePartial(dst, box, 1.0, 1.2, func(float64) color.RGBA { return col })
		drawSegAA(dst, cx-4, cy-2, cx-1, cy+0.5, 1.1, col)
		drawSegAA(dst, cx-1, cy+0.5, cx-4, cy+3, 1.1, col)
		drawSegAA(dst, cx+1, cy+3, cx+4.5, cy+3, 1.1, col)
	case "settings":
		drawArcFast(dst, cx, cy, 4.6, 1.5, 0, math.Pi*2, col)
		for i := 0; i < 6; i++ {
			a := float64(i) * math.Pi / 3.0
			drawSegAA(dst, cx+math.Cos(a)*5.4, cy+math.Sin(a)*5.4, cx+math.Cos(a)*8.0, cy+math.Sin(a)*8.0, 1.25, col)
		}
	default: // power
		drawArcFast(dst, cx, cy+0.5, 6.4, 1.5, -math.Pi/2+0.55, math.Pi*2-1.1, col)
		drawSegAA(dst, cx, cy-7.5, cx, cy-1.0, 1.5, col)
	}
}

func drawText(dst *image.RGBA, x, y int, text string, size int, bold bool, col color.RGBA) int {
	face := Fonts.Face(size, bold)
	if face == nil {
		return x
	}
	d := &font.Drawer{
		Dst:  dst,
		Src:  image.NewUniform(col),
		Face: face,
		Dot:  fixed.P(x, y),
	}
	d.DrawString(text)
	return d.Dot.X.Round()
}

func measureText(text string, size int, bold bool) int {
	face := Fonts.Face(size, bold)
	if face == nil {
		return len(text) * size / 2
	}
	return font.MeasureString(face, text).Round()
}

func drawTextRight(dst *image.RGBA, rightX, y int, text string, size int, bold bool, col color.RGBA) {
	drawText(dst, rightX-measureText(text, size, bold), y, text, size, bold, col)
}

func drawTextCenter(dst *image.RGBA, cx, y int, text string, size int, bold bool, col color.RGBA) {
	drawText(dst, cx-measureText(text, size, bold)/2, y, text, size, bold, col)
}

func truncateText(s string, maxPx, size int, bold bool) string {
	if measureText(s, size, bold) <= maxPx {
		return s
	}
	runes := []rune(s)
	for len(runes) > 3 {
		runes = runes[:len(runes)-1]
		cand := string(runes) + "..."
		if measureText(cand, size, bold) <= maxPx {
			return cand
		}
	}
	return s
}

func drawPill(dst *image.RGBA, x, y int, text string, size int, bg, fg, border color.RGBA) int {
	tw := measureText(text, size, true)
	pw := tw + 22
	ph := size + 12
	drawGlassCard(dst, x, y, pw, ph, ph/2, bg, border)
	drawTextCenter(dst, x+pw/2, y+ph/2+size/3, text, size, true, fg)
	return pw
}

func drawButton(dst *image.RGBA, x, y, w, h int, label string, style string, hovered bool) HitRect {
	switch style {
	case "primary":
		bg := color.RGBA{14, 165, 233, 255} // Sky/Cyan primary (matches mobile OS!)
		if hovered {
			bg = color.RGBA{56, 189, 248, 255}
		}
		fillRoundRect(dst, x, y, w, h, 10, bg)
		fillRoundRect(dst, x+2, y+2, w-4, h/2-1, 8, color.RGBA{186, 230, 253, 46})
		drawTextCenter(dst, x+w/2, y+h/2+4, label, 13, true, ColCyanDark)
	case "danger":
		bg := color.RGBA{88, 16, 36, 235}
		brd := color.RGBA{244, 63, 94, 160}
		if hovered {
			bg = color.RGBA{244, 63, 94, 240}
			brd = ColRose
		}
		drawGlassCard(dst, x, y, w, h, 10, bg, brd)
		fg := ColRose
		if hovered {
			fg = color.RGBA{255, 255, 255, 255}
		}
		drawTextCenter(dst, x+w/2, y+h/2+4, label, 13, true, fg)
	case "disabled":
		drawGlassCard(dst, x, y, w, h, 10, color.RGBA{18, 25, 38, 180}, color.RGBA{148, 163, 184, 28})
		drawTextCenter(dst, x+w/2, y+h/2+4, label, 13, true, ColDim)
	default:
		bg := ColSurfaceHi
		brd := ColBorderDim
		if hovered {
			bg = color.RGBA{30, 46, 76, 245}
			brd = color.RGBA{56, 189, 248, 110}
		}
		drawGlassCard(dst, x, y, w, h, 10, bg, brd)
		drawTextCenter(dst, x+w/2, y+h/2+4, label, 13, false, ColText)
	}
	return HitRect{X: x, Y: y, W: w, H: h}
}

func drawCheckCircle(dst *image.RGBA, cx, cy, r int, bg, fg color.RGBA) {
	fillRoundRect(dst, cx-r, cy-r, r*2, r*2, r, bg)
	drawSegAA(dst, float64(cx)-float64(r)*0.42, float64(cy), float64(cx)-float64(r)*0.08, float64(cy)+float64(r)*0.34, 1.3, fg)
	drawSegAA(dst, float64(cx)-float64(r)*0.08, float64(cy)+float64(r)*0.34, float64(cx)+float64(r)*0.46, float64(cy)-float64(r)*0.34, 1.3, fg)
}

func drawRadioCircle(dst *image.RGBA, cx, cy, r int, selected bool) {
	col := ColDim
	if selected {
		col = ColCyan
	}
	drawArcFast(dst, float64(cx), float64(cy), float64(r), 1.6, 0, math.Pi*2, col)
	if selected {
		drawDotAA(dst, float64(cx), float64(cy), float64(r)*0.52, ColCyan)
	}
}

func drawProgressBar(dst *image.RGBA, x, y, w, h int, frac float64, fg color.RGBA) {
	if frac < 0 {
		frac = 0
	}
	if frac > 1 {
		frac = 1
	}
	fillRoundRect(dst, x, y, w, h, h/2, color.RGBA{23, 32, 58, 220})
	fw := int(float64(w) * frac)
	if fw <= 0 {
		return
	}
	if fw < h {
		fw = h
	}
	if fg == ColCyan || fg == ColBlue {
		rad := float64(h) / 2.0
		for px := 0; px < fw; px++ {
			t := float64(px) / float64(max(1, w))
			c := lerpColor(ColBlue, ColBootCyan, t)
			dx := 0.0
			if float64(px) < rad {
				dx = rad - float64(px) - 0.5
			} else if float64(px) > float64(fw)-rad {
				dx = float64(px) - (float64(fw) - rad) + 0.5
			}
			y0, yh := y, h
			if dx > 0 {
				rem := rad*rad - dx*dx
				if rem <= 0 {
					continue
				}
				span := int(math.Round(math.Sqrt(rem) * 2))
				if span <= 0 {
					continue
				}
				y0 = y + (h-span)/2
				yh = span
			}
			fillRect(dst, x+px, y0, 1, yh, c)
		}
		return
	}
	fillRoundRect(dst, x, y, fw, h, h/2, fg)
}

var (
	qrCacheMu   sync.Mutex
	qrCacheKey  string
	qrCacheImg  *image.RGBA
	qrCacheHits int
)

func getCachedQR(payload string, size int) *image.RGBA {
	key := payload + "|" + string(rune(size))
	qrCacheMu.Lock()
	defer qrCacheMu.Unlock()
	if qrCacheImg != nil && qrCacheKey == key {
		qrCacheHits++
		return qrCacheImg
	}
	q, err := qrcode.New(payload, qrcode.Medium)
	if err != nil {
		return nil
	}
	bm := q.Bitmap()
	if len(bm) == 0 {
		return nil
	}
	img := image.NewRGBA(image.Rect(0, 0, size, size))
	fillRoundRect(img, 0, 0, size, size, 10, color.RGBA{248, 250, 252, 255})
	pad := 6
	inner := size - pad*2
	cell := max(1, inner/len(bm))
	ox := (size - cell*len(bm)) / 2
	oy := (size - cell*len(bm)) / 2
	dark := color.RGBA{6, 9, 15, 255}
	for r, row := range bm {
		for c, on := range row {
			if on {
				fillRect(img, ox+c*cell, oy+r*cell, cell, cell, dark)
			}
		}
	}
	qrCacheKey = key
	qrCacheImg = img
	return img
}

func blitRGBA(dst *image.RGBA, x, y int, src *image.RGBA) {
	if src == nil {
		return
	}
	sb := src.Bounds()
	db := dst.Bounds()
	for sy := 0; sy < sb.Dy(); sy++ {
		dy := y + sy
		if dy < 0 || dy >= db.Dy() {
			continue
		}
		for sx := 0; sx < sb.Dx(); sx++ {
			dx := x + sx
			if dx < 0 || dx >= db.Dx() {
				continue
			}
			so := sy*src.Stride + sx*4
			a := src.Pix[so+3]
			if a == 0 {
				continue
			}
			if a >= 253 {
				do := dy*dst.Stride + dx*4
				dst.Pix[do], dst.Pix[do+1], dst.Pix[do+2], dst.Pix[do+3] = src.Pix[so], src.Pix[so+1], src.Pix[so+2], 255
			} else {
				blendPx(dst, dx, dy, color.RGBA{src.Pix[so], src.Pix[so+1], src.Pix[so+2], a})
			}
		}
	}
}

func drawQRCode(dst *image.RGBA, x, y, size int, payload string) {
	blitRGBA(dst, x, y, getCachedQR(payload, size))
}

func drawCursor(dst *image.RGBA, x, y int) {
	for dy := 0; dy < cursorSpriteH; dy++ {
		for dx := 0; dx < cursorSpriteW; dx++ {
			c := cursorPixel(dx, dy)
			if c.A > 0 {
				blendPx(dst, x+dx, y+dy, c)
			}
		}
	}
}

// classifyLogColor matches mobile OS structured severity highlighting.
func classifyLogColor(raw string) color.RGBA {
	low := strings.ToLower(raw)
	if strings.Contains(low, " err ") || strings.Contains(low, "[emerg]") || strings.Contains(low, "[crit]") || strings.Contains(low, "[error]") || strings.Contains(low, "panic:") || strings.Contains(low, "fatal:") || strings.Contains(low, "status: crashed") {
		return ColRose
	}
	if strings.Contains(low, " wrn ") || strings.Contains(low, "[warn]") || strings.Contains(low, "warn ") || strings.Contains(low, "warning:") || strings.Contains(low, "timeout") || strings.Contains(low, "refused") {
		return ColAmber
	}
	if strings.Contains(low, " inf ") || strings.Contains(low, "hard_fail=false") {
		if strings.Contains(low, "registered") || strings.Contains(low, "ready") || strings.Contains(low, "accepted") || strings.Contains(low, "started") || strings.Contains(low, "healthy") {
			return ColBootEm
		}
		return ColMuted
	}
	san := strings.ReplaceAll(low, "hard_fail=false", "")
	if strings.Contains(san, "err") || strings.Contains(san, "fail") || strings.Contains(san, "crash") || strings.Contains(san, "panic") {
		return ColRose
	}
	if strings.Contains(san, "warn") {
		return ColAmber
	}
	if strings.Contains(san, "ok") || strings.Contains(san, "ready") || strings.Contains(san, "active") || strings.Contains(san, "started") || strings.Contains(san, "passed") || strings.Contains(san, "registered") {
		return ColBootEm
	}
	return ColMuted
}
