package desktop

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// setXDGDataHome points XDG_DATA_HOME at a fresh temp dir.
func setXDGDataHome(t *testing.T) string {
	t.Helper()
	base := t.TempDir()
	t.Setenv("XDG_DATA_HOME", base)
	return base
}

// TestPathsAreXDGDataHomeAware pins both paths under $XDG_DATA_HOME.
func TestPathsAreXDGDataHomeAware(t *testing.T) {
	base := setXDGDataHome(t)

	if got, want := DesktopEntryPath(), filepath.Join(base, "applications", "app-sandbox.desktop"); got != want {
		t.Errorf("DesktopEntryPath() = %q, want %q", got, want)
	}
	if got, want := LauncherPath(), filepath.Join(base, "app-sandbox", "bin", "app-sandbox-launch"); got != want {
		t.Errorf("LauncherPath() = %q, want %q", got, want)
	}
}

// TestDesktopEntryPrint pins the byte-identical .desktop contents.
func TestDesktopEntryPrint(t *testing.T) {
	base := setXDGDataHome(t)

	want := "[Desktop Entry]\n" +
		"Type=Application\n" +
		"Name=App Sandbox\n" +
		"Comment=Run an application in app-sandbox\n" +
		"Exec=" + filepath.Join(base, "app-sandbox", "bin", "app-sandbox-launch") + " %f\n" +
		"Terminal=true\n" +
		"Categories=Utility;Security;\n"
	got := DesktopEntryPrint()
	if got != want {
		t.Errorf("DesktopEntryPrint() =\n%q\nwant\n%q", got, want)
	}
	if !strings.Contains(got, "Exec="+LauncherPath()+" %f\n") {
		t.Errorf("missing Exec line with launcher + %%f:\n%s", got)
	}
	if !strings.Contains(got, "Terminal=true\n") {
		t.Errorf("missing Terminal=true:\n%s", got)
	}
}

// TestInstallWritesLauncherAndEntry: launcher 0755 with the exact exec
// script, entry with the printed contents, both at the XDG paths.
func TestInstallWritesLauncherAndEntry(t *testing.T) {
	base := setXDGDataHome(t)
	selfExe := filepath.Join(t.TempDir(), "bin", "app-sandbox")

	entry, err := Install(selfExe)
	if err != nil {
		t.Fatalf("Install: %v", err)
	}
	if want := DesktopEntryPath(); entry != want {
		t.Errorf("Install entry = %q, want %q", entry, want)
	}

	// Launcher: exact script, 0755, at LauncherPath().
	launcher := LauncherPath()
	fi, err := os.Stat(launcher)
	if err != nil {
		t.Fatalf("stat launcher: %v", err)
	}
	if perm := fi.Mode().Perm(); perm != 0o755 {
		t.Errorf("launcher mode = %#o, want 0755", perm)
	}
	script, err := os.ReadFile(launcher)
	if err != nil {
		t.Fatalf("read launcher: %v", err)
	}
	wantScript := "#!/usr/bin/env bash\nset -euo pipefail\nexec '" + selfExe + "' \"$@\"\n"
	if string(script) != wantScript {
		t.Errorf("launcher script = %q, want %q", script, wantScript)
	}

	// Entry: exact printed contents, not executable.
	entryContent, err := os.ReadFile(entry)
	if err != nil {
		t.Fatalf("read entry: %v", err)
	}
	if string(entryContent) != DesktopEntryPrint() {
		t.Errorf("entry content = %q, want %q", entryContent, DesktopEntryPrint())
	}
	efi, err := os.Stat(entry)
	if err != nil {
		t.Fatalf("stat entry: %v", err)
	}
	if efi.Mode().Perm()&0o111 != 0 {
		t.Errorf("entry mode %#o should not be executable", efi.Mode().Perm())
	}

	// Parent dirs were created under the XDG base only.
	if !strings.HasPrefix(launcher, base) {
		t.Errorf("launcher %q not under XDG_DATA_HOME %q", launcher, base)
	}
}

// TestInstallQuotesExeWithSingleQuote pins Rust's shell quoting:
// ' → '\” so the exec line stays one argument.
func TestInstallQuotesExeWithSingleQuote(t *testing.T) {
	setXDGDataHome(t)
	selfExe := "/tmp/it's/sandbox"

	if _, err := Install(selfExe); err != nil {
		t.Fatalf("Install: %v", err)
	}
	script, err := os.ReadFile(LauncherPath())
	if err != nil {
		t.Fatalf("read launcher: %v", err)
	}
	want := "#!/usr/bin/env bash\nset -euo pipefail\nexec '/tmp/it'\\''s/sandbox' \"$@\"\n"
	if string(script) != want {
		t.Errorf("launcher script = %q, want %q", script, want)
	}
}

// TestUninstallRemovesBothAndIsIdempotent: both files gone after one call,
// a second call still succeeds.
func TestUninstallRemovesBothAndIsIdempotent(t *testing.T) {
	setXDGDataHome(t)
	if _, err := Install("/usr/local/bin/app-sandbox"); err != nil {
		t.Fatalf("Install: %v", err)
	}

	if err := Uninstall(); err != nil {
		t.Fatalf("Uninstall: %v", err)
	}
	for _, p := range []string{LauncherPath(), DesktopEntryPath()} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("%s still exists after Uninstall (err=%v)", p, err)
		}
	}

	// Second call: idempotent, no error, still absent.
	if err := Uninstall(); err != nil {
		t.Fatalf("second Uninstall: %v", err)
	}
	for _, p := range []string{LauncherPath(), DesktopEntryPath()} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("%s reappeared after second Uninstall (err=%v)", p, err)
		}
	}
}

// TestUninstallWithoutInstall: removing nothing is not an error.
func TestUninstallWithoutInstall(t *testing.T) {
	setXDGDataHome(t)
	if err := Uninstall(); err != nil {
		t.Errorf("Uninstall on clean tree: %v", err)
	}
}
