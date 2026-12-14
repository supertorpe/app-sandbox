// Package state owns the on-disk directory layout for app-sandbox.
package state

import (
	"os"
	"path/filepath"
)

// Paths holds the three XDG base directories app-sandbox stores data in,
// already suffixed with the app-sandbox subdirectories.
type Paths struct {
	ConfigBase string
	CacheBase  string
	StateBase  string
}

// FromBaseDir derives Paths from a single base directory using the
// development layout: <base>/configs, <base>/cache, <base>/state.
func FromBaseDir(base string) Paths {
	return Paths{
		ConfigBase: filepath.Join(base, "configs"),
		CacheBase:  filepath.Join(base, "cache"),
		StateBase:  filepath.Join(base, "state"),
	}
}

// FromXDG builds Paths from the XDG environment variables, falling back to
// the home-directory defaults: XDG_CONFIG_HOME/.config, XDG_CACHE_HOME/.cache
// and XDG_STATE_HOME/.local/state (empty or unset means "not set"), each
// carrying the app-sandbox suffix.
func FromXDG() Paths {
	return Paths{
		ConfigBase: filepath.Join(xdgHome("XDG_CONFIG_HOME", ".config"), "app-sandbox", "configs"),
		CacheBase:  filepath.Join(xdgHome("XDG_CACHE_HOME", ".cache"), "app-sandbox"),
		StateBase:  filepath.Join(xdgHome("XDG_STATE_HOME", filepath.Join(".local", "state")), "app-sandbox"),
	}
}

// xdgHome resolves an XDG base directory: the env var when set and
// non-empty, else <home>/<fallback>, else the fallback itself.
func xdgHome(env, fallback string) string {
	if v, ok := os.LookupEnv(env); ok && v != "" {
		return v
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, fallback)
	}
	return fallback
}

// ConfigDir is where named *.toml configs live.
func (p Paths) ConfigDir() string { return p.ConfigBase }

// CacheDir is the cache root.
func (p Paths) CacheDir() string { return p.CacheBase }

// StateDir is the state root.
func (p Paths) StateDir() string { return p.StateBase }

// ImagesDir is where named image profiles live. It is a sibling of the
// configs directory under the same app-sandbox config root.
func (p Paths) ImagesDir() string {
	return filepath.Join(filepath.Dir(p.ConfigBase), "images")
}
