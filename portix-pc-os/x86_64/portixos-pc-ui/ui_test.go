package main

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

func TestPixelFormatAndPackRow(t *testing.T) {
	// BGRA / XRGB8888 (typical Intel i915 / VMware vmwgfx)
	// Linux fb_var_screeninfo offsets: bpp@24, red.offset@32, green.offset@44, blue.offset@56
	vinfo := make([]byte, 160)
	binary.LittleEndian.PutUint32(vinfo[24:28], 32)
	binary.LittleEndian.PutUint32(vinfo[32:36], 16) // red offset
	binary.LittleEndian.PutUint32(vinfo[44:48], 8)  // green offset
	binary.LittleEndian.PutUint32(vinfo[56:60], 0)  // blue offset
	pf := DetectPixelFormat(vinfo)
	if !pf.IsBGRA || pf.IsRGB565 {
		t.Fatalf("expected BGRA, got %+v", pf)
	}
	src := []byte{0xD9, 0xA7, 0x38, 0xFF} // Gold R=D9 G=A7 B=38
	dst := make([]byte, 4)
	PackRow(src, dst, 1, pf)
	if dst[0] != 0x38 || dst[1] != 0xA7 || dst[2] != 0xD9 {
		t.Fatalf("BGRA swap failed: got %x %x %x", dst[0], dst[1], dst[2])
	}

	// RGB565 (16bpp legacy VESA fallback)
	binary.LittleEndian.PutUint32(vinfo[24:28], 16)
	pf16 := DetectPixelFormat(vinfo)
	if !pf16.IsRGB565 {
		t.Fatalf("expected RGB565, got %+v", pf16)
	}
	dst16 := make([]byte, 2)
	PackRow([]byte{0xFF, 0x00, 0x00, 0xFF}, dst16, 1, pf16) // pure red = 0xF800
	if binary.LittleEndian.Uint16(dst16) != 0xF800 {
		t.Fatalf("RGB565 red failed: got 0x%x", binary.LittleEndian.Uint16(dst16))
	}

	// mapAbs bounds check for VMware VMMouse EV_ABS
	if got := mapAbs(0, 0, 65535, 1280); got != 0 {
		t.Fatalf("mapAbs min failed: %d", got)
	}
	if got := mapAbs(65535, 0, 65535, 1280); got != 1279 {
		t.Fatalf("mapAbs max failed: %d", got)
	}
}

func TestParseLsblkJSONLocksBootMedia(t *testing.T) {
	raw := []byte(`{"blockdevices":[
		{"name":"sda","path":"/dev/sda","model":"Toshiba MK5055GSX","size":500107862016,"tran":"sata"},
		{"name":"sdb","path":"/dev/sdb","model":"SanDisk Ultra","size":32000000000,"tran":"usb"},
		{"name":"loop0","path":"/dev/loop0","model":"","size":100000,"tran":""}
	]}`)
	disks := ParseLsblkJSON(raw, "/dev/sdb1")
	if len(disks) != 2 {
		t.Fatalf("expected 2 real disks (loop0 excluded), got %d", len(disks))
	}
	if disks[0].IsBoot || !disks[1].IsBoot {
		t.Fatalf("boot lock wrong: %+v", disks)
	}
}

func TestOffscreenRenders(t *testing.T) {
	tmp := t.TempDir()
	snap := DemoSnapshot()
	fb := NewOffscreenFB(1366, 768)
	RenderHUD(fb, snap, 0, 0, 0, false)
	out := filepath.Join(tmp, "hud.png")
	if err := fb.SavePNG(out); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(out); err != nil || st.Size() < 10000 {
		t.Fatalf("expected non-empty HUD PNG, err=%v", err)
	}
	RenderInstaller(fb, NewInstallerState(snap.Disks))
	if err := fb.SavePNG(filepath.Join(tmp, "installer.png")); err != nil {
		t.Fatal(err)
	}
}
