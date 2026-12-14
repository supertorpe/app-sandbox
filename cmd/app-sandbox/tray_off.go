//go:build !tray || !linux

package main

// startDesktopTray is a no-op when the tray build tag is not enabled.
func startDesktopTray(_ string, _ func()) (func(), bool) {
	return func() {}, false
}
