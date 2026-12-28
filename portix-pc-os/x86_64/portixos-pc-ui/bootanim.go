package main

import (
	"time"
)

// RenderBootFrame draws a crisp widescreen boot/exit splash frame.
func RenderBootFrame(fb *Framebuffer, frac float64, stage string, title string) {
	dst := fb.Canvas
	w, h := fb.Width, fb.Height
	fillRect(dst, 0, 0, w, h, ColBg)

	cx, cy := w/2, h/2-20
	drawPortixLogo(dst, cx-36, cy-82, 72)
	drawTextCenter(dst, cx, cy+26, title, 28, true, ColText)
	drawTextCenter(dst, cx, cy+54, "by Muhammed Hashir M  •  hashir.one", 14, false, ColMuted)

	barW := min(360, w-120)
	drawProgressBar(dst, cx-barW/2, cy+86, barW, 8, frac, ColGold)
	drawTextCenter(dst, cx, cy+118, stage, 13, false, ColMuted)
}

// RunBootAnim plays a smooth 3.6s PortixOS PC boot sequence.
func RunBootAnim(fb *Framebuffer) {
	stages := []struct {
		frac float64
		text string
	}{
		{0.18, "Loading Linux LTS (x86-64-v1) & Intel i915 framebuffer..."},
		{0.42, "Applying portix-seed.env & expanding persistent ext4..."},
		{0.68, "Enabling laptop lid-close protection & multi-NIC firewall..."},
		{0.92, "Starting Docker overlay2, Nginx, PHP 8.3 & Portix Panel..."},
		{1.00, "Ready."},
	}
	for _, st := range stages {
		RenderBootFrame(fb, st.frac, st.text, "PortixOS PC")
		fb.Present()
		time.Sleep(650 * time.Millisecond)
	}
}

// RunExitAnim shows shutdown or reboot splash.
func RunExitAnim(fb *Framebuffer, mode string) {
	title := "Shutting down PortixOS PC"
	stage := "Stopping tunnels, Docker, MariaDB & syncing disks..."
	if mode == "reboot" {
		title = "Restarting PortixOS PC"
		stage = "Flushing buffers and preparing reboot..."
	}
	RenderBootFrame(fb, 0.72, stage, title)
	fb.Present()
	time.Sleep(1200 * time.Millisecond)
	if mode == "shutdown" {
		fb.Sleep()
	}
}
