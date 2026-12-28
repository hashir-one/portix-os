//go:build linux

package main

import (
	"encoding/binary"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

const (
	fbioGetVScreenInfo = 0x4600
	fbioGetFScreenInfo = 0x4602
	fbioPanDisplay     = 0x4606
	fbioBlank          = 0x4611
	fbBlankUnblank     = 0
	fbBlankPowerDown   = 4
	kdSetMode          = 0x4B3A
	kdText             = 0x00
	kdGraphics         = 0x01
	vtActivate         = 0x5606
	vtWaitActive       = 0x5607
	fbBlankPath        = "/sys/class/graphics/fb0/blank"
	lidStatePath       = "/run/portixos-lid-state"
)

func ioctlPtr(fd, req uintptr, arg unsafe.Pointer) error {
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, req, uintptr(arg))
	if errno != 0 {
		return errno
	}
	return nil
}

func ioctlVal(fd, req, val uintptr) error {
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, req, val)
	if errno != 0 {
		return errno
	}
	return nil
}

// OpenFB opens /dev/fb0 across Intel i915, VMware vmwgfx, VirtualBox, and VESA/simpledrm.
func OpenFB(path string) (*Framebuffer, error) {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	fb := &Framebuffer{file: f, awake: true}
	var finfo [80]byte
	if err := ioctlPtr(f.Fd(), fbioGetVScreenInfo, unsafe.Pointer(&fb.vinfo[0])); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("FBIOGET_VSCREENINFO: %w", err)
	}
	if err := ioctlPtr(f.Fd(), fbioGetFScreenInfo, unsafe.Pointer(&finfo[0])); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("FBIOGET_FSCREENINFO: %w", err)
	}
	fb.Width = int(binary.LittleEndian.Uint32(fb.vinfo[0:4]))
	fb.Height = int(binary.LittleEndian.Uint32(fb.vinfo[4:8]))
	fb.SmemLen = int(binary.LittleEndian.Uint32(finfo[24:28]))
	fb.LineLen = int(binary.LittleEndian.Uint32(finfo[48:52]))
	fb.Format = DetectPixelFormat(fb.vinfo[:])
	if fb.Width <= 0 || fb.Height <= 0 || fb.SmemLen <= 0 {
		_ = f.Close()
		return nil, fmt.Errorf("invalid fb geometry %dx%d smem=%d", fb.Width, fb.Height, fb.SmemLen)
	}
	bppBytes := 4
	if fb.Format.IsRGB565 {
		bppBytes = 2
	}
	if fb.LineLen < fb.Width*bppBytes {
		fb.LineLen = fb.Width * bppBytes
	}
	mem, err := syscall.Mmap(int(f.Fd()), 0, fb.SmemLen, syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_SHARED)
	if err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("mmap %d bytes: %w", fb.SmemLen, err)
	}
	fb.mem = mem
	fb.Canvas = image.NewRGBA(image.Rect(0, 0, fb.Width, fb.Height))
	fb.enterGraphicsMode()
	fb.Wake()
	return fb, nil
}

// enterGraphicsMode switches tty1 to KD_GRAPHICS so kernel fbcon stops painting
// text boxes, cursors, or login prompts on top of our GUI. Ctrl+Alt+F2 still works!
func (fb *Framebuffer) enterGraphicsMode() {
	for _, p := range []string{"/dev/tty1", "/dev/tty0"} {
		tf, err := os.OpenFile(p, os.O_RDWR, 0)
		if err != nil {
			continue
		}
		// Activate tty1 cleanly if running on tty1 (non-fatal if unsupported)
		if p == "/dev/tty1" {
			_ = ioctlVal(tf.Fd(), vtActivate, 1)
			_ = ioctlVal(tf.Fd(), vtWaitActive, 1)
		}
		if err := ioctlVal(tf.Fd(), kdSetMode, kdGraphics); err == nil {
			// Clear any previous text buffer silently
			_, _ = tf.WriteString("\033[2J\033[H\033[?25l")
			fb.ttyFile = tf
			fb.kdGraphics = true
			return
		}
		_ = tf.Close()
	}
}

// Close releases mmap and cleanly restores KD_TEXT mode on the TTY.
func (fb *Framebuffer) Close() {
	fb.mu.Lock()
	defer fb.mu.Unlock()
	if fb.ttyFile != nil {
		if fb.kdGraphics {
			_, _ = fb.ttyFile.WriteString("\033[?25h")
			_ = ioctlVal(fb.ttyFile.Fd(), kdSetMode, kdText)
			fb.kdGraphics = false
		}
		_ = fb.ttyFile.Close()
		fb.ttyFile = nil
	}
	if fb.mem != nil {
		_ = syscall.Munmap(fb.mem)
		fb.mem = nil
	}
	if fb.file != nil {
		_ = fb.file.Close()
		fb.file = nil
	}
}

var (
	lidCacheMu   sync.Mutex
	lidCacheAt   time.Time
	lidCacheVal  bool
)

// IsLidClosed reports whether acpid flagged the laptop lid shut (cached 250ms to avoid 30 sysfs reads/sec).
func IsLidClosed() bool {
	lidCacheMu.Lock()
	if time.Since(lidCacheAt) < 250*time.Millisecond {
		v := lidCacheVal
		lidCacheMu.Unlock()
		return v
	}
	lidCacheMu.Unlock()

	closed := false
	if b, err := os.ReadFile(lidStatePath); err == nil {
		closed = strings.Contains(strings.ToLower(string(b)), "closed")
	} else {
		matches, _ := filepath.Glob("/proc/acpi/button/lid/*/state")
		for _, m := range matches {
			if b, err := os.ReadFile(m); err == nil && strings.Contains(strings.ToLower(string(b)), "closed") {
				closed = true
				break
			}
		}
	}
	lidCacheMu.Lock()
	lidCacheVal = closed
	lidCacheAt = time.Now()
	lidCacheMu.Unlock()
	return closed
}

// Wake restores backlight and unblanks /dev/fb0.
func (fb *Framebuffer) Wake() {
	fb.mu.Lock()
	defer fb.mu.Unlock()
	fb.awake = true
	if fb.file == nil {
		return
	}
	_ = os.WriteFile(fbBlankPath, []byte("0\n"), 0644)
	_ = ioctlVal(fb.file.Fd(), fbioBlank, fbBlankUnblank)
	setAllBacklights(true)
}

// Sleep blanks /dev/fb0 and turns off laptop LCD backlights.
func (fb *Framebuffer) Sleep() {
	fb.mu.Lock()
	defer fb.mu.Unlock()
	fb.awake = false
	if fb.file == nil {
		return
	}
	setAllBacklights(false)
	_ = os.WriteFile(fbBlankPath, []byte("4\n"), 0644)
	_ = ioctlVal(fb.file.Fd(), fbioBlank, fbBlankPowerDown)
}

func setAllBacklights(on bool) {
	pct := 75
	if b, err := os.ReadFile("/etc/portix/screen-brightness"); err == nil {
		v := 0
		if _, err := fmt.Sscanf(strings.TrimSpace(string(b)), "%d", &v); err == nil && v >= 10 && v <= 100 {
			pct = v
		}
	}
	dirs, _ := filepath.Glob("/sys/class/backlight/*")
	for _, d := range dirs {
		if on {
			_ = os.WriteFile(filepath.Join(d, "bl_power"), []byte("0\n"), 0644)
			mx := 200
			if b, err := os.ReadFile(filepath.Join(d, "max_brightness")); err == nil {
				fmt.Sscanf(strings.TrimSpace(string(b)), "%d", &mx)
			}
			val := (mx * pct) / 100
			if val < 1 {
				val = 1
			}
			_ = os.WriteFile(filepath.Join(d, "brightness"), []byte(fmt.Sprintf("%d\n", val)), 0644)
		} else {
			_ = os.WriteFile(filepath.Join(d, "brightness"), []byte("0\n"), 0644)
			_ = os.WriteFile(filepath.Join(d, "bl_power"), []byte("4\n"), 0644)
		}
	}
}

// Present converts Canvas rows to the active PixelFormat via L2-cached rowBuf burst copy,
// and cleanly overlays the dirty-rect cursor sprite without mutating Canvas.
func (fb *Framebuffer) Present() {
	fb.mu.Lock()
	defer fb.mu.Unlock()
	if fb.mem == nil || fb.Canvas == nil || !fb.awake || IsLidClosed() {
		return
	}
	bppBytes := fb.bppBytes()
	rowBytes := fb.Width * bppBytes
	if cap(fb.rowBuf) < rowBytes {
		fb.rowBuf = make([]byte, rowBytes)
	}
	rb := fb.rowBuf[:rowBytes]
	for y := 0; y < fb.Height; y++ {
		dstOff := y * fb.LineLen
		if dstOff+rowBytes > len(fb.mem) {
			break
		}
		srcOff := y * fb.Canvas.Stride
		PackRow(fb.Canvas.Pix[srcOff:srcOff+fb.Width*4], rb, fb.Width, fb.Format)
		copy(fb.mem[dstOff:dstOff+rowBytes], rb)
	}
	fb.cursorDrawn = false
	if fb.cursorShow {
		fb.drawCursorPatchLocked(fb.cursorX, fb.cursorY)
	}
}
