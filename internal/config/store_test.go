package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"app-sandbox/internal/domain"
	"app-sandbox/internal/state"
)

// tempStore builds a Store rooted in a fresh temp dir (base-dir layout:
// <td>/configs, <td>/cache, <td>/state).
func tempStore(t *testing.T) (*Store, state.Paths) {
	t.Helper()
	paths := state.FromBaseDir(t.TempDir())
	return NewStore(paths), paths
}

// sampleConfig mirrors tests/config_store.rs::sample_config.
func sampleConfig(name string) *NamedConfig {
	spec := domain.DefaultRunSpec()
	spec.InnerSandbox = "nono"
	desc := "test"
	return &NamedConfig{
		Version:     1,
		Name:        name,
		Description: &desc,
		Target: ConfigTarget{
			Kind: "app",
			Path: "/tmp/my.AppImage",
			Args: []string{"--old"},
		},
		Options: spec,
		Env: ConfigEnv{
			Vars:  map[string]string{"API_TOKEN": "secret-value"},
			Files: []string{},
		},
	}
}

func TestConfigNameRejectsPathTraversal(t *testing.T) {
	store, _ := tempStore(t)
	bad := []string{"../evil", "foo/bar", "foo\\bar", "..", ".", "foo bar", ""}
	for _, name := range bad {
		cfg := sampleConfig("valid")
		cfg.Name = name
		err := store.Save(cfg)
		if err == nil {
			t.Errorf("name %q should be rejected", name)
			continue
		}
		msg := strings.ToLower(err.Error())
		if !strings.Contains(msg, "name") && !strings.Contains(msg, "invalid") && !strings.Contains(msg, "path") {
			t.Errorf("unexpected error for name %q: %s", name, msg)
		}
	}
}

func TestLoadRejectsPathTraversal(t *testing.T) {
	store, _ := tempStore(t)
	for _, name := range []string{"../evil", "foo/bar", ".."} {
		if _, err := store.Load(name); err == nil {
			t.Errorf("Load(%q) should error", name)
		}
	}
}

func TestConfigRoundTripsAndFileIs0600(t *testing.T) {
	store, paths := tempStore(t)
	cfg := sampleConfig("my-config_1.2")
	if err := store.Save(cfg); err != nil {
		t.Fatalf("save: %v", err)
	}

	loaded, err := store.Load("my-config_1.2")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if loaded.Name != cfg.Name {
		t.Errorf("name = %q, want %q", loaded.Name, cfg.Name)
	}
	if loaded.Target.Path != cfg.Target.Path {
		t.Errorf("target.path = %q, want %q", loaded.Target.Path, cfg.Target.Path)
	}
	if loaded.Options.InnerSandbox != "nono" {
		t.Errorf("options.inner_sandbox = %q, want %q", loaded.Options.InnerSandbox, "nono")
	}
	if got := loaded.Env.Vars["API_TOKEN"]; got != "secret-value" {
		t.Errorf("env.vars[API_TOKEN] = %q, want %q", got, "secret-value")
	}
	if loaded.Description == nil || *loaded.Description != "test" {
		t.Errorf("description = %v, want %q", loaded.Description, "test")
	}

	path := filepath.Join(paths.ConfigDir(), "my-config_1.2.toml")
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if perm := fi.Mode().Perm(); perm != 0o600 {
		t.Errorf("config file perm = %#o, want 0o600", perm)
	}
	entries, err := os.ReadDir(paths.ConfigDir())
	if err != nil {
		t.Fatalf("readdir: %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != "my-config_1.2.toml" {
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Errorf("config dir entries = %v, want only [my-config_1.2.toml] (no tmp leftovers)", names)
	}
}

// TestConfigShowRedactsSecretEnvVarsByDefault ports
// tests/config_store.rs::config_show_redacts_secret_env_vars_by_default.
func TestConfigShowRedactsSecretEnvVarsByDefault(t *testing.T) {
	store, _ := tempStore(t)
	cfg := sampleConfig("redact-test")
	cfg.Options.EnvVars = append(cfg.Options.EnvVars, "OPT_SECRET=topsecret")
	if err := store.Save(cfg); err != nil {
		t.Fatalf("save: %v", err)
	}
	shown, err := store.Show("redact-test")
	if err != nil {
		t.Fatalf("show: %v", err)
	}
	if strings.Contains(shown, "secret-value") {
		t.Errorf("secret value should be redacted: %s", shown)
	}
	if strings.Contains(shown, "topsecret") {
		t.Errorf("options env var value should be redacted: %s", shown)
	}
	if !strings.Contains(shown, "API_TOKEN") {
		t.Errorf("key name should be present: %s", shown)
	}
	if !strings.Contains(strings.ToLower(shown), "redacted") {
		t.Errorf("should indicate redaction: %s", shown)
	}
}

// TestConfigShowRedactsByDefault ports the carried
// tests/subcommands.rs::config_show_redacts_by_default (shell config, env
// value must come back as <redacted>).
func TestConfigShowRedactsByDefault(t *testing.T) {
	store, _ := tempStore(t)
	spec := domain.DefaultRunSpec()
	spec.ShellMode = true
	cfg := &NamedConfig{
		Version: 1,
		Name:    "t1",
		Target: ConfigTarget{
			Kind: "shell",
			Path: "",
			Args: []string{},
		},
		Options: spec,
		Env: ConfigEnv{
			Vars:  map[string]string{"TOKEN": "supersecret"},
			Files: []string{},
		},
	}
	if err := store.Save(cfg); err != nil {
		t.Fatalf("save: %v", err)
	}
	shown, err := store.Show("t1")
	if err != nil {
		t.Fatalf("show: %v", err)
	}
	if strings.Contains(shown, "supersecret") {
		t.Errorf("secret leaked in show output: %s", shown)
	}
	if !strings.Contains(shown, "<redacted>") {
		t.Errorf("expected <redacted> in show output: %s", shown)
	}
}

// TestShowRedactsButLaunchSpecKeepsSecrets asserts Show mutates only its
// own copy: a later LaunchSpec still yields the real values.
func TestShowRedactsButLaunchSpecKeepsSecrets(t *testing.T) {
	store, _ := tempStore(t)
	cfg := sampleConfig("keep-secret")
	cfg.Options.EnvVars = append(cfg.Options.EnvVars, "OPT_SECRET=topsecret")
	if err := store.Save(cfg); err != nil {
		t.Fatalf("save: %v", err)
	}
	if _, err := store.Show("keep-secret"); err != nil {
		t.Fatalf("show: %v", err)
	}
	spec, err := store.LaunchSpec("keep-secret", nil)
	if err != nil {
		t.Fatalf("launch_spec: %v", err)
	}
	if !containsPrefix(spec.EnvVars, "API_TOKEN=secret-value") {
		t.Errorf("env_vars = %v, want API_TOKEN=secret-value unredacted", spec.EnvVars)
	}
	if !containsPrefix(spec.EnvVars, "OPT_SECRET=topsecret") {
		t.Errorf("env_vars = %v, want OPT_SECRET=topsecret unredacted", spec.EnvVars)
	}
}

func containsPrefix(vars []string, want string) bool {
	for _, v := range vars {
		if v == want {
			return true
		}
	}
	return false
}

func TestLaunchSpecMergesConfigEnvVarsAndFiles(t *testing.T) {
	store, _ := tempStore(t)
	cfg := sampleConfig("env-merge")
	cfg.Env.Vars["TOKEN"] = "secret"
	cfg.Env.Files = append(cfg.Env.Files, "/tmp/envfile")
	// Preexisting options entries win; duplicates are not appended twice.
	cfg.Options.EnvVars = append(cfg.Options.EnvVars, "API_TOKEN=fromoptions")
	cfg.Options.EnvFiles = append(cfg.Options.EnvFiles, "/tmp/envfile")
	if err := store.Save(cfg); err != nil {
		t.Fatalf("save: %v", err)
	}

	spec, err := store.LaunchSpec("env-merge", nil)
	if err != nil {
		t.Fatalf("launch_spec: %v", err)
	}
	if !containsPrefix(spec.EnvVars, "TOKEN=secret") {
		t.Errorf("env_vars = %v, want TOKEN=secret", spec.EnvVars)
	}
	if containsPrefix(spec.EnvVars, "API_TOKEN=secret-value") {
		t.Errorf("env_vars = %v, must not override existing API_TOKEN", spec.EnvVars)
	}
	if !containsPrefix(spec.EnvVars, "API_TOKEN=fromoptions") {
		t.Errorf("env_vars = %v, want existing API_TOKEN=fromoptions kept", spec.EnvVars)
	}
	if !containsPrefix(spec.EnvFiles, "/tmp/envfile") {
		t.Errorf("env_files = %v, want /tmp/envfile", spec.EnvFiles)
	}
	n := 0
	for _, f := range spec.EnvFiles {
		if f == "/tmp/envfile" {
			n++
		}
	}
	if n != 1 {
		t.Errorf("env_files = %v, /tmp/envfile should appear exactly once", spec.EnvFiles)
	}
}

func TestLaunchReplacesAppArgsAndRejectsShellArgs(t *testing.T) {
	store, _ := tempStore(t)
	cfg := sampleConfig("launch-test")
	cfg.Target.Args = []string{"--saved"}
	if err := store.Save(cfg); err != nil {
		t.Fatalf("save: %v", err)
	}

	// trailing args replace saved app args
	spec, err := store.LaunchSpec("launch-test", []string{"--new"})
	if err != nil {
		t.Fatalf("launch_spec: %v", err)
	}
	if len(spec.AppArgs) != 1 || spec.AppArgs[0] != "--new" {
		t.Errorf("app_args = %v, want [--new]", spec.AppArgs)
	}
	if spec.AppPath == nil || *spec.AppPath != "/tmp/my.AppImage" {
		t.Errorf("app_path = %v, want /tmp/my.AppImage", spec.AppPath)
	}
	if spec.ShellMode {
		t.Error("shell_mode = true for app target, want false")
	}

	// no trailing args => keep saved
	spec2, err := store.LaunchSpec("launch-test", nil)
	if err != nil {
		t.Fatalf("launch_spec no args: %v", err)
	}
	if len(spec2.AppArgs) != 1 || spec2.AppArgs[0] != "--saved" {
		t.Errorf("app_args = %v, want [--saved]", spec2.AppArgs)
	}

	// shell target with no args succeeds and clears app path/args
	shellCfg := sampleConfig("shell-ok")
	shellCfg.Target = ConfigTarget{Kind: "shell", Path: "", Args: []string{}}
	shellCfg.Options.ShellMode = false
	if err := store.Save(shellCfg); err != nil {
		t.Fatalf("save shell: %v", err)
	}
	spec3, err := store.LaunchSpec("shell-ok", nil)
	if err != nil {
		t.Fatalf("launch_spec shell: %v", err)
	}
	if !spec3.ShellMode {
		t.Error("shell_mode = false, want true")
	}
	if spec3.AppPath != nil {
		t.Errorf("app_path = %v, want nil", *spec3.AppPath)
	}
	if len(spec3.AppArgs) != 0 {
		t.Errorf("app_args = %v, want empty", spec3.AppArgs)
	}

	// shell target rejects trailing args
	shellBad := sampleConfig("shell-test")
	shellBad.Target = ConfigTarget{Kind: "shell", Path: "", Args: []string{}}
	shellBad.Options.ShellMode = true
	if err := store.Save(shellBad); err != nil {
		t.Fatalf("save shell: %v", err)
	}
	_, err = store.LaunchSpec("shell-test", []string{"--bad"})
	if err == nil {
		t.Fatal("shell with trailing args should fail")
	}
	msg := strings.ToLower(err.Error())
	if !strings.Contains(msg, "shell") && !strings.Contains(msg, "arg") {
		t.Errorf("unexpected error: %s", msg)
	}
}

func TestLaunchSpecRejectsInvalidTargetKind(t *testing.T) {
	store, _ := tempStore(t)
	cfg := sampleConfig("weird")
	cfg.Target.Kind = "container"
	if err := store.Save(cfg); err != nil {
		t.Fatalf("save: %v", err)
	}
	if _, err := store.LaunchSpec("weird", nil); err == nil {
		t.Error("invalid target kind should error")
	}
}

func TestListSortedAndIgnoresInvalid(t *testing.T) {
	store, paths := tempStore(t)

	// missing dir => empty, no error
	names, err := store.List()
	if err != nil {
		t.Fatalf("list on missing dir: %v", err)
	}
	if len(names) != 0 {
		t.Errorf("list on missing dir = %v, want empty", names)
	}

	if err := os.MkdirAll(paths.ConfigDir(), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	want := []string{"a", "b", "c"}
	// valid stems out of order, plus stems that must be ignored
	stems := []string{"b", "a", "c", "-bad", "has space", "evil..name", ".hidden"}
	for _, n := range stems {
		if err := os.WriteFile(filepath.Join(paths.ConfigDir(), n+".toml"), []byte("version = 1\n"), 0o600); err != nil {
			t.Fatalf("write %s: %v", n, err)
		}
	}
	// non-toml files are ignored
	if err := os.WriteFile(filepath.Join(paths.ConfigDir(), "readme.txt"), []byte("x"), 0o600); err != nil {
		t.Fatalf("write txt: %v", err)
	}

	names, err = store.List()
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if strings.Join(names, ",") != strings.Join(want, ",") {
		t.Errorf("list = %v, want %v", names, want)
	}
}

func TestRemoveMissingErrorsAndRemoveDeletes(t *testing.T) {
	store, _ := tempStore(t)

	err := store.Remove("does-not-exist")
	if err == nil {
		t.Fatal("removing a missing config should error")
	}
	if !strings.Contains(strings.ToLower(err.Error()), "not found") {
		t.Errorf("error = %q, want mention of not found", err.Error())
	}

	cfg := sampleConfig("to-remove")
	if err := store.Save(cfg); err != nil {
		t.Fatalf("save: %v", err)
	}
	if err := store.Remove("to-remove"); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if _, err := store.Load("to-remove"); err == nil {
		t.Error("load after remove should fail")
	}
	names, err := store.List()
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(names) != 0 {
		t.Errorf("list after remove = %v, want empty", names)
	}
}

func TestValidateName(t *testing.T) {
	valid := []string{"a", "0", "my-config_1.2", "AbC", "a.b.c", "x-y_z.9"}
	for _, name := range valid {
		if err := ValidateName(name); err != nil {
			t.Errorf("ValidateName(%q) = %v, want nil", name, err)
		}
	}
	invalid := []string{"", "-", "-lead", "_lead", ".hidden", "..", ".", "a..b",
		"foo/bar", "foo\\bar", "foo bar", "tab\tname", "ünicode"}
	for _, name := range invalid {
		if err := ValidateName(name); err == nil {
			t.Errorf("ValidateName(%q) = nil, want error", name)
		}
	}
}

func TestLoadNormalizesMonitorDefaults(t *testing.T) {
	store, _ := tempStore(t)
	// Write an old config file directly without monitor fields
	cfg := sampleConfig("old-spec")
	cfg.Options.Monitor = nil
	cfg.Options.MonitorFS = nil
	if err := store.Save(cfg); err != nil {
		t.Fatalf("save: %v", err)
	}

	loaded, err := store.Load("old-spec")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if loaded.Options.Monitor == nil || !*loaded.Options.Monitor {
		t.Errorf("loaded Monitor = %v, want true", loaded.Options.Monitor)
	}
	if loaded.Options.MonitorFS == nil || *loaded.Options.MonitorFS {
		t.Errorf("loaded MonitorFS = %v, want false", loaded.Options.MonitorFS)
	}
}
