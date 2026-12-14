//go:build tray && linux

package main

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"io/fs"
	"log/slog"
	"os"
	"sync"

	"fyne.io/systray"

	"app-sandbox/internal/session"
	"app-sandbox/web"
)

// startDesktopTray runs a system tray icon with Dashboard/Exit items when a
// StatusNotifier host is available. Returns a stop function and whether the
// tray was started. The onExit callback is invoked when the user selects Exit.
func startDesktopTray(url string, onExit func()) (func(), bool) {
	if !trayAvailable() {
		slog.Warn("desktop: no usable system tray; running headless")
		return func() {}, false
	}

	var quitOnce sync.Once
	stop := func() { quitOnce.Do(systray.Quit) }

	go func() {
		defer func() {
			if r := recover(); r != nil {
				slog.Warn("desktop: tray loop stopped", "panic", true)
			}
		}()
		systray.Run(func() {
			systray.SetIcon(trayIcon())
			systray.SetTitle("app-sandbox")
			systray.SetTooltip("app-sandbox dashboard")

			dashboard := systray.AddMenuItem("Dashboard", "Open the app-sandbox dashboard")
			systray.AddSeparator()
			exit := systray.AddMenuItem("Exit", "Stop the app-sandbox dashboard")

			go func() {
				for range dashboard.ClickedCh {
					session.OpenBrowser(url)
				}
			}()
			go func() {
				for range exit.ClickedCh {
					if onExit != nil {
						onExit()
					}
				}
			}()
		}, func() {})
	}()

	return stop, true
}

func trayAvailable() bool {
	// StatusNotifier/AppIndicator environments expose these variables.
	// Keep it conservative: if absent, skip tray instead of hanging.
	return os.Getenv("DBUS_SESSION_BUS_ADDRESS") != "" &&
		(os.Getenv("XDG_CURRENT_DESKTOP") != "" || os.Getenv("DESKTOP_SESSION") != "")
}

func trayIconFrom(fsys fs.FS) []byte {
	if fsys != nil {
		if data, err := fs.ReadFile(fsys, "assets/web-app-manifest-192x192.png"); err == nil {
			return data
		}
		if data, err := fs.ReadFile(fsys, "web-app-manifest-192x192.png"); err == nil {
			return data
		}
	}
	return generatedTrayIcon()
}

func trayIcon() []byte {
	return trayIconFrom(web.FS())
}

// generatedTrayIcon builds a small PNG in memory so no binary asset is needed.
func generatedTrayIcon() []byte {
	const size = 32
	img := image.NewRGBA(image.Rect(0, 0, size, size))
	fill := color.RGBA{R: 0x0e, G: 0xa5, B: 0xe9, A: 0xff} // sky-500
	white := color.RGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xff}
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			dx, dy := float64(x-15), float64(y-15)
			if dx*dx+dy*dy <= 14*14 {
				img.Set(x, y, fill)
			}
		}
	}
	// simple "A" mark
	for y := 9; y <= 23; y++ {
		left := 15 - (y-9)/2
		right := 15 + (y-9)/2
		for x := left; x <= right; x++ {
			if x == left || x == right || y == 17 {
				img.Set(x, y, white)
			}
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}
