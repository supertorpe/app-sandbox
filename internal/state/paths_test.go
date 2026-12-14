package state

import (
	"os"
	"path/filepath"
	"testing"
)

// TestFromXDGHonorsEnvVars asserts the XDG base dirs win when set and gain
// the app-sandbox suffixes (configs under config home, plain dir under cache
// and state homes).
func TestFromXDGHonorsEnvVars(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(t.TempDir(), "cfg"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(t.TempDir(), "cache"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(t.TempDir(), "state"))

	p := FromXDG()

	if got, want := p.ConfigDir(), filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "app-sandbox", "configs"); got != want {
		t.Errorf("ConfigDir() = %q, want %q", got, want)
	}
	if got, want := p.CacheDir(), filepath.Join(os.Getenv("XDG_CACHE_HOME"), "app-sandbox"); got != want {
		t.Errorf("CacheDir() = %q, want %q", got, want)
	}
	if got, want := p.StateDir(), filepath.Join(os.Getenv("XDG_STATE_HOME"), "app-sandbox"); got != want {
		t.Errorf("StateDir() = %q, want %q", got, want)
	}
}

// TestFromXDGFallsBackToHome asserts empty XDG vars fall back to the
// XDG-spec home defaults (~/.config, ~/.cache, ~/.local/state).
func TestFromXDGFallsBackToHome(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home")
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_CACHE_HOME", "")
	t.Setenv("XDG_STATE_HOME", "")

	p := FromXDG()

	if got, want := p.ConfigDir(), filepath.Join(home, ".config", "app-sandbox", "configs"); got != want {
		t.Errorf("ConfigDir() = %q, want %q", got, want)
	}
	if got, want := p.CacheDir(), filepath.Join(home, ".cache", "app-sandbox"); got != want {
		t.Errorf("CacheDir() = %q, want %q", got, want)
	}
	if got, want := p.StateDir(), filepath.Join(home, ".local", "state", "app-sandbox"); got != want {
		t.Errorf("StateDir() = %q, want %q", got, want)
	}
}
