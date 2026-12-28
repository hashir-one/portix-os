package main

import (
	"flag"
	"fmt"
	"os"
)

func main() {
	mode := flag.String("mode", "auto", "auto | bootanim | setup | installer | hud | shutdown | reboot")
	fbPath := flag.String("fb", "/dev/fb0", "Framebuffer device path")
	testRender := flag.String("test-render", "", "Render one frame offscreen to PNG path (hud/installer/setup/bootanim) and exit")
	width := flag.Int("w", 1366, "Offscreen width for --test-render (Toshiba A505 native: 1366)")
	height := flag.Int("h", 768, "Offscreen height for --test-render (Toshiba A505 native: 768)")
	flag.Parse()

	if *testRender != "" {
		fb := NewOffscreenFB(*width, *height)
		snap := DemoSnapshot()
		switch *mode {
		case "installer":
			RenderInstaller(fb, NewInstallerState(snap.Disks))
		case "setup":
			RenderWizard(fb, NewWizardState(), snap)
		case "bootanim":
			RenderBootFrame(fb, 0.72, "Enabling laptop lid-close protection & multi-NIC firewall...", "PortixOS PC")
		default:
			RenderHUD(fb, snap, 0, 0, 0, false)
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
