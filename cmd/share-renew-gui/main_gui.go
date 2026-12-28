//go:build windows || darwin

package main

import (
	"embed"
	"io/fs"
	"log"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/mac"
	"github.com/wailsapp/wails/v2/pkg/options/windows"
)

//go:embed all:frontend/dist
var embeddedFrontend embed.FS

var version = "v1.0.0"

func main() {
	distFS, err := fs.Sub(embeddedFrontend, "frontend/dist")
	if err != nil {
		log.Fatal(err)
	}
	app := NewApp(version)

	err = wails.Run(&options.App{
		Title:            "Share-Renew",
		Width:            720,
		Height:           560,
		MinWidth:         560,
		MinHeight:        460,
		BackgroundColour: &options.RGBA{R: 243, G: 245, B: 248, A: 255},
		AssetServer: &assetserver.Options{
			Assets: distFS,
		},
		OnStartup:  app.startup,
		OnShutdown: app.shutdown,
		Bind: []interface{}{
			app,
		},
		Windows: &windows.Options{
			Theme:                windows.SystemDefault,
			WebviewIsTransparent: false,
			WindowIsTranslucent:  false,
			DisableWindowIcon:    false,
		},
		Mac: &mac.Options{
			Appearance: mac.DefaultAppearance,
			About: &mac.AboutInfo{
				Title:   "Share-Renew",
				Message: "Unified link renewal tool for gigafile.nu/.jp and transfer.it",
			},
		},
	})
	if err != nil {
		log.Fatal(err)
	}
}
