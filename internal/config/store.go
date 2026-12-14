// Package config stores named sandbox configurations as TOML files under
// state.Paths.ConfigDir.
package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"

	"app-sandbox/internal/domain"
	"app-sandbox/internal/state"
)

// ConfigTarget describes what a named config launches: either a binary
// ("app") or a bare shell ("shell").
type ConfigTarget struct {
	Kind string   `toml:"kind"`
	Path string   `toml:"path"`
	Args []string `toml:"args"`
}

// ConfigEnv is the first-class env section of a config: values are redacted
// by Show and merged into the run spec by LaunchSpec.
type ConfigEnv struct {
	Vars  map[string]string `toml:"vars"`
	Files []string          `toml:"files"`
}

// NamedConfig is one named config file.
type NamedConfig struct {
	Version     int            `toml:"version"`
	Name        string         `toml:"name"`
	Description *string        `toml:"description"`
	Target      ConfigTarget   `toml:"target"`
	Options     domain.RunSpec `toml:"options"`
	Env         ConfigEnv      `toml:"env"`
}

// Store reads and writes named configs under Paths.ConfigDir.
type Store struct {
	paths state.Paths
}

// NewStore builds a Store rooted at the given paths.
func NewStore(p state.Paths) *Store {
	return &Store{paths: p}
}

// Save validates the name, creates the config dir and atomically writes the
// TOML file with 0600 permissions (tmp file + rename).
func (s *Store) Save(c *NamedConfig) error {
	if err := ValidateName(c.Name); err != nil {
		return err
	}
	dir := s.paths.ConfigDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("creating config dir %s: %w", dir, err)
	}
	path, err := s.configPathChecked(c.Name)
	if err != nil {
		return err
	}
	data, err := toml.Marshal(c)
	if err != nil {
		return fmt.Errorf("serializing config: %w", err)
	}
	return atomicWrite0600(path, data)
}

// Load reads and parses the named config.
func (s *Store) Load(name string) (*NamedConfig, error) {
	path, err := s.configPathChecked(name)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading config %s: %w", path, err)
	}
	var cfg NamedConfig
	if err := toml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("parsing config: %w", err)
	}

	// Normalize the loaded config options
	cfg.Options.Normalize()

	return &cfg, nil
}

// List returns the sorted stems of every valid *.toml config in the config
// dir. A missing dir lists as empty; entries with invalid names are ignored.
func (s *Store) List() ([]string, error) {
	dir := s.paths.ConfigDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return []string{}, nil
		}
		return nil, fmt.Errorf("reading %s: %w", dir, err)
	}
	var names []string
	for _, e := range entries {
		file := e.Name()
		if filepath.Ext(file) != ".toml" {
			continue
		}
		stem := strings.TrimSuffix(file, ".toml")
		if ValidateName(stem) != nil {
			continue
		}
		names = append(names, stem)
	}
	sort.Strings(names)
	return names, nil
}

// Show returns the config as TOML with every env value replaced by
// "<redacted>" (both Env.Vars and Options.EnvVars). The stored file is
// untouched.
func (s *Store) Show(name string) (string, error) {
	cfg, err := s.Load(name)
	if err != nil {
		return "", err
	}
	for k := range cfg.Env.Vars {
		cfg.Env.Vars[k] = "<redacted>"
	}
	for i, ev := range cfg.Options.EnvVars {
		if k, _, found := strings.Cut(ev, "="); found {
			cfg.Options.EnvVars[i] = k + "=<redacted>"
		} else {
			cfg.Options.EnvVars[i] = "<redacted>"
		}
	}
	data, err := toml.Marshal(cfg)
	if err != nil {
		return "", fmt.Errorf("serializing config: %w", err)
	}
	return string(data), nil
}

// Remove deletes the named config; a missing config is an error.
func (s *Store) Remove(name string) error {
	path, err := s.configPathChecked(name)
	if err != nil {
		return err
	}
	if _, err := os.Stat(path); err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("config not found: %s", name)
		}
		return err
	}
	if err := os.Remove(path); err != nil {
		return fmt.Errorf("removing %s: %w", path, err)
	}
	return nil
}

// LaunchSpec builds the effective RunSpec for a config: a "shell" target
// rejects trailing args and forces shell mode with no app path; an "app"
// target takes the target path, using trailing args when present and the
// saved target args otherwise. Env.Vars and Env.Files are merged in without
// overriding entries already present in Options. No preset is re-applied
// (snapshot semantics).
func (s *Store) LaunchSpec(name string, appArgs []string) (*domain.RunSpec, error) {
	cfg, err := s.Load(name)
	if err != nil {
		return nil, err
	}
	spec := cfg.Options

	switch cfg.Target.Kind {
	case "shell":
		if len(appArgs) > 0 {
			return nil, errors.New("shell config does not accept trailing app args")
		}
		spec.ShellMode = true
		spec.AppPath = nil
		spec.AppArgs = []string{}
	case "app":
		spec.ShellMode = false
		appPath := cfg.Target.Path
		spec.AppPath = &appPath
		if len(appArgs) > 0 {
			spec.AppArgs = append([]string(nil), appArgs...)
		} else {
			spec.AppArgs = append([]string(nil), cfg.Target.Args...)
		}
	default:
		return nil, fmt.Errorf("invalid config target kind: %s", cfg.Target.Kind)
	}

	for k, v := range cfg.Env.Vars {
		prefix := k + "="
		if !hasPrefixElem(spec.EnvVars, prefix) {
			spec.EnvVars = append(spec.EnvVars, k+"="+v)
		}
	}
	for _, f := range cfg.Env.Files {
		if !containsElem(spec.EnvFiles, f) {
			spec.EnvFiles = append(spec.EnvFiles, f)
		}
	}

	return &spec, nil
}

func hasPrefixElem(elems []string, prefix string) bool {
	for _, e := range elems {
		if strings.HasPrefix(e, prefix) {
			return true
		}
	}
	return false
}

func containsElem(elems []string, want string) bool {
	for _, e := range elems {
		if e == want {
			return true
		}
	}
	return false
}

// ValidateName enforces the config name grammar: ^[A-Za-z0-9][A-Za-z0-9._-]*$
// with no ".." and no path separators.
func ValidateName(name string) error {
	invalid := func() error { return fmt.Errorf("invalid config name: %s", name) }
	if name == "" {
		return invalid()
	}
	runes := []rune(name)
	if !isASCIIAlnum(runes[0]) {
		return invalid()
	}
	for _, r := range runes[1:] {
		if !isASCIIAlnum(r) && r != '.' && r != '_' && r != '-' {
			return invalid()
		}
	}
	if strings.Contains(name, "..") || strings.Contains(name, "/") || strings.Contains(name, `\`) {
		return invalid()
	}
	return nil
}

func isASCIIAlnum(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
}

// configPathChecked validates the name and resolves it to <config dir>/<name>.toml,
// refusing paths whose canonical location escapes the config dir (symlink
// guard; name validation already rejects separators and "..").
func (s *Store) configPathChecked(name string) (string, error) {
	if err := ValidateName(name); err != nil {
		return "", err
	}
	dir := s.paths.ConfigDir()
	path := filepath.Join(dir, name+".toml")

	// If the config dir exists, canonicalize it so both sides of the
	// containment check are resolved alike; otherwise the lexical path is
	// enough (Save creates the dir).
	dirCanon := dir
	if fi, err := os.Stat(dir); err == nil && fi.IsDir() {
		c, err := canonicalPath(dir)
		if err != nil {
			return "", fmt.Errorf("canonicalizing %s: %w", dir, err)
		}
		dirCanon = c
	}
	// For an existing file, require its canonical path to stay inside the
	// config dir. Missing files need no check: the joined path is safe
	// because the name carries no separators.
	if _, err := os.Stat(path); err == nil {
		canon, err := canonicalPath(path)
		if err != nil {
			return "", fmt.Errorf("canonicalizing %s: %w", path, err)
		}
		inside, err := isInside(canon, dirCanon)
		if err != nil {
			return "", fmt.Errorf("canonicalizing %s: %w", path, err)
		}
		if !inside {
			return "", errors.New("invalid config path")
		}
	}
	// Name validation already rejects these; keep the extra guard.
	if strings.ContainsAny(name, `/\`) || strings.Contains(name, "..") {
		return "", fmt.Errorf("invalid config name: %s", name)
	}
	return path, nil
}

// canonicalPath returns the absolute, symlink-resolved form of p.
func canonicalPath(p string) (string, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(abs)
}

// isInside reports whether child is dir or nested below it (component-wise).
func isInside(child, dir string) (bool, error) {
	rel, err := filepath.Rel(dir, child)
	if err != nil {
		return false, err
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)), nil
}

// atomicWrite0600 writes data through a same-directory temp file that is
// chmod 0600 before the rename, so the target never exists with wider
// permissions.
func atomicWrite0600(path string, data []byte) error {
	parent := filepath.Dir(path)
	tmp := filepath.Join(parent, fmt.Sprintf(".%s.tmp-%d", filepath.Base(path), os.Getpid()))
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("creating %s: %w", tmp, err)
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return fmt.Errorf("writing %s: %w", tmp, err)
	}
	_ = f.Sync()
	if err := f.Close(); err != nil {
		return fmt.Errorf("writing %s: %w", tmp, err)
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		return fmt.Errorf("chmod 0600 %s: %w", tmp, err)
	}
	if err := os.Rename(tmp, path); err != nil {
		return fmt.Errorf("renaming %s -> %s: %w", tmp, path, err)
	}
	_ = os.Chmod(path, 0o600)
	return nil
}
