package main

import (
	"flag"
	"fmt"
	"os"
)

func main() {
	mode := flag.String("mode", "auto", "bootanim | setup | hud | shutdown | reboot | recovery | auto")
	demo := flag.Bool("demo", false, "play demo boot animation (11.5s)")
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
		NewApp(fb, in, PageHUD, false).Run()
	default: // auto: bootanim -> setup (first run) or hud
		RunBootAnim(fb, *demo)
		in := StartInput()
		defer in.Close()
		start := PageWelcome
		wizard := true
		if _, err := os.Stat(setupDoneFile); err == nil {
			start = PageHUD
			wizard = false
		}
		NewApp(fb, in, start, wizard).Run()
	}
}
