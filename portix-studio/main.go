package main

import (
	"embed"
	"flag"
	"fmt"
	"os"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/windows"
)

//go:embed all:frontend
var assets embed.FS

func main() {
	cliMode := flag.Bool("cli", false, "Run headless CLI probe/status check (no GUI window)")
	flag.Parse()

	app := NewApp()
	if *cliMode {
		if err := app.RunCLI(); err != nil {
			fmt.Fprintf(os.Stderr, "ERROR: %v\n", err)
			os.Exit(1)
		}
		return
	}

	err := wails.Run(&options.App{
		Title:            "Portix Studio — Universal PortixOS Flasher",
		Width:            1160,
		Height:           760,
		MinWidth:         920,
		MinHeight:        600,
		BackgroundColour: &options.RGBA{R: 12, G: 13, B: 17, A: 255},
		AssetServer: &assetserver.Options{
			Assets: assets,
		},
		OnStartup: app.startup,
		Bind: []interface{}{
			app,
		},
		Windows: &windows.Options{
			WebviewIsTransparent: false,
			WindowIsTranslucent:  false,
			Theme:                windows.SystemDefault,
		},
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "Portix Studio failed to start: %v\n", err)
		os.Exit(1)
	}
}
