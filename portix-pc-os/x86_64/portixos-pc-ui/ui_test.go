package main

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

func TestMoveCursorFastRestoresBackground(t *testing.T) {
	fb := NewOffscreenFB(120, 80)
	fb.mem = make([]byte, fb.Width*fb.Height*4)
	for i := range fb.mem {
		fb.mem[i] = byte((i * 7) & 0xFF)
	}
	orig := append([]byte(nil), fb.mem...)

	fb.MoveCursorFast(10, 10)
	if bytes.Equal(orig, fb.mem) {
		t.Fatal("expected cursor draw to modify fb.mem")
	}
	fb.MoveCursorFast(60, 40)
	// Old patch (10,10) must be restored byte-for-byte
	for dy := 0; dy < cursorSpriteH; dy++ {
		off := (10+dy)*fb.LineLen + 10*4
		row := cursorSpriteW * 4
		if !bytes.Equal(orig[off:off+row], fb.mem[off:off+row]) {
			t.Fatalf("old cursor patch row %d not restored cleanly", dy)
		}
	}
}

func TestPasswordStrengthAndAsyncInstallMsg(t *testing.T) {
	if s, _ := PasswordStrength(""); s != 0 {
		t.Fatalf("expected 0 for empty pw, got %d", s)
	}
	if s, _ := PasswordStrength("abc"); s != 1 {
		t.Fatalf("expected 1 (Weak), got %d", s)
	}
	if s, _ := PasswordStrength("Portix@2026!"); s != 4 {
		t.Fatalf("expected 4 (Strong), got %d", s)
	}
	st := NewInstallerState(nil)
	st.Installing = true
	st.ApplyInstallMsg(installMsg{pct: 50, stage: "Extracting...", line: "[ 50%] Extracting..."})
	if st.Pct != 50 || len(st.Logs) != 1 {
		t.Fatalf("unexpected async state: pct=%d logs=%v", st.Pct, st.Logs)
	}
	st.ApplyInstallMsg(installMsg{pct: 100, done: true})
	if st.Installing || !st.Done {
		t.Fatalf("expected done=true installing=false")
	}
}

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
