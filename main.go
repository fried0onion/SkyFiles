// Command skyfiles is the SkyFiles desktop application. It initializes the
// data-root layout, binds the app service to a Wails window and system tray,
// and ensures the background daemon is stopped on explicit application exit.
package main

import (
	"context"
	"embed"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"

	"github.com/fried0onion/SkyFiles/internal/appservice"
	"github.com/fried0onion/SkyFiles/internal/daemon"
	"github.com/fried0onion/SkyFiles/internal/debuglog"
	"github.com/fried0onion/SkyFiles/internal/model"
	"github.com/fried0onion/SkyFiles/internal/paths"
)

//go:embed all:frontend/dist
var assets embed.FS

//go:embed build/appicon.png
var appIcon []byte

var quitting atomic.Bool

// main prepares the data root, configures platform-specific WebView/cache
// paths and the Wails window plus tray, and runs the desktop event loop.
func main() {
	layout := paths.New("")
	if err := paths.Ensure(layout); err != nil {
		log.Fatalf("skyfiles: cannot prepare data directory: %v", err)
	}
	// Debug logging is best-effort: a failure here falls back to stderr and
	// must never prevent startup (see internal/debuglog).
	_ = debuglog.Init(layout)
	debuglog.Infof("app", "starting dataRoot=%s debug=%t", layout.Root, debuglog.Enabled())
	// Keep WebKitGTK/WebView caches inside the SkyFiles data root on Linux.
	// The explicit SKYFILES_HOME protects path resolution in child processes.
	if runtime.GOOS == "linux" {
		_ = os.Setenv("SKYFILES_HOME", layout.Root)
		_ = os.Setenv("XDG_CACHE_HOME", layout.Cache)
		_ = os.Setenv("XDG_DATA_HOME", layout.Root)
	}
	svc := appservice.New(layout)

	app := application.New(application.Options{
		Name:        model.AppName,
		Description: "Every cloud, one sky — unified cloud files and mounts",
		Icon:        appIcon,
		Services: []application.Service{
			application.NewService(svc),
		},
		Assets: application.AssetOptions{
			Handler: application.AssetFileServerFS(assets),
		},
		Flags: map[string]any{
			"appName":    model.AppName,
			"appVersion": model.AppVersion,
		},
		Mac: application.MacOptions{
			ApplicationShouldTerminateAfterLastWindowClosed: false,
		},
		Windows: application.WindowsOptions{
			DisableQuitOnLastWindowClosed: true,
			WebviewUserDataPath:           filepath.Join(layout.Cache, "webview"),
		},
		Linux: application.LinuxOptions{
			DisableQuitOnLastWindowClosed: true,
			ProgramName:                   "skyfiles",
			ApplicationID:                 "com.fried0onion.skyfiles",
		},
		OnShutdown: func() {
			quitting.Store(true)
			ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
			defer cancel()
			if err := daemon.Stop(ctx, layout); err != nil {
				log.Printf("skyfiles: daemon shutdown: %v", err)
			}
			_ = debuglog.Close()
		},
	})

	// Optional deep-link path for development/diagnostics, e.g.
	// SKYFILES_START_PATH='/?account=acc_xxx&path=/Photos'. Defaults to "/".
	startURL := "/"
	if p := os.Getenv("SKYFILES_START_PATH"); p != "" && p[0] == '/' {
		startURL = p
	}
	window := app.Window.NewWithOptions(application.WebviewWindowOptions{
		Name:             "main",
		Title:            "SkyFiles",
		Width:            1360,
		Height:           880,
		MinWidth:         1000,
		MinHeight:        680,
		URL:              startURL,
		BackgroundColour: application.NewRGB(14, 22, 38),
		BackgroundType:   application.BackgroundTypeTranslucent,
		Mac: application.MacWindow{
			Backdrop: application.MacBackdropLiquidGlass,
			LiquidGlass: application.MacLiquidGlass{
				Style:        application.LiquidGlassStyleAutomatic,
				CornerRadius: 16,
			},
			TitleBar:                application.MacTitleBarHiddenInset,
			InvisibleTitleBarHeight: 54,
		},
		Windows: application.WindowsWindow{
			BackdropType: application.Mica,
			DisableIcon:  false,
		},
		Linux: application.LinuxWindow{
			Icon: appIcon,
		},
	})

	// Closing the window hides SkyFiles to the tray; mounts keep running in
	// skyfilesd until the user explicitly quits from the tray or UI.
	window.RegisterHook(events.Common.WindowClosing, func(e *application.WindowEvent) {
		if quitting.Load() {
			return
		}
		e.Cancel()
		go window.Hide()
	})
	window.Center()
	window.Show()

	svc.Quit = func() {
		quitting.Store(true)
		app.Quit()
	}

	setupTray(app, window)

	if err := app.Run(); err != nil {
		log.Fatalf("skyfiles: %v", err)
	}
}

// setupTray builds the system tray menu with show/focus, background-mounts
// status and explicit quit actions.
func setupTray(app *application.App, window *application.WebviewWindow) {
	tray := app.SystemTray.New()
	if runtime.GOOS == "darwin" {
		tray.SetTemplateIcon(appIcon)
	} else {
		tray.SetIcon(appIcon)
	}
	tray.SetTooltip("SkyFiles — every cloud, one sky")

	menu := application.NewMenu()
	openItem := menu.Add("Open SkyFiles")
	openItem.OnClick(func(_ *application.Context) {
		window.Show()
		window.Focus()
	})
	menu.AddSeparator()
	status := menu.Add("Mounts keep running in the background")
	status.SetEnabled(false)
	menu.AddSeparator()
	quitItem := menu.Add("Quit SkyFiles")
	quitItem.OnClick(func(_ *application.Context) {
		quitting.Store(true)
		app.Quit()
	})
	tray.SetMenu(menu)
	tray.OnClick(func() {
		window.Show()
		window.Focus()
	})
}
