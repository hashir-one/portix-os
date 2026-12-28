package main

import (
	"encoding/binary"
	"image"
	"image/png"
	"os"
	"sync"
)

// PixelFormat describes the Linux fb0 bit layout detected at runtime.
type PixelFormat struct {
	BPP         int // 16 or 32
	RedOffset   uint32
	GreenOffset uint32
	BlueOffset  uint32
	IsRGB565    bool
	IsBGRA      bool
}

// Framebuffer wraps /dev/fb0 (or an offscreen headless Canvas for PNG test renders).
type Framebuffer struct {
	mu          sync.Mutex
	file        *os.File
	ttyFile     *os.File
	mem         []byte
	vinfo       [160]byte
	Width       int
	Height      int
	LineLen     int
	SmemLen     int
	Format      PixelFormat
	Canvas      *image.RGBA
	awake       bool
	kdGraphics  bool
}

// NewOffscreenFB builds an in-memory canvas for unit tests and PNG preview renders.
func NewOffscreenFB(w, h int) *Framebuffer {
	return &Framebuffer{
		Width:  w,
		Height: h,
		Format: PixelFormat{BPP: 32, RedOffset: 16, GreenOffset: 8, BlueOffset: 0, IsBGRA: true},
		Canvas: image.NewRGBA(image.Rect(0, 0, w, h)),
		awake:  true,
	}
}

// DetectPixelFormat decodes Linux fb_var_screeninfo bitfields:
// bits_per_pixel@24, red.offset@32, green.offset@44, blue.offset@56.
func DetectPixelFormat(vinfo []byte) PixelFormat {
	if len(vinfo) < 68 {
		return PixelFormat{BPP: 32, RedOffset: 16, GreenOffset: 8, BlueOffset: 0, IsBGRA: true}
	}
	bpp := int(binary.LittleEndian.Uint32(vinfo[24:28]))
	rOff := binary.LittleEndian.Uint32(vinfo[32:36])
	gOff := binary.LittleEndian.Uint32(vinfo[44:48])
	bOff := binary.LittleEndian.Uint32(vinfo[56:60])
	pf := PixelFormat{
		BPP:         bpp,
		RedOffset:   rOff,
		GreenOffset: gOff,
		BlueOffset:  bOff,
	}
	if bpp == 16 {
		pf.IsRGB565 = true
	} else if rOff == 16 && bOff == 0 {
		pf.IsBGRA = true
	}
	return pf
}

// PackRow converts one RGBA row into the exact byte order required by pf.
func PackRow(srcRGBA []byte, dst []byte, width int, pf PixelFormat) {
	if pf.IsRGB565 {
		for x := 0; x < width; x++ {
			si := x * 4
			di := x * 2
			r := uint16(srcRGBA[si]) >> 3
			g := uint16(srcRGBA[si+1]) >> 2
			b := uint16(srcRGBA[si+2]) >> 3
			val := (r << 11) | (g << 5) | b
			dst[di] = byte(val)
			dst[di+1] = byte(val >> 8)
		}
		return
	}
	if pf.IsBGRA {
		for x := 0; x < width; x++ {
			si := x * 4
			dst[si] = srcRGBA[si+2]
			dst[si+1] = srcRGBA[si+1]
			dst[si+2] = srcRGBA[si]
			dst[si+3] = 255
		}
		return
	}
	copy(dst[:width*4], srcRGBA[:width*4])
}

// SavePNG dumps Canvas to disk for visual verification.
func (fb *Framebuffer) SavePNG(path string) error {
	fb.mu.Lock()
	defer fb.mu.Unlock()
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return png.Encode(f, fb.Canvas)
}
