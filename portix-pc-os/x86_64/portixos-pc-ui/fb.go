//go:build linux

package main

import (
	"encoding/binary"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

const (
	fbioGetVScreenInfo = 0x4600
	fbioGetFScreenInfo = 0x4602
	fbioPanDisplay     = 0x4606
	fbioBlank          = 0x4611
	fbBlankUnblank     = 0
	fbBlankPowerDown   = 4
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
	fb.Wake()
	return fb, nil
}

// Close releases mmap and file descriptor.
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

// IsLidClosed reports whether acpid flagged the laptop lid shut.
func IsLidClosed() bool {
	if b, err := os.ReadFile(lidStatePath); err == nil {
		return strings.Contains(strings.ToLower(string(b)), "closed")
	}
	matches, _ := filepath.Glob("/proc/acpi/button/lid/*/state")
	for _, m := range matches {
		if b, err := os.ReadFile(m); err == nil && strings.Contains(strings.ToLower(string(b)), "closed") {
			return true
		}
	}
	return false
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
	dirs, _ := filepath.Glob("/sys/class/backlight/*")
	for _, d := range dirs {
		if on {
			_ = os.WriteFile(filepath.Join(d, "bl_power"), []byte("0\n"), 0644)
			mx := 200
			if b, err := os.ReadFile(filepath.Join(d, "max_brightness")); err == nil {
				fmt.Sscanf(strings.TrimSpace(string(b)), "%d", &mx)
			}
			_ = os.WriteFile(filepath.Join(d, "brightness"), []byte(fmt.Sprintf("%d\n", (mx*75)/100)), 0644)
		} else {
			_ = os.WriteFile(filepath.Join(d, "brightness"), []byte("0\n"), 0644)
			_ = os.WriteFile(filepath.Join(d, "bl_power"), []byte("4\n"), 0644)
		}
	}
}

// Present converts Canvas rows to the active PixelFormat and copies to /dev/fb0.
func (fb *Framebuffer) Present() {
	fb.mu.Lock()
	defer fb.mu.Unlock()
	if fb.mem == nil || fb.Canvas == nil || !fb.awake || IsLidClosed() {
		return
	}
	bppBytes := 4
	if fb.Format.IsRGB565 {
		bppBytes = 2
	}
	rowBytes := fb.Width * bppBytes
	for y := 0; y < fb.Height; y++ {
		dstOff := y * fb.LineLen
		if dstOff+rowBytes > len(fb.mem) {
			break
		}
		srcOff := y * fb.Canvas.Stride
		PackRow(fb.Canvas.Pix[srcOff:srcOff+fb.Width*4], fb.mem[dstOff:dstOff+rowBytes], fb.Width, fb.Format)
	}
	binary.LittleEndian.PutUint32(fb.vinfo[16:20], 0)
	binary.LittleEndian.PutUint32(fb.vinfo[20:24], 0)
	_ = ioctlPtr(fb.file.Fd(), fbioPanDisplay, unsafe.Pointer(&fb.vinfo[0]))
}
