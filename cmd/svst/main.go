// svst is the Super VoIP SIP Tester desktop app (Wails v3).
package main

import (
	_ "embed"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"log/slog"
	"os"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/EllisGL/super-voip-sip-tester/frontend"
	"github.com/EllisGL/super-voip-sip-tester/internal/app"
	"github.com/EllisGL/super-voip-sip-tester/internal/phone"
	"github.com/EllisGL/super-voip-sip-tester/internal/profiling"
)

func init() {
	// Typed events: the binding generator creates TypeScript types for these.
	application.RegisterEvent[phone.State](app.EventPhoneState)
	application.RegisterEvent[app.ConfigView](app.EventConfig)
	application.RegisterEvent[app.PBXUpdate](app.EventPBX)
	application.RegisterEvent[ScenarioRun](EventScenarioRun)
}

// version is set at build time (-ldflags "-X main.version=...").
var version = "dev"

//go:embed icon.png
var icon []byte

func main() {
	cfgDir := flag.String("config", "", "config directory (default: the OS config folder)")
	debug := flag.Bool("debug", false, "verbose SIP/media logging to stderr")
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Println("svst", version)
		return
	}

	level := slog.LevelWarn
	if *debug {
		level = slog.LevelDebug
	}
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))
	slog.SetDefault(logger)
	if addr, err := profiling.Start(); err != nil {
		fmt.Fprintf(os.Stderr, "svst: %v\n", err)
	} else if addr != "" {
		fmt.Fprintf(os.Stderr, "pprof: http://%s/debug/pprof/\n", addr)
	}

	assets, err := fs.Sub(frontend.Assets, "dist")
	if err != nil {
		log.Fatal(err)
	}

	svc := &PhoneService{log: logger, cfgDir: *cfgDir}
	wapp := application.New(application.Options{
		Name:        "Super VoIP SIP Tester",
		Description: "Multi-phone SIP/VoIP test tool",
		Icon:        icon,
		Services:    []application.Service{application.NewService(svc)},
		Assets:      application.AssetOptions{Handler: application.AssetFileServerFS(assets)},
		Mac:         application.MacOptions{ApplicationShouldTerminateAfterLastWindowClosed: true},
	})
	svc.emit = func(name string, data any) { wapp.Event.Emit(name, data) }

	wapp.Window.NewWithOptions(application.WebviewWindowOptions{
		Title:            "Super VoIP SIP Tester",
		Width:            1280,
		Height:           820,
		MinWidth:         720,
		MinHeight:        520,
		BackgroundColour: application.NewRGB(17, 19, 24),
		URL:              "/",
	})

	if err := wapp.Run(); err != nil {
		log.Fatal(err)
	}
}
