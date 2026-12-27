package main

import (
	"encoding/binary"
	"fmt"
	"image"
	"os"
	"strings"
	"sync"
	"syscall"
	"unsafe"
)

const (
	fbioGetVScreenInfo = 0x4600
	fbioPutVScreenInfo = 0x4601
	fbioGetFScreenInfo = 0x4602
	fbioPanDisplay     = 0x4606
	fbioBlank          = 0x4611
	fbActivateForce    = 0x80
	fbBlankUnblank     = 0
	fbBlankPowerDown   = 4

	blPowerPath      = "/sys/class/backlight/panel/bl_power"
	blBrightnessPath = "/sys/class/backlight/panel/brightness"
	fbBlankPath      = "/sys/class/graphics/fb0/blank"
	defaultBright    = 175
)

type Framebuffer struct {
	mu      sync.Mutex
	file    *os.File
	mem     []byte
	vinfo   [160]byte
	Width   int
	Height  int
	LineLen int
	SmemLen int
	Canvas     *image.RGBA
	awake      bool
	brightness int
}

func ioctl(fd uintptr, req uintptr, arg unsafe.Pointer) error {
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, req, uintptr(arg))
	if errno != 0 {
		return errno
	}
	return nil
}

func OpenFB(path string) (*Framebuffer, error) {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	fb := &Framebuffer{file: f}
	var finfo [80]byte
	if err := ioctl(f.Fd(), fbioGetVScreenInfo, unsafe.Pointer(&fb.vinfo[0])); err != nil {
		f.Close()
		return nil, fmt.Errorf("FBIOGET_VSCREENINFO: %w", err)
	}
	if err := ioctl(f.Fd(), fbioGetFScreenInfo, unsafe.Pointer(&finfo[0])); err != nil {
		f.Close()
		return nil, fmt.Errorf("FBIOGET_FSCREENINFO: %w", err)
	}
	fb.Width = int(binary.LittleEndian.Uint32(fb.vinfo[0:4]))
	fb.Height = int(binary.LittleEndian.Uint32(fb.vinfo[4:8]))
	fb.SmemLen = int(binary.LittleEndian.Uint32(finfo[24:28]))
	fb.LineLen = int(binary.LittleEndian.Uint32(finfo[48:52]))
	if fb.Width <= 0 || fb.Height <= 0 || fb.SmemLen <= 0 {
		f.Close()
		return nil, fmt.Errorf("invalid fb geometry %dx%d smem=%d", fb.Width, fb.Height, fb.SmemLen)
	}
	if fb.LineLen < fb.Width*4 {
		fb.LineLen = fb.Width * 4
	}

	// Ensure DECON is unblanked and win_regs populated before mmap/pan
	fb.Wake(defaultBright)
	binary.LittleEndian.PutUint32(fb.vinfo[128:132], fbActivateForce)
	_ = ioctl(f.Fd(), fbioPutVScreenInfo, unsafe.Pointer(&fb.vinfo[0]))

	mem, err := syscall.Mmap(int(f.Fd()), 0, fb.SmemLen, syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_SHARED)
	if err != nil {
		f.Close()
		return nil, fmt.Errorf("mmap %d bytes: %w", fb.SmemLen, err)
	}
	fb.mem = mem
	fb.Canvas = image.NewRGBA(image.Rect(0, 0, fb.Width, fb.Height))
	return fb, nil
}

func (fb *Framebuffer) Close() {
	fb.mu.Lock()
	defer fb.mu.Unlock()
	if fb.mem != nil {
		_ = syscall.Munmap(fb.mem)
		fb.mem = nil
	}
	if fb.file != nil {
		_ = fb.file.Close()
		fb.file = nil
	}
}

func ioctlInt(fd uintptr, req uintptr, val uintptr) error {
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, req, val)
	if errno != 0 {
		return errno
	}
	return nil
}

func (fb *Framebuffer) Wake(brightness int) {
	fb.mu.Lock()
	defer fb.mu.Unlock()
	if brightness <= 0 {
		if fb.brightness > 0 {
			brightness = fb.brightness
		} else {
			brightness = defaultBright
		}
	}
	brightness = max(18, min(255, brightness))
	fb.brightness = brightness
	_ = os.WriteFile(fbBlankPath, []byte("0\n"), 0644)
	_ = ioctlInt(fb.file.Fd(), fbioBlank, fbBlankUnblank)
	_ = os.WriteFile(blPowerPath, []byte("0\n"), 0644)
	_ = os.WriteFile(blBrightnessPath, []byte(fmt.Sprintf("%d\n", brightness)), 0644)
	fb.awake = true
}

func (fb *Framebuffer) SetBrightness(brightness int) int {
	fb.mu.Lock()
	defer fb.mu.Unlock()
	brightness = max(18, min(255, brightness))
	fb.brightness = brightness
	if fb.awake {
		_ = os.WriteFile(blBrightnessPath, []byte(fmt.Sprintf("%d\n", brightness)), 0644)
	}
	return brightness
}

func (fb *Framebuffer) Brightness() int {
	fb.mu.Lock()
	defer fb.mu.Unlock()
	if fb.brightness <= 0 {
		return defaultBright
	}
	return fb.brightness
}

func (fb *Framebuffer) Sleep() {
	fb.mu.Lock()
	defer fb.mu.Unlock()
	_ = os.WriteFile(blBrightnessPath, []byte("0\n"), 0644)
	_ = os.WriteFile(blPowerPath, []byte("4\n"), 0644)
	_ = os.WriteFile(fbBlankPath, []byte("4\n"), 0644)
	_ = ioctlInt(fb.file.Fd(), fbioBlank, fbBlankPowerDown)
	fb.awake = false
}

func (fb *Framebuffer) IsAwake() bool {
	fb.mu.Lock()
	awake := fb.awake
	fb.mu.Unlock()
	if awake {
		return true
	}
	if b, err := os.ReadFile(blPowerPath); err == nil {
		return strings.TrimSpace(string(b)) == "0"
	}
	return true
}

// Present copies Canvas (RGBA byte order, matching SM-G570F decon_7570 scanout!)
// into the mapped DMA buffer and triggers FBIOPAN_DISPLAY.
func (fb *Framebuffer) Present() {
	fb.mu.Lock()
	defer fb.mu.Unlock()
	if fb.mem == nil || fb.Canvas == nil {
		return
	}
	rowBytes := fb.Width * 4
	if fb.LineLen == rowBytes && len(fb.Canvas.Pix) <= len(fb.mem) {
		copy(fb.mem[:len(fb.Canvas.Pix)], fb.Canvas.Pix)
	} else {
		for y := 0; y < fb.Height; y++ {
			srcOff := y * fb.Canvas.Stride
			dstOff := y * fb.LineLen
			if dstOff+rowBytes > len(fb.mem) {
				break
			}
			copy(fb.mem[dstOff:dstOff+rowBytes], fb.Canvas.Pix[srcOff:srcOff+rowBytes])
		}
	}
	// Reset xoffset/yoffset = 0 and push frame to panel DMA
	binary.LittleEndian.PutUint32(fb.vinfo[16:20], 0)
	binary.LittleEndian.PutUint32(fb.vinfo[20:24], 0)
	_ = ioctl(fb.file.Fd(), fbioPanDisplay, unsafe.Pointer(&fb.vinfo[0]))
}
