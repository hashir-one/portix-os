package main

import (
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"
)

func main() {
	mode := flag.String("mode", "auto", "auto | bootanim | setup | installer | hud | shutdown | reboot")
	fbPath := flag.String("fb", "/dev/fb0", "Framebuffer device path")
	testRender := flag.String("test-render", "", "Render one frame offscreen to PNG path (hud/installer/setup/bootanim) and exit")
	step := flag.Int("step", 0, "Installer step for --test-render (0..7)")
	tab := flag.Int("tab", 0, "HUD tab for --test-render (0..6)")
	width := flag.Int("w", 1366, "Offscreen width for --test-render (Toshiba A505 native: 1366)")
	height := flag.Int("h", 768, "Offscreen height for --test-render (Toshiba A505 native: 768)")
	flag.Parse()

	if *testRender != "" {
		fb := NewOffscreenFB(*width, *height)
		snap := DemoSnapshot()
		switch *mode {
		case "installer":
			st := NewInstallerState(snap.Disks)
			st.Step = *step
			st.NICs = []NICInfo{{Name: "eth0", IP: "192.168.1.48", Up: true}, {Name: "wlan0", IP: "", Up: false}}
			st.Firmware = "Legacy BIOS"
			st.CPUModel = snap.CPUModel
			st.MemTotalMB = snap.MemTotalMB
			st.CurX, st.CurY = *width-210, *height-82
			st.ShowCursor = true
			if *step == 7 {
				st.Pct = 62
				st.DispPct = 62
				st.Installing = true
				st.SlideIdx = 0
				st.Stage = "Extracting PortixOS PC system & Docker stack..."
				st.ShowDetails = true
				st.Logs = []string{"[  8%] Unmounting /dev/sda...", "[ 16%] Created MBR layout (BOOT 512M + PORTIX_ROOT ext4)", "[ 28%] Formatting FAT32 BOOT & ext4 PORTIX_ROOT...", "[ 50%] Extracting rootfs squashfs..."}
			}
			RenderInstaller(fb, st)
		case "setup":
			ws := NewWizardState()
			ws.CurX, ws.CurY = *width-180, *height-90
			ws.ShowCursor = true
			RenderWizard(fb, ws, snap)
		case "bootanim":
			RenderBootFrame(fb, 0.72, "Starting Docker overlay2, Nginx, PHP 8.3 & Portix Panel...", "PortixOS PC")
		default:
			RenderHUD(fb, snap, *tab, *width/2, *height/2, true)
		}
		if err := fb.SavePNG(*testRender); err != nil {
			fmt.Fprintf(os.Stderr, "SavePNG failed: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("Rendered %s (%dx%d) -> %s\n", *mode, *width, *height, *testRender)
		return
	}

	fb, err := OpenFB(*fbPath)
	if err != nil {
		// Graceful headless text fallback so the user is never locked out.
		fmt.Fprintf(os.Stderr, "portixos-pc-ui: no framebuffer (%v); running headless (Web Panel :8443 / SSH :22 active).\n", err)
		os.Exit(0)
	}
	defer fb.Close()

	// Ensure KD_TEXT is always restored if killed cleanly via SIGINT/SIGTERM
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-sigCh
		fb.Close()
		os.Exit(0)
	}()

	switch *mode {
	case "bootanim":
		RunBootAnim(fb)
		return
	case "shutdown", "reboot":
		RunExitAnim(fb, *mode)
		return
	case "installer":
		in := StartInput(fb.Width, fb.Height)
		defer in.Close()
		RunInstaller(fb, in)
		return
	case "setup":
		in := StartInput(fb.Width, fb.Height)
		defer in.Close()
		RunSetupWizard(fb, in)
		return
	case "hud":
		in := StartInput(fb.Width, fb.Height)
		defer in.Close()
		RunHUD(fb, in)
		return
	default:
		RunBootAnim(fb)
		in := StartInput(fb.Width, fb.Height)
		defer in.Close()
		if _, err := os.Stat(setupDoneFile); err != nil {
			RunSetupWizard(fb, in)
		}
		RunHUD(fb, in)
	}
}
