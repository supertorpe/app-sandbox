// Package desktop ports the Rust desktop module: XDG-aware paths for the
// launcher script and .desktop entry, plus install/uninstall.
package desktop

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// xdgDataHome mirrors Rust's xdg_data_home: $XDG_DATA_HOME when the variable
// is set, else $HOME/.local/share, else ".local/share".
func xdgDataHome() string {
	if v, ok := os.LookupEnv("XDG_DATA_HOME"); ok {
		return v
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".local", "share")
	}
	return ".local/share"
}

// DesktopEntryPath is where the .desktop file is installed:
// $XDG_DATA_HOME/applications/app-sandbox.desktop.
func DesktopEntryPath() string {
	return filepath.Join(xdgDataHome(), "applications", "app-sandbox.desktop")
}

// LauncherPath is the shell launcher the entry's Exec line points at:
// $XDG_DATA_HOME/app-sandbox/bin/app-sandbox-launch.
func LauncherPath() string {
	return filepath.Join(xdgDataHome(), "app-sandbox", "bin", "app-sandbox-launch")
}

// DesktopEntryPrint renders the .desktop file byte-identical to Rust's
// desktop_entry_print (Exec=%f, Terminal=true, Categories=Utility;Security;).
func DesktopEntryPrint() string {
	return fmt.Sprintf("[Desktop Entry]\n"+
		"Type=Application\n"+
		"Name=App Sandbox\n"+
		"Comment=Run an application in app-sandbox\n"+
		"Exec=%s %%f\n"+
		"Terminal=true\n"+
		"Categories=Utility;Security;\n", LauncherPath())
}

// Install writes the launcher script (0755, single-quoted exec of selfExe)
// and the .desktop entry, returning the entry path.
func Install(selfExe string) (string, error) {
	launcher := LauncherPath()
	entry := DesktopEntryPath()
	if err := os.MkdirAll(filepath.Dir(launcher), 0o755); err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(entry), 0o755); err != nil {
		return "", err
	}
	// Rust: exe.replace('\'', "'\\''") wrapped in single quotes.
	exeQ := "'" + strings.ReplaceAll(selfExe, "'", `'\''`) + "'"
	script := "#!/usr/bin/env bash\nset -euo pipefail\nexec " + exeQ + " \"$@\"\n"
	if err := os.WriteFile(launcher, []byte(script), 0o755); err != nil {
		return "", fmt.Errorf("writing %s: %w", launcher, err)
	}
	// Re-chmod: WriteFile keeps an existing file's old mode and umask can
	// strip bits at creation — Rust always calls set_permissions.
	if err := os.Chmod(launcher, 0o755); err != nil {
		return "", err
	}
	if err := os.WriteFile(entry, []byte(DesktopEntryPrint()), 0o644); err != nil {
		return "", fmt.Errorf("writing %s: %w", entry, err)
	}
	return entry, nil
}

// Uninstall removes the launcher and the .desktop entry, best-effort and
// idempotent — missing files are not an error.
func Uninstall() error {
	_ = os.Remove(LauncherPath())
	_ = os.Remove(DesktopEntryPath())
	return nil
}
