package main

import (
	"embed"
	"fmt"

	"eclipse-gui/internal/console"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/windows"
)

//go:embed all:frontend/dist
var assets embed.FS

// appVersion is set at build time via -ldflags "-X main.appVersion=x.x.x"
var appVersion = "dev"

func main() {
	// Capture every byte on os.Stdout/os.Stderr from this point on into a
	// ring buffer that the GUI's drop-down console pane can replay. Must run
	// before anything else that might cache the original stream pointers.
	_ = console.Init()

	fmt.Printf("Eclipse v%s\n", appVersion)

	// Create an instance of the app structure
	app := NewApp()
	app.appVersion = appVersion

	// Create application with options
	err := wails.Run(&options.App{
		Title:  "Eclipse",
		Width:  1400,
		Height: 900,
		MinWidth:  1200,
		MinHeight: 700,
		AssetServer: &assetserver.Options{
			Assets: assets,
		},
		Frameless:        true,
		BackgroundColour: &options.RGBA{R: 12, G: 12, B: 13, A: 1},
		OnStartup:        app.startup,
		OnShutdown:       app.shutdown,
		OnBeforeClose:    app.beforeClose,
		Bind: []interface{}{
			app,
		},
		Windows: &windows.Options{
			WebviewIsTransparent: false,
			WindowIsTranslucent:  false,
			DisableWindowIcon:    false,
		},
	})

	if err != nil {
		println("Error:", err.Error())
	}
}
