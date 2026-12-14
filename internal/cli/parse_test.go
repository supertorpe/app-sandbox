package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// mustRun parses args and requires a KindRun result.
func mustRun(t *testing.T, args ...string) Command {
	t.Helper()
	cmd, err := Parse(args)
	if err != nil {
		t.Fatalf("Parse(%q): unexpected error: %v", args, err)
	}
	if cmd.Kind != KindRun {
		t.Fatalf("Parse(%q): kind = %d, want KindRun", args, cmd.Kind)
	}
	return cmd
}

// mustParse parses args and requires success.
func mustParse(t *testing.T, args ...string) Command {
	t.Helper()
	cmd, err := Parse(args)
	if err != nil {
		t.Fatalf("Parse(%q): unexpected error: %v", args, err)
	}
	return cmd
}

// mustErr parses args and requires failure, returning the error.
func mustErr(t *testing.T, args ...string) error {
	t.Helper()
	cmd, err := Parse(args)
	if err == nil {
		t.Fatalf("Parse(%q): expected error, got kind = %d", args, cmd.Kind)
	}
	return err
}

// str returns a pointer to v for field assertions.
func str(v string) *string { return &v }

func TestParseDefaultsMatchSandbox(t *testing.T) {
	// no args except app => inner none, resolution 1280x800x24,
	// shm 512m, pids 512, clipboard on, audio none
	cmd := mustRun(t, "./my.AppImage")
	spec := cmd.Spec
	if spec.InnerSandbox != "none" {
		t.Errorf("InnerSandbox = %q, want none", spec.InnerSandbox)
	}
	if spec.Resolution != "1280x800x24" {
		t.Errorf("Resolution = %q, want 1280x800x24", spec.Resolution)
	}
	if spec.ShmSize != "512m" {
		t.Errorf("ShmSize = %q, want 512m", spec.ShmSize)
	}
	if spec.PidsLimit != 512 {
		t.Errorf("PidsLimit = %d, want 512", spec.PidsLimit)
	}
	if spec.Clipboard != "on" {
		t.Errorf("Clipboard = %q, want on", spec.Clipboard)
	}
	if spec.Audio != "none" {
		t.Errorf("Audio = %q, want none", spec.Audio)
	}
	if spec.Bind != "127.0.0.1" {
		t.Errorf("Bind = %q, want 127.0.0.1", spec.Bind)
	}
	if spec.AppPath == nil || *spec.AppPath != "./my.AppImage" {
		t.Errorf("AppPath = %v, want ./my.AppImage", spec.AppPath)
	}
}

func TestParseShareModesAndConflicts(t *testing.T) {
	// --share dir:ro
	cmd := mustRun(t, "--share", "/tmp/share:ro", "./app.AppImage")
	if cmd.Spec.ShareDir == nil || *cmd.Spec.ShareDir != "/tmp/share" {
		t.Errorf("ShareDir = %v, want /tmp/share", cmd.Spec.ShareDir)
	}
	if cmd.Spec.ShareMode != "ro" {
		t.Errorf("ShareMode = %q, want ro", cmd.Spec.ShareMode)
	}

	// only a trailing :ro/:rw is a mode; a colon inside the path is not
	cmd = mustRun(t, "--share", "/p:with:colon", "./app.AppImage")
	if cmd.Spec.ShareDir == nil || *cmd.Spec.ShareDir != "/p:with:colon" {
		t.Errorf("ShareDir = %v, want /p:with:colon", cmd.Spec.ShareDir)
	}
	if cmd.Spec.ShareMode != "rw" {
		t.Errorf("ShareMode = %q, want rw", cmd.Spec.ShareMode)
	}

	// --share-ro alias forces read-only
	cmd = mustRun(t, "--share-ro", "/tmp/share", "./app.AppImage")
	if cmd.Spec.ShareDir == nil || *cmd.Spec.ShareDir != "/tmp/share" {
		t.Errorf("ShareDir = %v, want /tmp/share", cmd.Spec.ShareDir)
	}
	if cmd.Spec.ShareMode != "ro" {
		t.Errorf("ShareMode = %q, want ro", cmd.Spec.ShareMode)
	}

	// conflict: --share-ro then --share ...:rw
	err := mustErr(t, "--share-ro", "/tmp/share", "--share", "/tmp/share:rw", "./app.AppImage")
	msg := strings.ToLower(err.Error())
	if !strings.Contains(msg, "conflict") && !strings.Contains(msg, "share") {
		t.Errorf("unexpected error: %s", msg)
	}

	// exact conflict messages (Rust: src/cli/mod.rs)
	err = mustErr(t, "--share", "/p:ro", "--share", "/p:rw", "./app.AppImage")
	if got, want := err.Error(), "Conflicting share modes: already set to ro, requested rw"; got != want {
		t.Errorf("error = %q, want %q", got, want)
	}
	err = mustErr(t, "--share", "/p:rw", "--share-ro", "/p", "./app.AppImage")
	if got, want := err.Error(), "Conflicting share modes: already set to rw, requested ro"; got != want {
		t.Errorf("error = %q, want %q", got, want)
	}

	// a non-explicit mode never overrides an explicit one
	cmd = mustRun(t, "--share", "/p:ro", "--share", "/q", "./app.AppImage")
	if cmd.Spec.ShareMode != "ro" {
		t.Errorf("ShareMode = %q, want ro (explicit must win)", cmd.Spec.ShareMode)
	}
	if cmd.Spec.ShareDir == nil || *cmd.Spec.ShareDir != "/q" {
		t.Errorf("ShareDir = %v, want /q", cmd.Spec.ShareDir)
	}

	// an explicit mode after a non-explicit one applies
	cmd = mustRun(t, "--share", "/p", "--share", "/q:ro", "./app.AppImage")
	if cmd.Spec.ShareMode != "ro" {
		t.Errorf("ShareMode = %q, want ro", cmd.Spec.ShareMode)
	}
	if cmd.Spec.ShareDir == nil || *cmd.Spec.ShareDir != "/q" {
		t.Errorf("ShareDir = %v, want /q", cmd.Spec.ShareDir)
	}

	// missing and empty values
	if got, want := mustErr(t, "--share").Error(), "--share requires a directory"; got != want {
		t.Errorf("error = %q, want %q", got, want)
	}
	if got, want := mustErr(t, "--share-ro").Error(), "--share-ro requires a directory"; got != want {
		t.Errorf("error = %q, want %q", got, want)
	}
	if got, want := mustErr(t, "--share", "").Error(), "--share requires a non-empty directory path"; got != want {
		t.Errorf("error = %q, want %q", got, want)
	}
	if got, want := mustErr(t, "--share", ":ro").Error(), "--share requires a non-empty directory path"; got != want {
		t.Errorf("error = %q, want %q", got, want)
	}
	if got, want := mustErr(t, "--share-ro", "").Error(), "--share-ro requires a non-empty directory path"; got != want {
		t.Errorf("error = %q, want %q", got, want)
	}
}

func TestKnownSubcommandsAreReserved(t *testing.T) {
	// launch/config/gui treated as subcommands
	cmd := mustParse(t, "launch", "mycfg", "--", "--foo")
	if cmd.Kind != KindLaunch {
		t.Fatalf("kind = %d, want KindLaunch", cmd.Kind)
	}
	if cmd.Name != "mycfg" {
		t.Errorf("Name = %q, want mycfg", cmd.Name)
	}
	if len(cmd.AppArgs) != 1 || cmd.AppArgs[0] != "--foo" {
		t.Errorf("AppArgs = %v, want [--foo]", cmd.AppArgs)
	}

	cmd = mustParse(t, "config", "list")
	if cmd.Kind != KindConfigList {
		t.Errorf("kind = %d, want KindConfigList", cmd.Kind)
	}

	cmd = mustParse(t, "gui")
	if cmd.Kind != KindGui {
		t.Errorf("kind = %d, want KindGui", cmd.Kind)
	}
}

func TestAuditReportImpliesAudit(t *testing.T) {
	cmd := mustRun(t, "--audit-report", "/tmp/audit.json", "./app.AppImage")
	if !cmd.Spec.Audit {
		t.Error("Audit = false, want true (--audit-report implies --audit)")
	}
	if cmd.Spec.AuditReport == nil || *cmd.Spec.AuditReport != "/tmp/audit.json" {
		t.Errorf("AuditReport = %v, want /tmp/audit.json", cmd.Spec.AuditReport)
	}
	if !cmd.Spec.Explicit.Audit {
		t.Error("Explicit.Audit = false, want true")
	}
}

func TestPresetInspectSetsDefaultsUnlessExplicit(t *testing.T) {
	// inspect: keep_on_failure, pids_limit=256, memory=2g,
	// shm_size=512m, audit
	cmd := mustRun(t, "--preset", "inspect", "./app.AppImage")
	spec := cmd.Spec
	spec.ApplyPreset()
	if !spec.KeepOnFailure {
		t.Error("KeepOnFailure = false, want true from preset")
	}
	if spec.PidsLimit != 256 {
		t.Errorf("PidsLimit = %d, want 256 from preset", spec.PidsLimit)
	}
	if spec.Memory == nil || *spec.Memory != "2g" {
		t.Errorf("Memory = %v, want 2g from preset", spec.Memory)
	}
	if spec.ShmSize != "512m" {
		t.Errorf("ShmSize = %q, want 512m from preset", spec.ShmSize)
	}
	if !spec.Audit {
		t.Error("Audit = false, want true from preset")
	}

	// explicit flags override preset defaults
	cmd = mustRun(t, "--preset", "inspect", "--pids-limit", "128", "--shm-size", "1g", "./app.AppImage")
	spec = cmd.Spec
	spec.ApplyPreset()
	if spec.PidsLimit != 128 {
		t.Errorf("PidsLimit = %d, want 128 (explicit must override preset)", spec.PidsLimit)
	}
	if spec.ShmSize != "1g" {
		t.Errorf("ShmSize = %q, want 1g (explicit must override preset)", spec.ShmSize)
	}
}

func TestInvalidResolutionBindDpiSizeRejected(t *testing.T) {
	bad := [][]string{
		{"--shell", "--resolution", "100x100x24"},
		{"--shell", "--resolution", "1280x800x99"},
		{"--shell", "--bind", "bad addr"},
		{"--shell", "--dpi", "10"},
		{"--shell", "--dpi", "999"},
		{"--shell", "--shm-size", "notasize"},
	}
	for _, args := range bad {
		cmd := mustRun(t, args...)
		spec := cmd.Spec
		if _, err := spec.Validate(); err == nil {
			t.Errorf("Parse(%q): expected validation error", args)
		}
	}
}

func TestEnvInternalKeysRejected(t *testing.T) {
	cmd := mustRun(t, "--shell", "--env", "HOME=/tmp/evil")
	spec := cmd.Spec
	_, err := spec.Validate()
	if err == nil {
		t.Fatal("expected validation error for internal env key")
	}
	msg := err.Error()
	if !strings.Contains(msg, "HOME") && !strings.Contains(strings.ToLower(msg), "internal") {
		t.Errorf("unexpected error: %s", msg)
	}
}

func TestInputDuplicateBasenameRejected(t *testing.T) {
	base := t.TempDir()
	d1 := filepath.Join(base, "dir1")
	d2 := filepath.Join(base, "dir2")
	for _, d := range []string{d1, d2} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(d1, "file.txt"), []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d2, "file.txt"), []byte("b"), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := mustRun(t,
		"--shell",
		"--input", filepath.Join(d1, "file.txt"),
		"--input", filepath.Join(d2, "file.txt"),
	)
	spec := cmd.Spec
	_, err := spec.Validate()
	if err == nil {
		t.Fatal("expected validation error for duplicate --input basename")
	}
	if !strings.Contains(strings.ToLower(err.Error()), "duplicate") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestEnvValidationErrorsDoNotEchoSecretValues(t *testing.T) {
	cmd := mustRun(t, "--env", "BAD VALUE=secret", "--shell")
	spec := cmd.Spec
	spec.ApplyPreset()
	_, err := spec.Validate()
	if err == nil {
		t.Fatal("expected validation error for invalid env key")
	}
	msg := err.Error()
	if strings.Contains(msg, "secret") {
		t.Errorf("env validation leaked secret: %s", msg)
	}
	if !strings.Contains(msg, "KEY=VAL") && !strings.Contains(strings.ToLower(msg), "invalid --env") {
		t.Errorf("unexpected error: %s", msg)
	}
}

func TestReservedSubcommandsRequireExplicitPathForCollidingAppNames(t *testing.T) {
	// bare "launch" is treated as the launch subcommand, not an app named launch
	err := mustErr(t, "launch")
	if !strings.Contains(err.Error(), "launch requires <config-name>") {
		t.Errorf("error = %q, want launch requires <config-name>", err)
	}
	// explicit path runs an app whose name collides
	cmd := mustRun(t, "./launch")
	if cmd.Spec.AppPath == nil || *cmd.Spec.AppPath != "./launch" {
		t.Errorf("AppPath = %v, want ./launch", cmd.Spec.AppPath)
	}
	cmd = mustRun(t, "./config")
	if cmd.Spec.AppPath == nil || *cmd.Spec.AppPath != "./config" {
		t.Errorf("AppPath = %v, want ./config", cmd.Spec.AppPath)
	}
}

// Port of tests/subcommands.rs::launch_rejects_run_flag_overrides.
func TestLaunchRejectsRunFlagOverrides(t *testing.T) {
	err := mustErr(t, "launch", "mycfg", "--no-network")
	msg := strings.ToLower(err.Error())
	if !(strings.Contains(msg, "override") ||
		strings.Contains(msg, "not") ||
		strings.Contains(msg, "flag") ||
		strings.Contains(msg, "trailing") ||
		strings.Contains(msg, "only")) {
		t.Errorf("unexpected error: %s", msg)
	}
}

// Parser half of tests/subcommands.rs::desktop_entry_points_to_app_sandbox_launcher
// (the Exec= stdout assertion belongs to the dispatch task).
func TestDesktopEntryParsing(t *testing.T) {
	cmd := mustParse(t, "desktop-entry", "--print")
	if cmd.Kind != KindDesktopEntryPrint {
		t.Errorf("kind = %d, want KindDesktopEntryPrint", cmd.Kind)
	}
	if got, want := mustErr(t, "desktop-entry").Error(), "desktop-entry requires --print"; got != want {
		t.Errorf("error = %q, want %q", got, want)
	}
}

func TestEmptyArgsIsGui(t *testing.T) {
	cmd := mustParse(t)
	if cmd.Kind != KindGui {
		t.Errorf("kind = %d, want KindGui", cmd.Kind)
	}
}

func TestRunForms(t *testing.T) {
	// explicit run subcommand with an app
	cmd := mustRun(t, "run", "./app.AppImage")
	if cmd.Spec.AppPath == nil || *cmd.Spec.AppPath != "./app.AppImage" {
		t.Errorf("AppPath = %v, want ./app.AppImage", cmd.Spec.AppPath)
	}

	// bare "run" parses to defaults
	cmd = mustRun(t, "run")
	if cmd.Spec.ShellMode {
		t.Error("ShellMode = true, want false")
	}
	if cmd.Spec.AppPath != nil {
		t.Errorf("AppPath = %v, want nil", cmd.Spec.AppPath)
	}

	// --shell without an app: parses and validates
	cmd = mustRun(t, "--shell")
	if !cmd.Spec.ShellMode {
		t.Error("ShellMode = false, want true")
	}
	if cmd.Spec.AppPath != nil {
		t.Errorf("AppPath = %v, want nil", cmd.Spec.AppPath)
	}
	if _, err := cmd.Spec.Validate(); err != nil {
		t.Errorf("--shell without app should validate: %v", err)
	}
}

func TestReservedWordFallthroughToRun(t *testing.T) {
	// explicit path wins over the reserved word
	cmd := mustRun(t, "./list")
	if cmd.Spec.AppPath == nil || *cmd.Spec.AppPath != "./list" {
		t.Errorf("AppPath = %v, want ./list", cmd.Spec.AppPath)
	}

	// a reserved word after an option is the app path, not a subcommand
	cmd = mustRun(t, "--verbose", "list")
	if !cmd.Spec.Verbose {
		t.Error("Verbose = false, want true")
	}
	if cmd.Spec.AppPath == nil || *cmd.Spec.AppPath != "list" {
		t.Errorf("AppPath = %v, want list", cmd.Spec.AppPath)
	}

	// but the bare reserved word dispatches
	cmd2 := mustParse(t, "list")
	if cmd2.Kind != KindList {
		t.Errorf("kind = %d, want KindList", cmd2.Kind)
	}
}

func TestReservedSubcommandDispatch(t *testing.T) {
	cases := []struct {
		args []string
		want CommandKind
	}{
		{[]string{"list"}, KindList},
		{[]string{"ps"}, KindList},
		{[]string{"doctor"}, KindDoctor},
		{[]string{"install-desktop"}, KindInstallDesktop},
		{[]string{"uninstall-desktop"}, KindUninstallDesktop},
		{[]string{"gui"}, KindGui},
	}
	for _, tc := range cases {
		cmd := mustParse(t, tc.args...)
		if cmd.Kind != tc.want {
			t.Errorf("Parse(%q): kind = %d, want %d", tc.args, cmd.Kind, tc.want)
		}
	}
}

func TestLogsParsing(t *testing.T) {
	cmd := mustParse(t, "logs", "myapp", "--follow", "--tail", "50")
	if cmd.Kind != KindLogs {
		t.Fatalf("kind = %d, want KindLogs", cmd.Kind)
	}
	if cmd.Name != "myapp" {
		t.Errorf("Name = %q, want myapp", cmd.Name)
	}
	if !cmd.Follow {
		t.Error("Follow = false, want true")
	}
	if cmd.Tail != 50 {
		t.Errorf("Tail = %d, want 50", cmd.Tail)
	}

	// defaults: no follow, tail 200
	cmd = mustParse(t, "logs", "myapp")
	if cmd.Follow {
		t.Error("Follow = true, want false")
	}
	if cmd.Tail != 200 {
		t.Errorf("Tail = %d, want 200", cmd.Tail)
	}

	// -f short flag
	cmd = mustParse(t, "logs", "myapp", "-f")
	if !cmd.Follow {
		t.Error("Follow = false, want true for -f")
	}

	// errors, exact Rust messages
	if got, want := mustErr(t, "logs").Error(), "logs requires <name>"; got != want {
		t.Errorf("error = %q, want %q", got, want)
	}
	if got, want := mustErr(t, "logs", "a", "b").Error(), "Unexpected logs argument: b"; got != want {
		t.Errorf("error = %q, want %q", got, want)
	}
	if got, want := mustErr(t, "logs", "a", "--bogus").Error(), "Unknown logs option: --bogus"; got != want {
		t.Errorf("error = %q, want %q", got, want)
	}
	if got, want := mustErr(t, "logs", "a", "--tail").Error(), "--tail requires N"; got != want {
		t.Errorf("error = %q, want %q", got, want)
	}
	if got, want := mustErr(t, "logs", "a", "--tail", "abc").Error(), "invalid digit found in string"; got != want {
		t.Errorf("error = %q, want %q", got, want)
	}
}

func TestLaunchParsing(t *testing.T) {
	// bare launch cfg
	cmd := mustParse(t, "launch", "cfg")
	if cmd.Kind != KindLaunch {
		t.Fatalf("kind = %d, want KindLaunch", cmd.Kind)
	}
	if cmd.Name != "cfg" {
		t.Errorf("Name = %q, want cfg", cmd.Name)
	}
	if len(cmd.AppArgs) != 0 {
		t.Errorf("AppArgs = %v, want empty", cmd.AppArgs)
	}

	// launch cfg -- a b
	cmd = mustParse(t, "launch", "cfg", "--", "a", "b")
	if cmd.Name != "cfg" {
		t.Errorf("Name = %q, want cfg", cmd.Name)
	}
	if len(cmd.AppArgs) != 2 || cmd.AppArgs[0] != "a" || cmd.AppArgs[1] != "b" {
		t.Errorf("AppArgs = %v, want [a b]", cmd.AppArgs)
	}

	// launch with no config name
	if got, want := mustErr(t, "launch").Error(), "launch requires <config-name>"; got != want {
		t.Errorf("error = %q, want %q", got, want)
	}

	// anything but -- after the name is rejected
	if got, want := mustErr(t, "launch", "cfg", "--no-network").Error(),
		"launch accepts only <config-name> and optional -- <app-args...>"; got != want {
		t.Errorf("error = %q, want %q", got, want)
	}
}

func TestConfigParsing(t *testing.T) {
	cmd := mustParse(t, "config", "show", "x")
	if cmd.Kind != KindConfigShow {
		t.Fatalf("kind = %d, want KindConfigShow", cmd.Kind)
	}
	if cmd.Name != "x" {
		t.Errorf("Name = %q, want x", cmd.Name)
	}

	cmd = mustParse(t, "config", "rm", "x")
	if cmd.Kind != KindConfigRm {
		t.Fatalf("kind = %d, want KindConfigRm", cmd.Kind)
	}
	if cmd.Name != "x" {
		t.Errorf("Name = %q, want x", cmd.Name)
	}

	cmd = mustParse(t, "config", "list")
	if cmd.Kind != KindConfigList {
		t.Errorf("kind = %d, want KindConfigList", cmd.Kind)
	}

	if got, want := mustErr(t, "config").Error(), "config requires a subcommand"; got != want {
		t.Errorf("error = %q, want %q", got, want)
	}
	if got, want := mustErr(t, "config", "show").Error(), "config show requires <name>"; got != want {
		t.Errorf("error = %q, want %q", got, want)
	}
	if got, want := mustErr(t, "config", "rm").Error(), "config rm requires <name>"; got != want {
		t.Errorf("error = %q, want %q", got, want)
	}
	if got, want := mustErr(t, "config", "frobnicate").Error(), "unknown config subcommand: frobnicate"; got != want {
		t.Errorf("error = %q, want %q", got, want)
	}
}

func TestSimpleSubcommandParsing(t *testing.T) {
	// name-taking subcommands
	for _, sub := range []string{"open", "stop", "inspect"} {
		var want CommandKind
		switch sub {
		case "open":
			want = KindOpen
		case "stop":
			want = KindStop
		case "inspect":
			want = KindInspect
		}
		cmd := mustParse(t, sub, "myapp")
		if cmd.Kind != want {
			t.Errorf("Parse(%q): kind = %d, want %d", sub, cmd.Kind, want)
		}
		if cmd.Name != "myapp" {
			t.Errorf("Parse(%q): Name = %q, want myapp", sub, cmd.Name)
		}
		if got, want := mustErr(t, sub).Error(), sub+" requires <name>"; got != want {
			t.Errorf("error = %q, want %q", got, want)
		}
	}
}

func TestRmForce(t *testing.T) {
	cmd := mustParse(t, "rm", "-f", "name")
	if cmd.Kind != KindRm {
		t.Fatalf("kind = %d, want KindRm", cmd.Kind)
	}
	if cmd.Name != "name" {
		t.Errorf("Name = %q, want name", cmd.Name)
	}
	if !cmd.Force {
		t.Error("Force = false, want true")
	}

	// --force long form
	cmd = mustParse(t, "rm", "--force", "name")
	if !cmd.Force {
		t.Error("Force = false, want true for --force")
	}

	// without force
	cmd = mustParse(t, "rm", "name")
	if cmd.Force {
		t.Error("Force = true, want false")
	}

	if got, want := mustErr(t, "rm").Error(), "rm requires <name>"; got != want {
		t.Errorf("error = %q, want %q", got, want)
	}
}

func TestAllRunFlags(t *testing.T) {
	cmd := mustRun(t,
		"--profile", "p",
		"--resolution", "1920x1080x24",
		"--dpi", "120",
		"--shm-size", "1g",
		"--memory", "2g",
		"--cpus", "2",
		"--pids-limit", "256",
		"--env", "FOO=bar",
		"--env-file", "f",
		"--workdir", "/w",
		"--runtime", "r",
		"--inner-sandbox", "nono",
		"--preset", "inspect",
		"--keep",
		"--keep-on-failure",
		"--audit",
		"--audit-report", "out.json",
		"--clipboard", "off",
		"--audio", "pulse",
		"--gpu",
		"--verbose",
		"--diagnose",
		"--port", "6081",
		"--bind", "127.0.0.1",
		"--name", "n",
		"--build",
	)
	spec := cmd.Spec

	checks := []struct {
		name string
		got  any
		want any
	}{
		{"Profile", spec.Profile, str("p")},
		{"Resolution", spec.Resolution, "1920x1080x24"},
		{"DPI", spec.DPI, str("120")},
		{"ShmSize", spec.ShmSize, "1g"},
		{"Explicit.ShmSize", spec.Explicit.ShmSize, true},
		{"Memory", spec.Memory, str("2g")},
		{"Explicit.Memory", spec.Explicit.Memory, true},
		{"CPUs", spec.CPUs, str("2")},
		{"PidsLimit", spec.PidsLimit, 256},
		{"Explicit.PidsLimit", spec.Explicit.PidsLimit, true},
		{"EnvVars", spec.EnvVars, []string{"FOO=bar"}},
		{"EnvFiles", spec.EnvFiles, []string{"f"}},
		{"Workdir", spec.Workdir, str("/w")},
		{"Runtime", spec.Runtime, str("r")},
		{"InnerSandbox", spec.InnerSandbox, "nono"},
		{"Preset", spec.Preset, str("inspect")},
		{"Keep", spec.Keep, true},
		{"Explicit.Keep", spec.Explicit.Keep, true},
		{"KeepOnFailure", spec.KeepOnFailure, true},
		{"Explicit.KeepOnFailure", spec.Explicit.KeepOnFailure, true},
		{"Audit", spec.Audit, true},
		{"Explicit.Audit", spec.Explicit.Audit, true},
		{"AuditReport", spec.AuditReport, str("out.json")},
		{"Clipboard", spec.Clipboard, "off"},
		{"Audio", spec.Audio, "pulse"},
		{"GPU", spec.GPU, true},
		{"Verbose", spec.Verbose, true},
		{"Diagnose", spec.Diagnose, true},
		{"Port", spec.Port, intPtr(6081)},
		{"Bind", spec.Bind, "127.0.0.1"},
		{"Name", spec.Name, str("n")},
		{"Build", spec.Build, true},
	}
	for _, c := range checks {
		if !equalValue(c.got, c.want) {
			t.Errorf("%s = %v, want %v", c.name, c.got, c.want)
		}
	}
}

func TestRunFlagMissingValueErrors(t *testing.T) {
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"--input"}, "--input requires a path"},
		{[]string{"--output"}, "--output requires a directory"},
		{[]string{"--profile"}, "--profile requires a name or path"},
		{[]string{"--resolution"}, "--resolution requires WxHxD"},
		{[]string{"--dpi"}, "--dpi requires a number"},
		{[]string{"--shm-size"}, "--shm-size requires a size"},
		{[]string{"--memory"}, "--memory requires a size"},
		{[]string{"--cpus"}, "--cpus requires a number"},
		{[]string{"--pids-limit"}, "--pids-limit requires a number"},
		{[]string{"--env"}, "--env requires KEY=VAL"},
		{[]string{"--env-file"}, "--env-file requires a path"},
		{[]string{"--workdir"}, "--workdir requires a path"},
		{[]string{"--runtime"}, "--runtime requires a name"},
		{[]string{"--inner-sandbox"}, "--inner-sandbox requires none|nono"},
		{[]string{"--preset"}, "--preset requires inspect|shell|trusted"},
		{[]string{"--audit-report"}, "--audit-report requires a path"},
		{[]string{"--clipboard"}, "--clipboard requires on|off"},
		{[]string{"--audio"}, "--audio requires none|pulse|pipewire"},
		{[]string{"--port"}, "--port requires a number"},
		{[]string{"--bind"}, "--bind requires an address"},
		{[]string{"--name"}, "--name requires a value"},
		{[]string{"--image"}, "--image requires a profile name"},
	}
	for _, tc := range cases {
		if got := mustErr(t, tc.args...).Error(); got != tc.want {
			t.Errorf("Parse(%q): error = %q, want %q", tc.args, got, tc.want)
		}
	}
}

func TestUnknownOptionAndUnexpectedArgument(t *testing.T) {
	if got, want := mustErr(t, "--bogus").Error(), "Unknown option: --bogus"; got != want {
		t.Errorf("error = %q, want %q", got, want)
	}
	if got, want := mustErr(t, "run", "--bogus").Error(), "Unknown option: --bogus"; got != want {
		t.Errorf("error = %q, want %q", got, want)
	}
	if got, want := mustErr(t, "-x").Error(), "Unknown option: -x"; got != want {
		t.Errorf("error = %q, want %q", got, want)
	}
	if got, want := mustErr(t, "first", "second").Error(), "Unexpected argument: second"; got != want {
		t.Errorf("error = %q, want %q", got, want)
	}
	if got, want := mustErr(t, "--pids-limit", "abc").Error(), "invalid digit found in string"; got != want {
		t.Errorf("error = %q, want %q", got, want)
	}
	if got, want := mustErr(t, "--port", "999999999999").Error(), "number too large to fit in target type"; got != want {
		t.Errorf("error = %q, want %q", got, want)
	}
}

func TestHelpAndVersionRequested(t *testing.T) {
	if got, want := mustErr(t, "--help").Error(), "help requested"; got != want {
		t.Errorf("error = %q, want %q", got, want)
	}
	if got, want := mustErr(t, "-h").Error(), "help requested"; got != want {
		t.Errorf("error = %q, want %q", got, want)
	}
	if got, want := mustErr(t, "--version").Error(), "version requested"; got != want {
		t.Errorf("error = %q, want %q", got, want)
	}
	if got, want := mustErr(t, "run", "--help").Error(), "help requested"; got != want {
		t.Errorf("error = %q, want %q", got, want)
	}
	if got, want := mustErr(t, "run", "--version").Error(), "version requested"; got != want {
		t.Errorf("error = %q, want %q", got, want)
	}
}

func TestRunDoubleDashAppArgs(t *testing.T) {
	cmd := mustRun(t, "./app", "--", "--flag", "pos")
	if cmd.Spec.AppPath == nil || *cmd.Spec.AppPath != "./app" {
		t.Errorf("AppPath = %v, want ./app", cmd.Spec.AppPath)
	}
	if len(cmd.Spec.AppArgs) != 2 || cmd.Spec.AppArgs[0] != "--flag" || cmd.Spec.AppArgs[1] != "pos" {
		t.Errorf("AppArgs = %v, want [--flag pos]", cmd.Spec.AppArgs)
	}

	// everything after -- is an app arg, even option-looking tokens
	cmd = mustRun(t, "--shell", "--", "--no-network")
	if !cmd.Spec.ShellMode {
		t.Error("ShellMode = false, want true")
	}
	if len(cmd.Spec.AppArgs) != 1 || cmd.Spec.AppArgs[0] != "--no-network" {
		t.Errorf("AppArgs = %v, want [--no-network]", cmd.Spec.AppArgs)
	}
}

// equalValue compares field values, dereferencing string/int pointers.
func equalValue(got, want any) bool {
	switch w := want.(type) {
	case *string:
		g, ok := got.(*string)
		if !ok || g == nil {
			return false
		}
		if w == nil {
			return true
		}
		return *g == *w
	case *int:
		g, ok := got.(*int)
		if !ok || g == nil {
			return false
		}
		return *g == *w
	case []string:
		g, ok := got.([]string)
		if !ok || len(g) != len(w) {
			return false
		}
		for i := range w {
			if g[i] != w[i] {
				return false
			}
		}
		return true
	default:
		return got == want
	}
}

func intPtr(v int) *int { return &v }

func TestParseImageFlag(t *testing.T) {
	cmd := mustRun(t, "--image", "myimg", "--shell")
	if cmd.Spec.Image == nil || *cmd.Spec.Image != "myimg" {
		t.Fatalf("Image = %v, want myimg", cmd.Spec.Image)
	}

	if got, want := mustErr(t, "--image").Error(), "--image requires a profile name"; got != want {
		t.Fatalf("missing value error = %q, want %q", got, want)
	}

	if err := mustErr(t, "--image", "   ", "--shell"); err == nil {
		t.Fatal("expected error for whitespace-only --image")
	} else if !strings.Contains(err.Error(), "--image requires a non-empty profile name") {
		t.Fatalf("whitespace error = %q", err.Error())
	}

	if err := mustErr(t, "--image", "", "--shell"); err == nil {
		t.Fatal("expected error for empty --image")
	}
}

func TestParseRunSubcommandIsExplicit(t *testing.T) {
	cmd, err := Parse([]string{"run", "--bind", "0.0.0.0", "./apps/simulide", "--", "--flag"})
	if err != nil {
		t.Fatal(err)
	}
	if cmd.Kind != KindRun || !cmd.ExplicitRun {
		t.Fatalf("cmd=%+v", cmd)
	}
	if cmd.Spec.Bind != "0.0.0.0" || cmd.Spec.AppPath == nil || *cmd.Spec.AppPath != "./apps/simulide" {
		t.Fatalf("spec=%+v", cmd.Spec)
	}
}

func TestParseFallthroughRunIsNotExplicit(t *testing.T) {
	cmd, err := Parse([]string{"./apps/simulide", "--", "--foo"})
	if err != nil {
		t.Fatal(err)
	}
	if cmd.Kind != KindRun || cmd.ExplicitRun {
		t.Fatalf("cmd=%+v", cmd)
	}
	if len(cmd.Spec.AppArgs) != 1 || cmd.Spec.AppArgs[0] != "--foo" {
		t.Fatalf("appArgs=%v", cmd.Spec.AppArgs)
	}
}

func TestParseRunNoMonitor(t *testing.T) {
	cmd := mustRun(t, "run", "--no-monitor", "--shell")
	if cmd.Spec.Monitor == nil || *cmd.Spec.Monitor != false {
		t.Fatalf("Monitor = %v, want false", cmd.Spec.Monitor)
	}
	if !cmd.Spec.Explicit.Monitor {
		t.Fatal("Explicit.Monitor = false, want true")
	}
	if cmd.Spec.Explicit.MonitorFS {
		t.Fatal("Explicit.MonitorFS = true, want false when only --no-monitor passed")
	}
	if cmd.Spec.MonitorFS == nil || *cmd.Spec.MonitorFS != false {
		t.Fatalf("MonitorFS = %v, want default false", cmd.Spec.MonitorFS)
	}
}

func TestParseRunMonitorFS(t *testing.T) {
	cmd := mustRun(t, "run", "--monitor-fs", "--shell")
	if cmd.Spec.MonitorFS == nil || *cmd.Spec.MonitorFS != true {
		t.Fatalf("MonitorFS = %v, want true", cmd.Spec.MonitorFS)
	}
	if !cmd.Spec.Explicit.MonitorFS {
		t.Fatal("Explicit.MonitorFS = false, want true")
	}
	if cmd.Spec.Explicit.Monitor {
		t.Fatal("Explicit.Monitor = true, want false when only --monitor-fs passed")
	}
	if cmd.Spec.Monitor == nil || *cmd.Spec.Monitor != true {
		t.Fatalf("Monitor = %v, want default true", cmd.Spec.Monitor)
	}
}

func TestParseRunNoMonitorFS(t *testing.T) {
	cmd := mustRun(t, "run", "--no-monitor-fs", "--shell")
	if cmd.Spec.MonitorFS == nil || *cmd.Spec.MonitorFS != false {
		t.Fatalf("MonitorFS = %v, want false", cmd.Spec.MonitorFS)
	}
	if !cmd.Spec.Explicit.MonitorFS {
		t.Fatal("Explicit.MonitorFS = false, want true")
	}
	if cmd.Spec.Explicit.Monitor {
		t.Fatal("Explicit.Monitor = true, want false when only --no-monitor-fs passed")
	}
	if cmd.Spec.Monitor == nil || *cmd.Spec.Monitor != true {
		t.Fatalf("Monitor = %v, want default true", cmd.Spec.Monitor)
	}
}
