package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"app-sandbox/internal/config"
	"app-sandbox/internal/domain"
	"app-sandbox/internal/state"
	"app-sandbox/internal/testutil"
)

// wantUsage is the expected usage text printed to stderr (plus eprintln's
// trailing newline). Every usage print in runCLI must match it byte-for-byte.
const wantUsage = "Usage: app-sandbox [options] <app> [-- <app-args...>]        (opens dashboard prefilled, no auto-run)\n" +
	"       app-sandbox run [options] <app> [-- <app-args...>]  (runs supervised directly)\n" +
	"       app-sandbox run [options] --shell                   (runs supervised directly)\n" +
	"       app-sandbox gui\n" +
	"       app-sandbox list|ps\n" +
	"       app-sandbox logs <name> [--follow] [--tail N]\n" +
	"       app-sandbox open <name>\n" +
	"       app-sandbox stop <name>\n" +
	"       app-sandbox rm <name> [--force]\n" +
	"       app-sandbox inspect <name>\n" +
	"       app-sandbox doctor\n" +
	"       app-sandbox desktop-entry --print\n" +
	"       app-sandbox install-desktop|uninstall-desktop\n" +
	"\n" +
	"Run options:\n" +
	"  --no-monitor     Disable network monitoring (default: on)\n" +
	"  --monitor-fs     Enable filesystem access tracing (default: off; reduced isolation, adds SYS_PTRACE cap)\n" +
	"  --no-monitor-fs  Disable filesystem access tracing\n"

// tempXDG points HOME and every XDG lookup at a fresh temp tree so tests
// never touch the developer's real config, cache, state or data directories.
func tempXDG(t *testing.T) {
	t.Helper()
	base := t.TempDir()
	t.Setenv("HOME", filepath.Join(base, "home"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(base, "config"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(base, "cache"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(base, "state"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(base, "data"))
}

// runCLICaptured runs runCLI with os.Stdout/os.Stderr swapped for pipes and
// returns the exit code plus both streams' full contents.
func runCLICaptured(t *testing.T, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	or, ow, err := os.Pipe()
	if err != nil {
		t.Fatalf("stdout pipe: %v", err)
	}
	er, ew, err := os.Pipe()
	if err != nil {
		t.Fatalf("stderr pipe: %v", err)
	}
	oldOut, oldErr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = ow, ew
	defer func() { os.Stdout, os.Stderr = oldOut, oldErr }()
	code = runCLI(args)
	os.Stdout, os.Stderr = oldOut, oldErr
	_ = ow.Close()
	_ = ew.Close()
	out, rerr := io.ReadAll(or)
	if rerr != nil {
		t.Fatalf("read stdout: %v", rerr)
	}
	errOut, rerr := io.ReadAll(er)
	if rerr != nil {
		t.Fatalf("read stderr: %v", rerr)
	}
	_ = or.Close()
	_ = er.Close()
	return code, string(out), string(errOut)
}

// writeFakeApp creates a regular file standing in for a sandboxed app
// (domain.Validate only requires IsRegular).
func writeFakeApp(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "demo.AppImage")
	if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatalf("writing fake app: %v", err)
	}
	return path
}

// noopOpener shadows xdg-open in the mock dir so session.OpenBrowser never
// launches a real browser during tests.
func noopOpener(t *testing.T, dockerDir string) {
	t.Helper()
	path := filepath.Join(dockerDir, "xdg-open")
	if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatalf("writing noop xdg-open: %v", err)
	}
	if err := os.Chmod(path, 0o755); err != nil {
		t.Fatalf("chmod noop xdg-open: %v", err)
	}
}

// serveReady starts an HTTP server answering 200 on an ephemeral local port
// and points the mock docker's port mapping at it, so the supervised
// readiness probe succeeds immediately.
func serveReady(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	port := ln.Addr().(*net.TCPAddr).Port
	t.Setenv("MOCK_DOCKER_HOST_PORT", strconv.Itoa(port))
	return port
}

// readDockerLog returns the full mock docker invocation log.
func readDockerLog(t *testing.T, logPath string) string {
	t.Helper()
	b, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("reading docker log: %v", err)
	}
	return string(b)
}

// pad right-pads s with spaces to width, mirroring Rust's {:<width} format
// spec used by the session list header and rows.
func pad(s string, width int) string {
	if len(s) >= width {
		return s
	}
	return s + strings.Repeat(" ", width-len(s))
}

// --- run ---

// TestRunHappyPath drives the full dispatch: parse → preset/validate →
// ensure image → supervised run against a live readiness endpoint, and pins
// the docker invocation log (Rust tests/run_command.rs::run_shell_...).
func TestRunHappyPath(t *testing.T) {
	dockerDir, logPath := testutil.MockDocker(t)
	noopOpener(t, dockerDir)
	tempXDG(t)
	app := writeFakeApp(t)
	port := serveReady(t)

	code, stdout, stderr := runCLICaptured(t, "run", app)
	if code != 0 {
		t.Fatalf("exit=%d, want 0; stderr=%s", code, stderr)
	}
	wantOpen := "Open: http://127.0.0.1:" + strconv.Itoa(port) +
		"/vnc.html?autoconnect=true&resize=remote&path=websockify"
	// Rust run.rs:385 uses println! — the Open: line goes to stdout; all
	// progress lines stay on stderr.
	if stdout != wantOpen+"\n" {
		t.Errorf("stdout=%q, want %q", stdout, wantOpen+"\n")
	}
	if strings.Contains(stderr, "Open:") {
		t.Errorf("Open: line must not appear on stderr:\n%s", stderr)
	}
	log := readDockerLog(t, logPath)
	foundRun := false
	for _, line := range strings.Split(log, "\n") {
		if strings.HasPrefix(line, "run -d ") && strings.Contains(line, "--cap-drop ALL") {
			foundRun = true
		}
	}
	if !foundRun {
		t.Errorf("docker log lacks `run -d ... --cap-drop ALL`:\n%s", log)
	}
}

// TestRunDiagnoseSummary pins src/main.rs:114-116 + src/docker/run.rs:571:
// --diagnose/--verbose print diagnose_summary to stderr as the FIRST action
// of the run path, before EnsureImage (which is what writes the docker log).
func TestRunDiagnoseSummary(t *testing.T) {
	dockerDir, logPath := testutil.MockDocker(t)
	noopOpener(t, dockerDir)
	tempXDG(t)
	app := writeFakeApp(t)
	serveReady(t)

	want := "[sandbox] diagnose: shell=false network=true share=- share_mode=rw " +
		"profile=- resolution=1280x800x24 dpi=- shm=512m memory=- cpus=- pids=512 " +
		"runtime=- inner_sandbox=none keep=false keep_on_failure=true audit=true " +
		"clipboard=on audio=none gpu=false bind=127.0.0.1 port=- app=" + app +
		" args_count=0 env_keys_count=0 env_files_count=0"

	for _, flag := range []string{"--diagnose", "--verbose"} {
		code, stdout, stderr := runCLICaptured(t, "run", flag, app)
		if code != 0 {
			t.Fatalf("%s: exit=%d, want 0; stderr=%s", flag, code, stderr)
		}
		if strings.Contains(stdout, "diagnose") {
			t.Errorf("%s: summary must go to stderr, not stdout:\n%s", flag, stdout)
		}
		// The summary must be stderr's first line: runSpec prints it before
		// EnsureImage, Waiting-for-noVNC, and every other run-path line.
		first, _, _ := strings.Cut(stderr, "\n")
		if first != want {
			t.Errorf("%s: first stderr line = %q\nwant           = %q", flag, first, want)
		}
		if !strings.Contains(stderr, "[sandbox] Waiting for noVNC") {
			t.Errorf("%s: missing waiting line:\n%s", flag, stderr)
		}
	}

	// Ordering proof: with EnsureImage forced to fail, the summary has
	// already been printed (if it were printed after ensure_image, it would
	// never appear) while the docker log shows docker did run.
	t.Setenv("MOCK_DOCKER_IMAGE_EXISTS_RC", "1")
	t.Setenv("MOCK_DOCKER_BUILD_RC", "1")
	code, _, stderr := runCLICaptured(t, "run", "--diagnose", app)
	if code != 1 {
		t.Errorf("build-failure exit=%d, want 1; stderr=%s", code, stderr)
	}
	first, _, _ := strings.Cut(stderr, "\n")
	if first != want {
		t.Errorf("build-failure: first stderr line = %q\nwant          = %q", first, want)
	}
	if !strings.Contains(stderr, "docker build failed") {
		t.Errorf("build-failure stderr missing build error:\n%s", stderr)
	}
	if log := readDockerLog(t, logPath); !strings.Contains(log, "image inspect") {
		t.Errorf("docker should run after the summary, log:\n%s", log)
	}
}

// TestMissingAppPrintsUsageAndSkipsDocker: validation failure must print the
// [sandbox] message plus usage, exit 2, and never touch docker
// (Review Focus #5).
func TestMissingAppPrintsUsageAndSkipsDocker(t *testing.T) {
	_, logPath := testutil.MockDocker(t)
	tempXDG(t)

	code, stdout, stderr := runCLICaptured(t, "run")
	if code != 2 {
		t.Errorf("exit=%d, want 2", code)
	}
	if stdout != "" {
		t.Errorf("stdout=%q, want empty", stdout)
	}
	if want := "[sandbox] Missing <app> argument\n" + wantUsage; stderr != want {
		t.Errorf("stderr=%q\nwant=%q", stderr, want)
	}
	if log := readDockerLog(t, logPath); log != "" {
		t.Errorf("docker log should be empty, got:\n%s", log)
	}
}

// TestBadResolutionRejectedBeforeDocker: a bad --resolution with no app
// exits 2 (validation stops at Missing <app>, usage printed) with docker
// untouched — the brief's exit-2 expectation.
func TestBadResolutionRejectedBeforeDocker(t *testing.T) {
	_, logPath := testutil.MockDocker(t)
	tempXDG(t)

	code, _, stderr := runCLICaptured(t, "run", "--resolution", "bad")
	if code != 2 {
		t.Errorf("exit=%d, want 2", code)
	}
	if !strings.Contains(stderr, "Usage: app-sandbox") {
		t.Errorf("stderr should contain usage:\n%s", stderr)
	}
	if log := readDockerLog(t, logPath); log != "" {
		t.Errorf("docker log should be empty, got:\n%s", log)
	}
}

// TestBadResolutionWithAppExitsOne documents the exact src/main.rs
// classification: a resolution error with a valid app does NOT match
// "missing <app>"/"usage", so it prints the message without usage and exits
// 1 — and still never touches docker.
func TestBadResolutionWithAppExitsOne(t *testing.T) {
	_, logPath := testutil.MockDocker(t)
	tempXDG(t)
	app := writeFakeApp(t)

	code, _, stderr := runCLICaptured(t, "run", "--resolution", "bad", app)
	if code != 1 {
		t.Errorf("exit=%d, want 1", code)
	}
	if want := "[sandbox] Invalid --resolution: bad (expected WxHxD, depth 8|16|24|32)"; !strings.Contains(stderr, want) {
		t.Errorf("stderr missing %q:\n%s", want, stderr)
	}
	if strings.Contains(stderr, "Usage:") {
		t.Errorf("validation errors are not usage-ish; usage printed:\n%s", stderr)
	}
	if log := readDockerLog(t, logPath); log != "" {
		t.Errorf("docker log should be empty, got:\n%s", log)
	}
}

// TestValidationFailuresSkipDocker is Review Focus #5's remaining cases: a
// nonexistent app, a bad --bind, a bad --name and a reserved --env key all
// fail inside Validate() before EnsureImage, so the mock docker log stays
// empty. Exit codes follow src/main.rs:35 — only messages containing
// "missing <app>" or "usage" exit 2, everything else exits 1, and none of
// these messages are usage-ish (no usage block is printed).
func TestRunMissingImageProfileFailsBeforeDocker(t *testing.T) {
	_, logPath := testutil.MockDocker(t)
	tempXDG(t)
	app := writeFakeApp(t)

	code, _, stderr := runCLICaptured(t, "run", "--image", "nosuch", app)
	if code != 1 {
		t.Errorf("exit=%d, want 1", code)
	}
	if !strings.Contains(stderr, "image profile not found: nosuch") {
		t.Errorf("stderr missing missing-profile error:\n%s", stderr)
	}
	if log := readDockerLog(t, logPath); log != "" {
		t.Errorf("docker log should be empty, got:\n%s", log)
	}
}

func TestValidationFailuresSkipDocker(t *testing.T) {
	_, logPath := testutil.MockDocker(t)
	tempXDG(t)
	app := writeFakeApp(t)

	for _, tc := range []struct {
		name    string
		args    []string
		wantMsg string
	}{
		{"nonexistent app", []string{"run", "/nonexistent"},
			"App not found or not a regular file: /nonexistent"},
		{"bad bind", []string{"run", "--bind", "bad bind", app},
			"Invalid --bind address: bad bind"},
		{"bad name", []string{"run", "--name", "bad name", app},
			"Invalid --name: bad name"},
		{"reserved env key", []string{"run", "--env", "HOME=/tmp", app},
			"Refusing to override internal env var: HOME"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, stdout, stderr := runCLICaptured(t, tc.args...)
			if code != 1 {
				t.Errorf("exit=%d, want 1 (main.rs: only \"missing <app>\"/\"usage\" messages exit 2)", code)
			}
			if stdout != "" {
				t.Errorf("stdout=%q, want empty", stdout)
			}
			if want := "[sandbox] " + tc.wantMsg; !strings.Contains(stderr, want) {
				t.Errorf("stderr missing %q:\n%s", want, stderr)
			}
			if strings.Contains(stderr, "Usage:") {
				t.Errorf("validation errors are not usage-ish; usage printed:\n%s", stderr)
			}
			if log := readDockerLog(t, logPath); log != "" {
				t.Errorf("docker log should be empty, got:\n%s", log)
			}
		})
	}
}

// --- list / logs / open / stop / rm / inspect ---

// TestListFormatsRows pins Rust session::list header and row widths
// (28/20/20/45/20 + CREATED) against a mock ps row.
func TestListFormatsRows(t *testing.T) {
	testutil.MockDocker(t)
	tempXDG(t)
	t.Setenv("MOCK_DOCKER_PS_OUTPUT", "c1\tUp 2 seconds\t/usr/bin/foo\tdev\t3 seconds ago")

	code, stdout, stderr := runCLICaptured(t, "list")
	if code != 0 {
		t.Fatalf("exit=%d, want 0; stderr=%s", code, stderr)
	}
	header := pad("NAME", 28) + " " + pad("STATUS", 20) + " " + pad("APP", 20) + " " +
		pad("URL", 45) + " " + pad("PROFILE", 20) + " CREATED"
	row := pad("c1", 28) + " " + pad("Up 2 seconds", 20) + " " + pad("/usr/bin/foo", 20) + " " +
		pad("-", 45) + " " + pad("dev", 20) + " 3 seconds ago"
	if want := header + "\n" + row + "\n"; stdout != want {
		t.Errorf("stdout=%q\nwant=%q", stdout, want)
	}
}

func TestLogsStreamsToStdout(t *testing.T) {
	testutil.MockDocker(t)
	tempXDG(t)
	t.Setenv("MOCK_DOCKER_LOGS_OUTPUT", "log-line-1")

	code, stdout, stderr := runCLICaptured(t, "logs", "c1")
	if code != 0 {
		t.Fatalf("exit=%d, want 0; stderr=%s", code, stderr)
	}
	if stdout != "log-line-1\n" {
		t.Errorf("stdout=%q, want %q", stdout, "log-line-1\n")
	}
}

func TestOpenPrintsURLThenOpens(t *testing.T) {
	dockerDir, _ := testutil.MockDocker(t)
	noopOpener(t, dockerDir)
	tempXDG(t)

	code, stdout, stderr := runCLICaptured(t, "open", "c1")
	if code != 0 {
		t.Fatalf("exit=%d, want 0; stderr=%s", code, stderr)
	}
	want := "Open: http://127.0.0.1:12345/vnc.html?autoconnect=true&resize=remote&path=websockify\n"
	if stdout != want {
		t.Errorf("stdout=%q, want %q", stdout, want)
	}
}

func TestSessionStopRmInspect(t *testing.T) {
	_, logPath := testutil.MockDocker(t)
	tempXDG(t)

	code, _, stderr := runCLICaptured(t, "stop", "c1")
	if code != 0 {
		t.Errorf("stop exit=%d, want 0; stderr=%s", code, stderr)
	}
	if log := readDockerLog(t, logPath); !strings.Contains(log, "stop -- c1") {
		t.Errorf("log missing `stop -- c1`:\n%s", log)
	}

	code, _, stderr = runCLICaptured(t, "rm", "c1", "--force")
	if code != 0 {
		t.Errorf("rm exit=%d, want 0; stderr=%s", code, stderr)
	}
	if log := readDockerLog(t, logPath); !strings.Contains(log, "rm -f -- c1") {
		t.Errorf("log missing `rm -f -- c1`:\n%s", log)
	}

	code, stdout, stderr := runCLICaptured(t, "inspect", "c1")
	if code != 0 {
		t.Errorf("inspect exit=%d, want 0; stderr=%s", code, stderr)
	}
	if !strings.Contains(stdout, `"Running": true`) {
		t.Errorf("inspect stdout missing running state:\n%s", stdout)
	}
}

// --- doctor ---

func TestDoctorCleanExitZero(t *testing.T) {
	testutil.MockDocker(t)
	tempXDG(t)

	code, _, stderr := runCLICaptured(t, "doctor")
	if code != 0 {
		t.Fatalf("exit=%d, want 0; stderr=%s", code, stderr)
	}
	for _, want := range []string{
		"[sandbox] docker: ok",
		"[sandbox] docker daemon: ok",
		"[sandbox] cache writable: ok",
	} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr missing %q:\n%s", want, stderr)
		}
	}
	if strings.Contains(stderr, "issues found") {
		t.Errorf("clean doctor should not report issues:\n%s", stderr)
	}
}

func TestDoctorIssuesExitOne(t *testing.T) {
	testutil.MockDocker(t)
	tempXDG(t)
	t.Setenv("MOCK_DOCKER_INFO_RC", "1")

	code, _, stderr := runCLICaptured(t, "doctor")
	if code != 1 {
		t.Errorf("exit=%d, want 1", code)
	}
	for _, want := range []string{
		"[sandbox] docker daemon: unreachable",
		"[sandbox] doctor: issues found",
	} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr missing %q:\n%s", want, stderr)
		}
	}
}

// --- config ---

// TestConfigRoundTrip exercises config list/show/rm end-to-end through the
// CLI against a temp XDG_CONFIG_HOME, including redaction and the
// capitalized Rust-style "Config not found" error (carry note 3).
func TestConfigRoundTrip(t *testing.T) {
	_, logPath := testutil.MockDocker(t)
	tempXDG(t)
	store := config.NewStore(state.FromXDG())
	if err := store.Save(&config.NamedConfig{
		Version: 1,
		Name:    "myapp",
		Target:  config.ConfigTarget{Kind: "app", Path: "/bin/true"},
		Options: domain.DefaultRunSpec(),
		Env:     config.ConfigEnv{Vars: map[string]string{"TOKEN": "supersecret"}},
	}); err != nil {
		t.Fatalf("seeding config: %v", err)
	}

	code, stdout, stderr := runCLICaptured(t, "config", "list")
	if code != 0 || stdout != "myapp\n" {
		t.Errorf("list: exit=%d stdout=%q, want 0 and %q; stderr=%s", code, stdout, "myapp\n", stderr)
	}

	code, stdout, _ = runCLICaptured(t, "config", "show", "myapp")
	if code != 0 {
		t.Errorf("show exit=%d, want 0", code)
	}
	if !strings.Contains(stdout, "myapp") || strings.Contains(stdout, "supersecret") || !strings.Contains(stdout, "<redacted>") {
		t.Errorf("show output should contain name and redacted secret:\n%s", stdout)
	}

	code, _, _ = runCLICaptured(t, "config", "rm", "myapp")
	if code != 0 {
		t.Errorf("rm exit=%d, want 0", code)
	}

	code, stdout, _ = runCLICaptured(t, "config", "list")
	if code != 0 || stdout != "" {
		t.Errorf("list after rm: exit=%d stdout=%q, want 0 and empty", code, stdout)
	}

	// Show on a missing config: contextual error stays lowercase in both
	// Rust and Go ("reading config ...").
	code, _, stderr = runCLICaptured(t, "config", "show", "myapp")
	if code != 1 {
		t.Errorf("show-missing exit=%d, want 1", code)
	}
	if !strings.Contains(stderr, "[sandbox] reading config") {
		t.Errorf("stderr should contain lowercase reading-config error:\n%s", stderr)
	}
	if strings.Contains(stderr, "[sandbox] Reading config") {
		t.Errorf("reading-config error must not be capitalized:\n%s", stderr)
	}

	// Rm on a missing config: Rust bails "Config not found: <name>" —
	// the dispatch boundary capitalizes the store's lowercase message.
	code, _, stderr = runCLICaptured(t, "config", "rm", "myapp")
	if code != 1 {
		t.Errorf("rm-missing exit=%d, want 1", code)
	}
	if want := "[sandbox] Config not found: myapp"; !strings.Contains(stderr, want) {
		t.Errorf("stderr missing %q:\n%s", want, stderr)
	}

	if log := readDockerLog(t, logPath); log != "" {
		t.Errorf("config subcommands must not invoke docker, log:\n%s", log)
	}
}

func TestLaunchUnknownConfigExitOne(t *testing.T) {
	_, logPath := testutil.MockDocker(t)
	tempXDG(t)

	code, _, stderr := runCLICaptured(t, "launch", "nope")
	if code != 1 {
		t.Errorf("exit=%d, want 1", code)
	}
	if !strings.Contains(stderr, "[sandbox] reading config") {
		t.Errorf("stderr should contain reading-config error:\n%s", stderr)
	}
	if log := readDockerLog(t, logPath); log != "" {
		t.Errorf("docker log should be empty, got:\n%s", log)
	}
}

// --- desktop ---

func TestDesktopEntryPrint(t *testing.T) {
	tempXDG(t)

	code, stdout, stderr := runCLICaptured(t, "desktop-entry", "--print")
	if code != 0 {
		t.Fatalf("exit=%d, want 0; stderr=%s", code, stderr)
	}
	if !strings.Contains(stdout, "[Desktop Entry]") {
		t.Errorf("stdout missing [Desktop Entry]:\n%s", stdout)
	}
	// Carry note 4: the deferred stdout half — the Exec= line must be wired.
	wantExec := "Exec=" + filepath.Join(os.Getenv("XDG_DATA_HOME"), "app-sandbox", "bin", "app-sandbox-launch") + " %f"
	if !strings.Contains(stdout, wantExec) {
		t.Errorf("stdout missing %q:\n%s", wantExec, stdout)
	}
}

func TestInstallUninstallDesktop(t *testing.T) {
	tempXDG(t)
	launcher := filepath.Join(os.Getenv("XDG_DATA_HOME"), "app-sandbox", "bin", "app-sandbox-launch")
	entry := filepath.Join(os.Getenv("XDG_DATA_HOME"), "applications", "app-sandbox.desktop")

	code, _, stderr := runCLICaptured(t, "install-desktop")
	if code != 0 {
		t.Fatalf("install exit=%d, want 0; stderr=%s", code, stderr)
	}
	if !strings.Contains(stderr, "[sandbox] Installed desktop entry: ") {
		t.Errorf("stderr missing install line:\n%s", stderr)
	}
	if fi, err := os.Stat(launcher); err != nil || fi.Mode()&0o111 == 0 {
		t.Errorf("launcher missing or not executable: %v", err)
	}
	if _, err := os.Stat(entry); err != nil {
		t.Errorf("desktop entry missing: %v", err)
	}

	code, _, stderr = runCLICaptured(t, "uninstall-desktop")
	if code != 0 {
		t.Fatalf("uninstall exit=%d, want 0; stderr=%s", code, stderr)
	}
	if want := "[sandbox] Removed desktop integration\n"; stderr != want {
		t.Errorf("stderr=%q, want %q", stderr, want)
	}
	if _, err := os.Stat(launcher); !os.IsNotExist(err) {
		t.Errorf("launcher should be gone, err=%v", err)
	}
	if _, err := os.Stat(entry); !os.IsNotExist(err) {
		t.Errorf("desktop entry should be gone, err=%v", err)
	}
}

// --- help / version / exit-code classification ---

func TestHelpPrintsUsage(t *testing.T) {
	for _, args := range [][]string{{"--help"}, {"-h"}, {"list", "--help"}} {
		code, stdout, stderr := runCLICaptured(t, args...)
		if code != 0 {
			t.Errorf("%v: exit=%d, want 0", args, code)
		}
		if stdout != "" {
			t.Errorf("%v: stdout=%q, want empty (usage goes to stderr)", args, stdout)
		}
		if stderr != wantUsage {
			t.Errorf("%v: stderr=%q\nwant=%q", args, stderr, wantUsage)
		}
	}
}

func TestVersionFlag(t *testing.T) {
	code, stdout, stderr := runCLICaptured(t, "--version")
	if code != 0 {
		t.Fatalf("exit=%d (expected 0)", code)
	}
	if !strings.Contains(stdout, "app-sandbox") || !strings.Contains(stdout, "commit=") {
		t.Errorf("stdout missing version line: %q", stdout)
	}
	if stderr != "" {
		t.Errorf("stderr should be empty: %q", stderr)
	}
}

// TestParseErrorExitTwoWithoutUsage: parse errors print only the
// [sandbox] message and exit 2 — Rust's parse branch never prints usage.
func TestParseErrorExitTwoWithoutUsage(t *testing.T) {
	code, stdout, stderr := runCLICaptured(t, "logs")
	if code != 2 {
		t.Errorf("exit=%d, want 2", code)
	}
	if stdout != "" {
		t.Errorf("stdout=%q, want empty", stdout)
	}
	if want := "[sandbox] logs requires <name>\n"; stderr != want {
		t.Errorf("stderr=%q, want %q", stderr, want)
	}
}

// TestRuntimeErrorExitOne: a failing docker invocation surfaces as
// [sandbox] <err> on stderr and exit 1 (no usage).
func TestRuntimeErrorExitOne(t *testing.T) {
	testutil.MockDocker(t)
	tempXDG(t)
	t.Setenv("MOCK_DOCKER_VERSION_RC", "1")

	code, _, stderr := runCLICaptured(t, "list")
	if code != 1 {
		t.Errorf("exit=%d, want 1", code)
	}
	if !strings.Contains(stderr, "[sandbox] docker is required") {
		t.Errorf("stderr missing docker error:\n%s", stderr)
	}
	if strings.Contains(stderr, "Usage:") {
		t.Errorf("runtime errors must not print usage:\n%s", stderr)
	}
}

// --- dashboard (no-args / gui) ---

// syncBuffer is a mutex-guarded strings.Builder: runCLI prints to the
// swapped os.Stdout from its own goroutine while the test reads it.
type syncBuffer struct {
	mu sync.Mutex
	b  strings.Builder
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// liveCLI is one runCLI invocation running in its own goroutine with stdout
// and stderr streamed into buffers: the dashboard tests must read the
// printed URL while runCLI is still blocked serving HTTP.
type liveCLI struct {
	done    chan struct{} // closed after runCLI returned and both pipes closed
	code    int
	out     syncBuffer
	errb    syncBuffer
	drained chan struct{} // one token per stream, sent at EOF
	sigCh   chan os.Signal
}

// startCLILive swaps os.Stdout/os.Stderr for pipes, runs runCLI in a
// goroutine and drains both pipes in the background. Cleanup unblocks a
// still-serving dashboard through the injected interrupt, waits for runCLI
// to return, then restores the real streams so later tests print to the
// console again.
func startCLILive(t *testing.T, args ...string) *liveCLI {
	t.Helper()
	or, ow, err := os.Pipe()
	if err != nil {
		t.Fatalf("stdout pipe: %v", err)
	}
	er, ew, err := os.Pipe()
	if err != nil {
		t.Fatalf("stderr pipe: %v", err)
	}
	oldOut, oldErr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = ow, ew

	l := &liveCLI{done: make(chan struct{}), drained: make(chan struct{}, 2)}
	go func() { _, _ = io.Copy(&l.out, or); l.drained <- struct{}{} }()
	go func() { _, _ = io.Copy(&l.errb, er); l.drained <- struct{}{} }()
	go func() {
		code := runCLI(args)
		_ = ow.Close()
		_ = ew.Close()
		l.code = code
		close(l.done)
	}()

	t.Cleanup(func() {
		if l.sigCh != nil {
			select {
			case l.sigCh <- syscall.SIGINT:
			default:
			}
		}
		select {
		case <-l.done:
		case <-time.After(15 * time.Second):
		}
		_ = ow.Close()
		_ = ew.Close()
		os.Stdout, os.Stderr = oldOut, oldErr
	})
	return l
}

// waitExit waits for runCLI to return and both streams to drain, then
// returns its exit code; fails the test on timeout.
func (l *liveCLI) waitExit(t *testing.T, timeout time.Duration) int {
	t.Helper()
	select {
	case <-l.done:
	case <-time.After(timeout):
		t.Fatalf("runCLI did not return within %v", timeout)
	}
	for i := 0; i < 2; i++ {
		select {
		case <-l.drained:
		case <-time.After(timeout):
			t.Fatalf("stdout/stderr drain did not finish within %v", timeout)
		}
	}
	return l.code
}

// waitLine polls the captured stdout for a line starting with prefix and
// returns it with the prefix stripped.
func (l *liveCLI) waitLine(t *testing.T, prefix string) string {
	t.Helper()
	var line string
	waitFor(t, 5*time.Second, "stdout line "+strconv.Quote(prefix), func() bool {
		for _, s := range strings.Split(l.out.String(), "\n") {
			if strings.HasPrefix(s, prefix) {
				line = s
				return true
			}
		}
		return false
	})
	return strings.TrimPrefix(line, prefix)
}

// signal injects SIGINT through the armed interrupt channel.
func (l *liveCLI) signal(t *testing.T) {
	t.Helper()
	select {
	case l.sigCh <- syscall.SIGINT:
	case <-time.After(5 * time.Second):
		t.Fatal("nobody is reading the interrupt channel")
	}
}

// waitFor polls cond every 10ms until it holds, failing the test after
// timeout with what was being awaited.
func waitFor(t *testing.T, timeout time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		if cond() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out after %v waiting for %s", timeout, what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// armInterrupt injects a fresh signal channel through the package-level
// interrupt var so tests can trigger the dashboard's shutdown path without
// signalling the whole test process. Must be called before startCLILive.
func armInterrupt(t *testing.T) chan os.Signal {
	t.Helper()
	ch := make(chan os.Signal, 1)
	old := interrupt
	interrupt = ch
	t.Cleanup(func() { interrupt = old })
	return ch
}

// dashboardEnv prepares what every dashboard lifecycle test needs: the mock
// docker (plus a no-op browser opener), a temp XDG tree, a ready
// readiness endpoint for dashboard-launched runs, and — the spec §7.2
// parity pin — no display server at all. Returns the mock docker log path.
func dashboardEnv(t *testing.T) string {
	t.Helper()
	dockerDir, logPath := testutil.MockDocker(t)
	noopOpener(t, dockerDir)
	tempXDG(t)
	serveReady(t)
	unsetEnv := func(key string) {
		v, ok := os.LookupEnv(key)
		if !ok {
			return
		}
		os.Unsetenv(key)
		t.Cleanup(func() { os.Setenv(key, v) })
	}
	unsetEnv("DISPLAY")
	unsetEnv("WAYLAND_DISPLAY")
	return logPath
}

// startDashboard arms the interrupt, runs runCLI as a dashboard process,
// waits for the printed URL, and proves GET /api/status answers 200
// against the real listener. Returns the live CLI and the base URL.
func startDashboard(t *testing.T, args ...string) (*liveCLI, string) {
	t.Helper()
	ch := armInterrupt(t)
	l := startCLILive(t, args...)
	l.sigCh = ch
	base := l.waitLine(t, "app-sandbox dashboard: ")
	if !strings.HasPrefix(base, "http://") {
		t.Fatalf("dashboard line carried %q, want an http:// URL", base)
	}
	waitFor(t, 5*time.Second, "GET /api/status 200", func() bool {
		resp, err := http.Get(base + "api/status")
		if err != nil {
			return false
		}
		defer resp.Body.Close()
		_, _ = io.Copy(io.Discard, resp.Body)
		return resp.StatusCode == http.StatusOK
	})
	return l, base
}

// postRun launches one dashboard run (shell mode) through POST /api/runs
// against the mock docker and returns its id (spec §7.4's 202 contract).
//
// Keep=true matters for test hygiene, not for the assertions: the run
// goroutine deliberately survives the dashboard's shutdown (spec §7.3),
// and once this test's mock docker leaves PATH its eventual finalize would
// otherwise run `docker rm`, whose cmd.Stdout = os.Stdout read races with
// a later test's stdio swap under -race. With keep, finalize prints to the
// run's io.Discard instead and the goroutine exits without ever touching
// the os.Stdout/os.Stderr package vars.
func postRun(t *testing.T, base string) string {
	t.Helper()
	spec := domain.DefaultRunSpec()
	spec.ShellMode = true
	spec.Keep = true
	body, err := json.Marshal(spec)
	if err != nil {
		t.Fatalf("marshal run spec: %v", err)
	}
	resp, err := http.Post(base+"api/runs", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("POST /api/runs: %v", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read POST /api/runs: %v", err)
	}
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("POST /api/runs: status %d, body %s", resp.StatusCode, raw)
	}
	var out struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || out.ID == "" {
		t.Fatalf("POST /api/runs: bad body %s (err=%v)", raw, err)
	}
	return out.ID
}

// waitRunState polls GET /api/runs/:id until the run reports want.
func waitRunState(t *testing.T, base, id, want string) {
	t.Helper()
	waitFor(t, 10*time.Second, "run "+id+" state "+want, func() bool {
		resp, err := http.Get(base + "api/runs/" + id)
		if err != nil {
			return false
		}
		defer resp.Body.Close()
		raw, err := io.ReadAll(resp.Body)
		if err != nil {
			return false
		}
		return resp.StatusCode == http.StatusOK &&
			strings.Contains(string(raw), `"state":"`+want+`"`)
	})
}

// runCLIDeadline runs runCLI live and fails the test unless it returns
// within timeout — usage errors must return immediately, never serve.
func runCLIDeadline(t *testing.T, timeout time.Duration, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	l := startCLILive(t, args...)
	return l.waitExit(t, timeout), l.out.String(), l.errb.String()
}

// dashboardLifecycle pins the full spec §7.2/§7.3 contract for one set of
// argv: the dashboard starts headless (no DISPLAY), answers /api/status on
// the printed URL, a dashboard-launched run reaches ready against the mock
// docker, and the injected interrupt stops only the HTTP side — exit 0,
// pristine stdout (URL line + still-running line), and a docker log that
// proves a run was started and never rm'd/stopped (spec §7.3
// detach-on-exit; the run goroutine keeps running past process exit).
func dashboardLifecycle(t *testing.T, args ...string) {
	t.Helper()
	logPath := dashboardEnv(t)
	t.Setenv("MOCK_DOCKER_PS_OUTPUT",
		"demo-container\tUp 3 seconds\t/usr/bin/demo\tdefault\t5 seconds ago")
	l, base := startDashboard(t, args...)

	id := postRun(t, base)
	waitRunState(t, base, id, "ready")

	l.signal(t)
	if code := l.waitExit(t, 5*time.Second); code != 0 {
		t.Fatalf("exit=%d, want 0; stderr=%s", code, l.errb.String())
	}

	want := "app-sandbox dashboard: " + base + "\n" +
		"still running: demo-container\n"
	if got := l.out.String(); got != want {
		t.Errorf("stdout=%q\nwant=%q", got, want)
	}
	if s := l.errb.String(); s != "" {
		t.Errorf("stderr=%q, want empty", s)
	}

	log := readDockerLog(t, logPath)
	if !strings.Contains(log, "run -d ") {
		t.Errorf("docker log lacks the launched run:\n%s", log)
	}
	for _, line := range strings.Split(log, "\n") {
		fields := strings.Fields(line)
		if len(fields) > 0 && (fields[0] == "rm" || fields[0] == "stop") {
			t.Errorf("dashboard exit must not cancel runs: docker %q invoked:\n%s",
				fields[0], log)
		}
	}

	// Teardown: the run goroutine was deliberately not cancelled at exit
	// (spec §7.3), so force its failure path now — while this test's mock
	// docker is still on PATH — and wait for it to settle instead of let it
	// poll into a later test's mock log.
	t.Setenv("MOCK_DOCKER_RUNNING", "false")
	waitFor(t, 5*time.Second, "run goroutine to settle", func() bool {
		for _, line := range strings.Split(readDockerLog(t, logPath), "\n") {
			if strings.HasPrefix(line, "wait ") {
				return true
			}
		}
		return false
	})
}

// TestNoArgsStartsDashboard: bare `-web-addr …` (no subcommand) serves the
// dashboard headless; on SIGINT it exits 0 without touching the managed
// container (spec §7.2/§7.3, including the parity change that no display
// server is required).
func TestNoArgsStartsDashboard(t *testing.T) {
	dashboardLifecycle(t, "-web-addr", "127.0.0.1:0")
}

// TestGuiSubcommandSameBehavior: `gui` is the explicit spelling of the
// same dashboard start — identical lifecycle, identical shutdown contract.
func TestGuiSubcommandSameBehavior(t *testing.T) {
	dashboardLifecycle(t, "gui")
}

// TestWebAddrFlagInvalid: a missing value or a non host:port value is a
// usage error (exit 2) naming the flag, with usage printed.
func TestWebAddrFlagInvalid(t *testing.T) {
	for _, args := range [][]string{
		{"-web-addr"},                         // no value at all
		{"-web-addr", "127.0.0.1"},            // no port
		{"-web-addr", "bogus-address", "gui"}, // not host:port
	} {
		code, stdout, stderr := runCLIDeadline(t, 5*time.Second, args...)
		if code != 2 {
			t.Errorf("%v: exit=%d, want 2; stderr=%s", args, code, stderr)
		}
		if !strings.Contains(stderr, "-web-addr") {
			t.Errorf("%v: stderr must name the flag:\n%s", args, stderr)
		}
		if !strings.Contains(stderr, "Usage: app-sandbox") {
			t.Errorf("%v: stderr must print usage:\n%s", args, stderr)
		}
		if stdout != "" {
			t.Errorf("%v: stdout=%q, want empty", args, stdout)
		}
	}
}

// TestWebAddrOnlyInDashboardMode pins spec §7.2's grammar: -web-addr is
// leading-only and valid only in dashboard mode — with any other
// subcommand, or after a subcommand, it is exit 2 naming the conflict;
// the leading `-web-addr … gui` form starts the dashboard.
func TestWebAddrOnlyInDashboardMode(t *testing.T) {
	for _, args := range [][]string{
		{"-web-addr", "127.0.0.1:0", "list"},   // before a subcommand
		{"-web-addr", "127.0.0.1:0", "run"},    // before a subcommand
		{"-web-addr", "127.0.0.1:0", "doctor"}, // before a subcommand
		{"list", "-web-addr", "127.0.0.1:0"},   // after a subcommand
		{"gui", "-web-addr", "127.0.0.1:0"},    // trailing form
	} {
		code, stdout, stderr := runCLIDeadline(t, 5*time.Second, args...)
		if code != 2 {
			t.Errorf("%v: exit=%d, want 2; stderr=%s", args, code, stderr)
		}
		if !strings.Contains(stderr, "-web-addr") {
			t.Errorf("%v: stderr must name the conflict:\n%s", args, stderr)
		}
		if !strings.Contains(stderr, "Usage: app-sandbox") {
			t.Errorf("%v: stderr must print usage:\n%s", args, stderr)
		}
		if stdout != "" {
			t.Errorf("%v: stdout=%q, want empty", args, stdout)
		}
	}

	// Valid form: leading -web-addr with `gui` starts the dashboard. No
	// managed container runs here (mock ps output unset), so shutdown must
	// print the URL line only — no still-running line.
	dashboardEnv(t)
	l, base := startDashboard(t, "-web-addr", "127.0.0.1:0", "gui")
	l.signal(t)
	if code := l.waitExit(t, 5*time.Second); code != 0 {
		t.Fatalf("exit=%d, want 0; stderr=%s", code, l.errb.String())
	}
	if want := "app-sandbox dashboard: " + base + "\n"; l.out.String() != want {
		t.Errorf("stdout=%q, want %q", l.out.String(), want)
	}
	if s := l.errb.String(); s != "" {
		t.Errorf("stderr=%q, want empty", s)
	}
}

func TestDashboardPrefillPathOmitsSecrets(t *testing.T) {
	app := "/tmp/app"
	spec := domain.DefaultRunSpec()
	spec.AppPath = &app
	spec.EnvVars = []string{"SECRET=abc"}
	p, err := dashboardPrefillPath(spec)
	if err != nil {
		t.Fatal(err)
	}
	const prefix = "/launcher?prefill="
	if !strings.HasPrefix(p, prefix) {
		t.Fatalf("path=%q", p)
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(p, prefix))
	if err != nil {
		t.Fatal(err)
	}
	var got domain.RunSpec
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got.AppPath == nil || *got.AppPath != app {
		t.Fatalf("app_path=%v", got.AppPath)
	}
	if len(got.EnvVars) != 0 {
		t.Fatalf("env_vars=%v", got.EnvVars)
	}
}

func TestRunCLIFallthroughAppOpensDashboardPrefill(t *testing.T) {
	logPath := dashboardEnv(t)
	ch := armInterrupt(t)
	l := startCLILive(t, "./apps/simulide", "--", "--flag")
	l.sigCh = ch
	url := l.waitLine(t, "app-sandbox dashboard: ")
	if !strings.Contains(url, "/launcher?prefill=") {
		t.Fatalf("url=%q", url)
	}
	parts := strings.SplitN(url, "?prefill=", 2)
	if len(parts) != 2 {
		t.Fatalf("url=%q", url)
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	var got domain.RunSpec
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got.AppPath == nil || *got.AppPath != "./apps/simulide" {
		t.Fatalf("app_path=%v", got.AppPath)
	}
	if len(got.AppArgs) != 1 || got.AppArgs[0] != "--flag" {
		t.Fatalf("app_args=%v", got.AppArgs)
	}
	if got.EnvVars != nil && len(got.EnvVars) != 0 {
		t.Fatalf("env_vars leaked: %v", got.EnvVars)
	}

	log := readDockerLog(t, logPath)
	if strings.Contains(log, "run -d") {
		t.Fatalf("fallthrough must not run container:\n%s", log)
	}

	base := strings.TrimSuffix(parts[0], "/launcher") + "/"
	waitFor(t, 5*time.Second, "GET /api/status 200", func() bool {
		resp, err := http.Get(base + "api/status")
		if err != nil {
			return false
		}
		defer resp.Body.Close()
		_, _ = io.Copy(io.Discard, resp.Body)
		return resp.StatusCode == http.StatusOK
	})

	l.signal(t)
	if code := l.waitExit(t, 5*time.Second); code != 0 {
		t.Fatalf("exit=%d stderr=%s", code, l.errb.String())
	}
}

func TestRunCLIExplicitRunStillRunsSupervised(t *testing.T) {
	dockerDir, _ := testutil.MockDocker(t)
	noopOpener(t, dockerDir)
	tempXDG(t)
	app := writeFakeApp(t)
	port := serveReady(t)

	code, stdout, stderr := runCLICaptured(t, "run", app)
	if code != 0 {
		t.Fatalf("exit=%d, want 0; stderr=%s", code, stderr)
	}
	wantOpen := "Open: http://127.0.0.1:" + strconv.Itoa(port) + "/vnc.html?autoconnect=true&resize=remote&path=websockify"
	if stdout != wantOpen+"\n" {
		t.Fatalf("stdout=%q", stdout)
	}
	if strings.Contains(stdout, "/launcher?prefill=") {
		t.Fatalf("explicit run must not route to dashboard prefill: %q", stdout)
	}
}

func TestWebAddrBeforeFallthroughAppOpensDashboardPrefill(t *testing.T) {
	_ = dashboardEnv(t)
	ch := armInterrupt(t)
	l := startCLILive(t, "-web-addr", "127.0.0.1:0", "./apps/simulide")
	l.sigCh = ch
	url := l.waitLine(t, "app-sandbox dashboard: ")
	if !strings.Contains(url, "/launcher?prefill=") {
		t.Fatalf("url=%q", url)
	}
	parts := strings.SplitN(url, "?prefill=", 2)
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatal(err)
	}
	var got domain.RunSpec
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got.AppPath == nil || *got.AppPath != "./apps/simulide" {
		t.Fatalf("app_path=%v", got.AppPath)
	}
	l.signal(t)
	if code := l.waitExit(t, 5*time.Second); code != 0 {
		t.Fatalf("exit=%d stderr=%s", code, l.errb.String())
	}
}
