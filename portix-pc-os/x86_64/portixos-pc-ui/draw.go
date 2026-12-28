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

// PortixOS PC Obsidian Gold palette (matched 1:1 with Portix Studio & preview mockup)
var (
	ColBg        = color.RGBA{12, 13, 17, 255}    // #0c0d11
	ColSidebar   = color.RGBA{17, 19, 26, 255}    // #11131a
	ColContent   = color.RGBA{15, 17, 23, 255}    // #0f1117
	ColCard      = color.RGBA{22, 25, 35, 255}    // #161923
	ColCardHi    = color.RGBA{30, 34, 48, 255}    // #1e2230
	ColBorder    = color.RGBA{37, 42, 56, 255}    // #252a38
	ColGold      = color.RGBA{217, 167, 56, 255}  // #d9a738
	ColGoldSoft  = color.RGBA{217, 167, 56, 36}
	ColGoldDark  = color.RGBA{20, 17, 8, 255}
	ColCyan      = color.RGBA{90, 185, 245, 255}  // #5ab9f5
	ColEmerald   = color.RGBA{34, 197, 94, 255}   // #22c55e
	ColEmeraldBg = color.RGBA{34, 197, 94, 34}
	ColAmber     = color.RGBA{234, 179, 8, 255}   // #eab308
	ColAmberBg   = color.RGBA{234, 179, 8, 34}
	ColRose      = color.RGBA{239, 68, 68, 255}   // #ef4444
	ColRoseBg    = color.RGBA{239, 68, 68, 34}
	ColText      = color.RGBA{243, 244, 246, 255} // #f3f4f6
	ColMuted     = color.RGBA{152, 161, 178, 255} // #98a1b2
	ColDim       = color.RGBA{107, 114, 128, 255} // #6b7280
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
	rb, _ := fontFS.ReadFile("fonts/DejaVuSans.ttf")
	bb, _ := fontFS.ReadFile("fonts/DejaVuSans-Bold.ttf")
	reg, _ := opentype.Parse(rb)
	bld, _ := opentype.Parse(bb)
	return &FontStore{regular: reg, bold: bld, faces: make(map[fontKey]font.Face)}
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
	if src == nil {
		return nil
	}
	face, err := opentype.NewFace(src, &opentype.FaceOptions{Size: float64(size), DPI: 72, Hinting: font.HintingNone})
	if err != nil {
		return nil
	}
	fs.faces[k] = face
	return face
}

func fillRect(dst *image.RGBA, x, y, w, h int, c color.RGBA) {
	b := dst.Bounds()
	x0, y0 := max(0, x), max(0, y)
	x1, y1 := min(b.Dx(), x+w), min(b.Dy(), y+h)
	if x0 >= x1 || y0 >= y1 || c.A == 0 {
		return
	}
	if c.A >= 253 {
		for py := y0; py < y1; py++ {
			off := py*dst.Stride + x0*4
			for px := x0; px < x1; px++ {
				dst.Pix[off], dst.Pix[off+1], dst.Pix[off+2], dst.Pix[off+3] = c.R, c.G, c.B, 255
				off += 4
			}
		}
		return
	}
	a := uint32(c.A)
	inv := 255 - a
	for py := y0; py < y1; py++ {
		off := py*dst.Stride + x0*4
		for px := x0; px < x1; px++ {
			dst.Pix[off] = uint8((uint32(c.R)*a + uint32(dst.Pix[off])*inv) >> 8)
			dst.Pix[off+1] = uint8((uint32(c.G)*a + uint32(dst.Pix[off+1])*inv) >> 8)
			dst.Pix[off+2] = uint8((uint32(c.B)*a + uint32(dst.Pix[off+2])*inv) >> 8)
			dst.Pix[off+3] = 255
			off += 4
		}
	}
}

func fillRoundRect(dst *image.RGBA, x, y, w, h, r int, c color.RGBA) {
	if r <= 0 {
		fillRect(dst, x, y, w, h, c)
		return
	}
	r = min(r, min(w/2, h/2))
	b := dst.Bounds()
	for dy := 0; dy < h; dy++ {
		py := y + dy
		if py < 0 || py >= b.Dy() {
			continue
		}
		inset := 0
		if dy < r {
			dd := float64(r - dy - 1)
			inset = r - int(math.Sqrt(float64(r*r)-dd*dd)+0.5)
		} else if dy >= h-r {
			dd := float64(dy - (h - r))
			inset = r - int(math.Sqrt(float64(r*r)-dd*dd)+0.5)
		}
		fillRect(dst, x+inset, py, w-2*inset, 1, c)
	}
}

func drawRoundBorder(dst *image.RGBA, x, y, w, h, r int, c color.RGBA) {
	// Crisp hairline border using top/bottom/left/right edges & rounded corner pixels
	fillRect(dst, x+r, y, w-2*r, 1, c)
	fillRect(dst, x+r, y+h-1, w-2*r, 1, c)
	fillRect(dst, x, y+r, 1, h-2*r, c)
	fillRect(dst, x+w-1, y+r, 1, h-2*r, c)
	// Approximate rounded corner arcs
	for a := 0; a <= 90; a += 4 {
		rad := float64(a) * math.Pi / 180.0
		dx := int(math.Round(float64(r) * math.Cos(rad)))
		dy := int(math.Round(float64(r) * math.Sin(rad)))
		blendPx(dst, x+r-dx, y+r-dy, c)
		blendPx(dst, x+w-1-r+dx, y+r-dy, c)
		blendPx(dst, x+r-dx, y+h-1-r+dy, c)
		blendPx(dst, x+w-1-r+dx, y+h-1-r+dy, c)
	}
}

func blendPx(dst *image.RGBA, x, y int, c color.RGBA) {
	b := dst.Bounds()
	if x < 0 || y < 0 || x >= b.Dx() || y >= b.Dy() || c.A == 0 {
		return
	}
	off := y*dst.Stride + x*4
	if c.A >= 253 {
		dst.Pix[off], dst.Pix[off+1], dst.Pix[off+2], dst.Pix[off+3] = c.R, c.G, c.B, 255
		return
	}
	a := uint32(c.A)
	inv := 255 - a
	dst.Pix[off] = uint8((uint32(c.R)*a + uint32(dst.Pix[off])*inv) >> 8)
	dst.Pix[off+1] = uint8((uint32(c.G)*a + uint32(dst.Pix[off+1])*inv) >> 8)
	dst.Pix[off+2] = uint8((uint32(c.B)*a + uint32(dst.Pix[off+2])*inv) >> 8)
	dst.Pix[off+3] = 255
}

func drawCard(dst *image.RGBA, x, y, w, h, r int, fill, border color.RGBA) {
	fillRoundRect(dst, x, y, w, h, r, fill)
	drawRoundBorder(dst, x, y, w, h, r, border)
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
	w := measureText(text, size, bold)
	drawText(dst, rightX-w, y, text, size, bold, col)
}

func drawTextCenter(dst *image.RGBA, cx, y int, text string, size int, bold bool, col color.RGBA) {
	w := measureText(text, size, bold)
	drawText(dst, cx-w/2, y, text, size, bold, col)
}

func drawPortixLogo(dst *image.RGBA, x, y, size int) {
	fillRoundRect(dst, x, y, size, size, size/4, ColGold)
	fSize := int(float64(size) * 0.62)
	drawTextCenter(dst, x+size/2, y+size/2+fSize/3, "P", fSize, true, ColGoldDark)
}

func drawPill(dst *image.RGBA, x, y int, text string, size int, bg, fg, border color.RGBA) int {
	tw := measureText(text, size, true)
	pw := tw + 20
	ph := size + 12
	fillRoundRect(dst, x, y, pw, ph, ph/2, bg)
	drawRoundBorder(dst, x, y, pw, ph, ph/2, border)
	drawTextCenter(dst, x+pw/2, y+ph/2+size/3, text, size, true, fg)
	return pw
}

func drawProgressBar(dst *image.RGBA, x, y, w, h int, frac float64, fg color.RGBA) {
	if frac < 0 {
		frac = 0
	}
	if frac > 1 {
		frac = 1
	}
	fillRoundRect(dst, x, y, w, h, h/2, ColContent)
	drawRoundBorder(dst, x, y, w, h, h/2, ColBorder)
	fw := int(float64(w) * frac)
	if fw > h {
		fillRoundRect(dst, x, y, fw, h, h/2, fg)
	}
}

func drawQRCode(dst *image.RGBA, x, y, size int, payload string) {
	q, err := qrcode.New(payload, qrcode.Medium)
	if err != nil {
		return
	}
	bm := q.Bitmap()
	if len(bm) == 0 {
		return
	}
	fillRoundRect(dst, x, y, size, size, 8, color.RGBA{255, 255, 255, 255})
	pad := 6
	inner := size - pad*2
	cell := inner / len(bm)
	if cell < 1 {
		cell = 1
	}
	ox := x + (size-cell*len(bm))/2
	oy := y + (size-cell*len(bm))/2
	dark := color.RGBA{12, 13, 17, 255}
	for r, row := range bm {
		for c, on := range row {
			if on {
				fillRect(dst, ox+c*cell, oy+r*cell, cell, cell, dark)
			}
		}
	}
}

// HitRect stores a clickable UI rectangle.
type HitRect struct {
	X, Y, W, H int
}

func (r HitRect) Contains(px, py int) bool {
	return px >= r.X && px < r.X+r.W && py >= r.Y && py < r.Y+r.H
}

var (
	bgCacheMu sync.Mutex
	bgCacheW  int
	bgCacheH  int
	bgCache   *image.RGBA
)

// getAmbientBg returns a cached full-screen Obsidian radial glow backdrop (like Ubuntu/Win11 Setup).
func getAmbientBg(w, h int) *image.RGBA {
	bgCacheMu.Lock()
	defer bgCacheMu.Unlock()
	if bgCache != nil && bgCacheW == w && bgCacheH == h {
		return bgCache
	}
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	gx1, gy1 := float64(w)*0.16, float64(h)*0.18
	gx2, gy2 := float64(w)*0.86, float64(h)*0.84
	maxD := float64(w) * 0.62
	for y := 0; y < h; y++ {
		fy := float64(y)
		off := y * img.Stride
		for x := 0; x < w; x++ {
			fx := float64(x)
			// Base obsidian #090b10
			r, g, b := 9.0, 11.0, 16.0
			// Soft warm gold glow top-left
			d1 := math.Hypot(fx-gx1, fy-gy1) / maxD
			if d1 < 1.0 {
				s := (1.0 - d1) * (1.0 - d1)
				r += 34.0 * s
				g += 24.0 * s
				b += 6.0 * s
			}
			// Soft deep sapphire glow bottom-right
			d2 := math.Hypot(fx-gx2, fy-gy2) / maxD
			if d2 < 1.0 {
				s := (1.0 - d2) * (1.0 - d2)
				r += 8.0 * s
				g += 22.0 * s
				b += 46.0 * s
			}
			if r > 255 {
				r = 255
			}
			if g > 255 {
				g = 255
			}
			if b > 255 {
				b = 255
			}
			img.Pix[off], img.Pix[off+1], img.Pix[off+2], img.Pix[off+3] = uint8(r), uint8(g), uint8(b), 255
			off += 4
		}
	}
	bgCacheW, bgCacheH, bgCache = w, h, img
	return img
}

func blitAmbientBg(dst *image.RGBA) {
	b := dst.Bounds()
	src := getAmbientBg(b.Dx(), b.Dy())
	copy(dst.Pix, src.Pix)
}

func drawShadowedWindow(dst *image.RGBA, x, y, w, h, r int, fill, border color.RGBA) {
	for i := 5; i >= 1; i-- {
		a := uint8(18 - i*2)
		fillRoundRect(dst, x-i, y+i+2, w+i*2, h+i*2, r+i, color.RGBA{0, 0, 0, a})
	}
	fillRoundRect(dst, x, y, w, h, r, fill)
	drawRoundBorder(dst, x, y, w, h, r, border)
}

func drawButton(dst *image.RGBA, x, y, w, h int, label string, style string, hovered bool) HitRect {
	var bg, fg, brd color.RGBA
	switch style {
	case "primary":
		bg = ColGold
		fg = ColGoldDark
		brd = ColGold
		if hovered {
			bg = color.RGBA{235, 188, 82, 255}
			brd = bg
		}
	case "danger":
		bg = ColRose
		fg = color.RGBA{255, 255, 255, 255}
		brd = ColRose
		if hovered {
			bg = color.RGBA{250, 92, 92, 255}
		}
	case "disabled":
		bg = color.RGBA{28, 32, 44, 255}
		fg = ColDim
		brd = ColBorder
	default: // secondary
		bg = ColCardHi
		fg = ColText
		brd = ColBorder
		if hovered {
			bg = color.RGBA{42, 48, 66, 255}
			brd = ColMuted
		}
	}
	fillRoundRect(dst, x, y, w, h, 8, bg)
	drawRoundBorder(dst, x, y, w, h, 8, brd)
	drawTextCenter(dst, x+w/2, y+h/2+4, label, 13, true, fg)
	return HitRect{X: x, Y: y, W: w, H: h}
}

func drawCheckCircle(dst *image.RGBA, cx, cy, r int, bg, fg color.RGBA) {
	fillRoundRect(dst, cx-r, cy-r, r*2, r*2, r, bg)
	// Crisp vector checkmark
	for i := 0; i < r/2; i++ {
		blendPx(dst, cx-r/2+i, cy+i, fg)
		blendPx(dst, cx-r/2+i, cy+i+1, fg)
	}
	for i := 0; i <= r; i++ {
		blendPx(dst, cx+i-r/4, cy+r/2-i, fg)
		blendPx(dst, cx+i-r/4, cy+r/2-i+1, fg)
	}
}

func drawRadioCircle(dst *image.RGBA, cx, cy, r int, selected bool) {
	drawRoundBorder(dst, cx-r, cy-r, r*2, r*2, r, func() color.RGBA {
		if selected {
			return ColGold
		}
		return ColDim
	}())
	if selected {
		ir := max(3, r-4)
		fillRoundRect(dst, cx-ir, cy-ir, ir*2, ir*2, ir, ColGold)
	}
}

func drawCursor(dst *image.RGBA, x, y int) {
	// Crisp 18px Windows/macOS-style arrow cursor with dark border + pure white fill
	rows := []string{
		"X",
		"XX",
		"XOX",
		"XOOX",
		"XOOOX",
		"XOOOOX",
		"XOOOOOX",
		"XOOOOOOX",
		"XOOOOOOOX",
		"XOOOOOOOOX",
		"XOOOOOXXXXX",
		"XOOXOOX",
		"XOX XOOX",
		"XX  XOOX",
		"X    XOOX",
		"     XOOX",
		"      XX",
	}
	dark := color.RGBA{10, 12, 16, 255}
	white := color.RGBA{255, 255, 255, 255}
	for dy, row := range rows {
		for dx, ch := range row {
			if ch == 'X' {
				blendPx(dst, x+dx, y+dy, dark)
			} else if ch == 'O' {
				blendPx(dst, x+dx, y+dy, white)
			}
		}
	}
}

func classifyLogColor(raw string) color.RGBA {
	low := strings.ToLower(raw)
	if strings.Contains(low, "err") || strings.Contains(low, "fail") || strings.Contains(low, "panic") || strings.Contains(low, "error") {
		return ColRose
	}
	if strings.Contains(low, "wrn") || strings.Contains(low, "warn") || strings.Contains(low, "timeout") {
		return ColAmber
	}
	if strings.Contains(low, "ok") || strings.Contains(low, "ready") || strings.Contains(low, "active") || strings.Contains(low, "passed") || strings.Contains(low, "registered") {
		return ColEmerald
	}
	return ColMuted
}
