package main

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPinHashVerifyAndLockConfigPerms(t *testing.T) {
	dir := t.TempDir()
	confPath := filepath.Join(dir, "hud-lock.conf")
	statePath := filepath.Join(dir, "lock-state.json")

	salt, hash, err := HashPIN("246810")
	if err != nil {
		t.Fatalf("HashPIN: %v", err)
	}
	if _, _, err := HashPIN("12"); err == nil {
		t.Fatalf("expected short PIN rejection")
	}
	cfg := LockConfig{
		Enabled:       true,
		PinSaltHex:    salt,
		PinHashHex:    hash,
		PinLen:        6,
		AutoLockSec:   180,
		LockOnSleep:   true,
		MaskEndpoints: true,
	}
	if err := SaveLockConfigTo(confPath, cfg); err != nil {
		t.Fatalf("SaveLockConfigTo: %v", err)
	}
	info, err := os.Stat(confPath)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if info.Mode().Perm()&0077 != 0 {
		t.Fatalf("expected 0600 perms, got %o", info.Mode().Perm())
	}

	loaded := LoadLockConfigFrom(confPath)
	if !loaded.Enabled || loaded.PinLen != 6 || !loaded.LockOnSleep || !loaded.MaskEndpoints {
		t.Fatalf("unexpected loaded config: %+v", loaded)
	}
	if !VerifyPIN(loaded, "246810") {
		t.Fatalf("expected valid PIN to verify")
	}
	if VerifyPIN(loaded, "246811") {
		t.Fatalf("expected wrong PIN to fail")
	}

	if err := ResetHUDLockConfigAt(confPath, statePath); err != nil {
		t.Fatalf("ResetHUDLockConfigAt: %v", err)
	}
	if LoadLockConfigFrom(confPath).Enabled {
		t.Fatalf("expected disabled after reset")
	}
}

func TestLockoutProgressionAndMasking(t *testing.T) {
	if lockoutDurationForFails(4) != 0 {
		t.Fatalf("expected 0 cooldown at 4 fails")
	}
	if lockoutDurationForFails(5) != 30*time.Second {
		t.Fatalf("expected 30s at 5 fails")
	}
	if lockoutDurationForFails(8) != 2*time.Minute {
		t.Fatalf("expected 2m at 8 fails")
	}
	if lockoutDurationForFails(10) != 5*time.Minute {
		t.Fatalf("expected 5m at 10 fails")
	}
	if got := maskDomain("portix.hashir.one"); got != "••••.hashir.one" {
		t.Fatalf("unexpected maskDomain: %q", got)
	}
	if got := maskDomain("localhost"); got != "••••••" {
		t.Fatalf("unexpected maskDomain single label: %q", got)
	}
	if got := maskIP("192.168.1.25"); got != "•••.•••.•••.•••" {
		t.Fatalf("unexpected maskIP: %q", got)
	}
}

func TestHUDLockGatesAndRenders(t *testing.T) {
	salt, hash, err := HashPIN("123456")
	if err != nil {
		t.Fatalf("HashPIN: %v", err)
	}
	fb := &Framebuffer{
		Width:  720,
		Height: 1280,
		Canvas: image.NewRGBA(image.Rect(0, 0, 720, 1280)),
	}
	app := NewApp(fb, nil, PageHUD, false)
	app.lockCfg = LockConfig{
		Enabled:       true,
		PinSaltHex:    salt,
		PinHashHex:    hash,
		PinLen:        6,
		AutoLockSec:   180,
		LockOnSleep:   true,
		MaskEndpoints: true,
	}
	app.hudLocked = true
	app.info.PanelDomain = "portix.hashir.one"
	app.info.SSHDomain = "ssh.hashir.one"
	app.info.WifiIP = "192.168.1.44"
	app.info.USBIP = "172.16.42.1"
	app.info.DirectIPv6Active = true
	app.info.SvcPanelTunnel = true
	app.info.SvcAppsTunnel = true
	app.info.ActiveCount = 8
	app.info.TotalSvcs = 8
	app.alertsSnap = AlertsSnapshot{
		Enabled:        true,
		Configured:     true,
		RecipientEmail: "owner@gmail.com",
		LastEvent:      "test",
	}

	// Render locked HUD
	app.render()
	// Long-press Home while locked must open PIN pad, NOT Power Options modal.
	app.handleEvent(InputEvent{Kind: EventKeyHomeLong})
	if app.modal.open || !app.pinModalOpen {
		t.Fatalf("expected PIN modal (not power menu) on Home long-press while locked")
	}

	outDir := os.Getenv("PORTIX_RENDER_DIR")
	save := func(name string) {
		if outDir == "" {
			return
		}
		f, err := os.Create(filepath.Join(outDir, name))
		if err != nil {
			t.Fatalf("create %s: %v", name, err)
		}
		defer f.Close()
		_ = png.Encode(f, fb.Canvas)
	}

	app.pinModalOpen = false
	app.render()
	save("lock_hud.png")

	// Render PIN pad modal
	app.openPinModal("unlock", "HUD Locked", "Enter PIN to unlock controls", 6, nil)
	app.handlePinDigit("1")
	app.handlePinDigit("2")
	app.render()
	save("lock_pinpad.png")

	// Render unlocked Security & Lock page
	app.pinModalOpen = false
	app.hudLocked = false
	app.page = PageSecurityLock
	app.navPos = 3
	app.render()
	save("lock_settings.png")

	// Render System page with new 4-chip row (Wizard | Boot Anim | Updates | Lock · ON)
	app.page = PageSystem
	app.navPos = 3
	app.render()
	save("lock_system.png")
}
