package main

import (
	"flag"
	"fmt"
	"os"
)

func main() {
	mode := flag.String("mode", "auto", "bootanim | postupdate | setup | hud | shutdown | reboot | recovery | auto")
	demo := flag.Bool("demo", false, "play live-check preview boot animation")
	fbPath := flag.String("fb", "/dev/fb0", "framebuffer device path")
	flag.Parse()

	fb, err := OpenFB(*fbPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "portixos-ui: %v\n", err)
		os.Exit(1)
	}
	defer fb.Close()

	switch *mode {
	case "bootanim":
		RunBootAnim(fb, *demo)
		return
	case "postupdate":
		ri := ReadReleaseInfo()
		in := StartInput()
		defer in.Close()
		RunPostUpdateAnim(fb, PostUpdateInfo{PrevVersion: "prev", NewVersion: ri.Version, Codename: ri.Codename}, in)
		return
	case "shutdown", "reboot", "recovery":
		RunExitAnim(fb, *mode)
		if *mode == "shutdown" {
			fb.Sleep()
		}
		return
	case "setup":
		in := StartInput()
		defer in.Close()
		NewApp(fb, in, PageWelcome, true).Run()
	case "hud":
		in := StartInput()
		defer in.Close()
		var toast string
		fadeIn := false
		if pu, ok := ReadAndConsumePostUpdateMarker(); ok {
			RunPostUpdateAnim(fb, pu, in)
			fadeIn = true
			toast = "Updated cleanly to " + formatVersionWithCodename(pu.NewVersion, pu.Codename)
		}
		app := NewApp(fb, in, PageHUD, false)
		if fadeIn {
			app.triggerEntryFade()
		}
		if toast != "" {
			app.setToast(toast, false)
		}
		app.Run()
	default: // auto: bootanim -> setup (first run) or hud
		in := StartInput()
		defer in.Close()
		var toast string
		if pu, ok := ReadAndConsumePostUpdateMarker(); ok {
			RunPostUpdateAnim(fb, pu, in)
			toast = "Updated cleanly to " + formatVersionWithCodename(pu.NewVersion, pu.Codename)
		} else {
			RunBootAnim(fb, *demo)
		}
		start := PageWelcome
		wizard := true
		if _, err := os.Stat(setupDoneFile); err == nil {
			start = PageHUD
			wizard = false
		}
		app := NewApp(fb, in, start, wizard)
		app.triggerEntryFade()
		if toast != "" {
			app.setToast(toast, false)
		}
		app.Run()
	}
}
