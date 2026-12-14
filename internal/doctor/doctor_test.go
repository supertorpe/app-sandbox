package doctor

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"app-sandbox/internal/docker"
	"app-sandbox/internal/state"
)

// errDaemonDown is the Info failure a stopped daemon produces.
var errDaemonDown = errors.New("docker daemon unreachable: exit status 1")

// ---------------------------------------------------------------------------
// mock adapter
// ---------------------------------------------------------------------------

// mockAdapter is a canned docker.Adapter for doctor: it controls Info and
// ImageExists, the two checks doctor routes through the adapter.
type mockAdapter struct {
	infoErr    error
	infoCalls  int
	images     map[string]bool
	imageCalls []string
}

var _ docker.Adapter = (*mockAdapter)(nil)

func (m *mockAdapter) Info() error {
	m.infoCalls++
	return m.infoErr
}

func (m *mockAdapter) ImageExists(tag string) (bool, error) {
	m.imageCalls = append(m.imageCalls, tag)
	return m.images[tag], nil
}

func (m *mockAdapter) Version() error                                     { return nil }
func (m *mockAdapter) BuildImage(string, string, map[string]string) error { return nil }
func (m *mockAdapter) BuildImageCapture(string, string, map[string]string, int64) (string, error) {
	return "", nil
}
func (m *mockAdapter) BuildImageStream(string, string, map[string]string, io.Writer) error {
	return nil
}
func (m *mockAdapter) ImageEntrypoint(string) (string, error) { return "", nil }
func (m *mockAdapter) TagImage(string, string) error          { return nil }
func (m *mockAdapter) RunDetached([]string) (string, error)   { return "", nil }
func (m *mockAdapter) Port(string, int) (string, error)       { return "", nil }
func (m *mockAdapter) Inspect(string) (string, error)         { return "", nil }
func (m *mockAdapter) Running(string) (bool, error)           { return false, nil }
func (m *mockAdapter) LogsStream(_ context.Context, _ string, _ int, _ bool, _ io.Writer) error {
	return nil
}
func (m *mockAdapter) Stop(string) error                { return nil }
func (m *mockAdapter) Rm(string, bool) error            { return nil }
func (m *mockAdapter) Wait(string) (int, error)         { return 0, nil }
func (m *mockAdapter) PsManaged(string) (string, error) { return "", nil }

// ---------------------------------------------------------------------------
// helpers
// ---------------------------------------------------------------------------

// stubCommands points PATH at a fresh dir holding executable stubs for names
// and only those — command_exists sees exactly this PATH.
func stubCommands(t *testing.T, names ...string) {
	t.Helper()
	dir := t.TempDir()
	for _, n := range names {
		if err := os.WriteFile(filepath.Join(dir, n), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			t.Fatalf("stub %s: %v", n, err)
		}
	}
	t.Setenv("PATH", dir)
}

// kvmLine is the info-only /dev/kvm line for this host.
func kvmLine() string {
	if _, err := os.Stat("/dev/kvm"); err == nil {
		return "[sandbox] kvm: present (info only)"
	}
	return "[sandbox] kvm: not present (info only)"
}

// bothImages reports both suffix tags as present, Rust's default build state.
func bothImages() map[string]bool {
	return map[string]bool{docker.ImageTag(""): true, docker.ImageTag("nono"): true}
}

// joinLines assembles the exact report: every line ends with \n.
func joinLines(lines ...string) string {
	return strings.Join(lines, "\n") + "\n"
}

// captureStderr runs fn with os.Stderr redirected through a pipe and returns
// whatever it printed plus fn's result.
func captureStderr(t *testing.T, fn func() int) (string, int) {
	t.Helper()
	old := os.Stderr
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	os.Stderr = w
	code := fn()
	os.Stderr = old
	if err := w.Close(); err != nil {
		t.Fatalf("closing pipe: %v", err)
	}
	out, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("reading pipe: %v", err)
	}
	_ = r.Close()
	return string(out), code
}

// ---------------------------------------------------------------------------
// Report
// ---------------------------------------------------------------------------

// TestReportAllOk pins the exact line list for a healthy environment.
func TestReportAllOk(t *testing.T) {
	stubCommands(t, "docker", "xdg-open")
	a := &mockAdapter{images: bothImages()}
	paths := state.FromBaseDir(t.TempDir())

	text, ok := Report(a, paths)

	want := joinLines(
		"[sandbox] docker: ok",
		"[sandbox] docker daemon: ok",
		"[sandbox] browser opener: ok",
		"[sandbox] cache writable: ok ("+paths.CacheDir()+")",
		"[sandbox] image: present ("+docker.ImageTag("")+")",
		"[sandbox] image: present ("+docker.ImageTag("nono")+")",
		kvmLine(),
	)
	if text != want {
		t.Errorf("Report text:\n%s\nwant:\n%s", text, want)
	}
	if !ok {
		t.Error("Report ok = false, want true")
	}
	if a.infoCalls != 1 {
		t.Errorf("Info called %d times, want 1", a.infoCalls)
	}
}

// TestReportDockerMissing: no docker binary → missing line, no Info call,
// issues footer.
func TestReportDockerMissing(t *testing.T) {
	stubCommands(t) // PATH with nothing in it
	a := &mockAdapter{images: bothImages()}
	paths := state.FromBaseDir(t.TempDir())

	text, ok := Report(a, paths)

	want := joinLines(
		"[sandbox] docker: missing",
		"[sandbox] browser opener: missing (URL will still be printed)",
		"[sandbox] cache writable: ok ("+paths.CacheDir()+")",
		"[sandbox] image: present ("+docker.ImageTag("")+")",
		"[sandbox] image: present ("+docker.ImageTag("nono")+")",
		kvmLine(),
		"[sandbox] doctor: issues found",
	)
	if text != want {
		t.Errorf("Report text:\n%s\nwant:\n%s", text, want)
	}
	if ok {
		t.Error("Report ok = true, want false")
	}
	if a.infoCalls != 0 {
		t.Errorf("Info called %d times with docker missing, want 0", a.infoCalls)
	}
}

// TestReportDaemonDown: docker present but Info fails → unreachable, issues.
func TestReportDaemonDown(t *testing.T) {
	stubCommands(t, "docker")
	a := &mockAdapter{infoErr: errDaemonDown, images: bothImages()}
	paths := state.FromBaseDir(t.TempDir())

	text, ok := Report(a, paths)

	want := joinLines(
		"[sandbox] docker: ok",
		"[sandbox] docker daemon: unreachable",
		"[sandbox] browser opener: missing (URL will still be printed)",
		"[sandbox] cache writable: ok ("+paths.CacheDir()+")",
		"[sandbox] image: present ("+docker.ImageTag("")+")",
		"[sandbox] image: present ("+docker.ImageTag("nono")+")",
		kvmLine(),
		"[sandbox] doctor: issues found",
	)
	if text != want {
		t.Errorf("Report text:\n%s\nwant:\n%s", text, want)
	}
	if ok {
		t.Error("Report ok = true, want false")
	}
}

// TestReportOpenerMissingOnlyInfo: a missing browser opener is informational —
// it must not flip ok.
func TestReportOpenerMissingOnlyInfo(t *testing.T) {
	stubCommands(t, "docker")
	a := &mockAdapter{images: bothImages()}
	paths := state.FromBaseDir(t.TempDir())

	text, ok := Report(a, paths)

	if !ok {
		t.Error("Report ok = false, want true (opener is info-only)")
	}
	if strings.Contains(text, "issues found") {
		t.Errorf("unexpected issues footer:\n%s", text)
	}
	want := "[sandbox] browser opener: missing (URL will still be printed)\n"
	if !strings.Contains(text, want) {
		t.Errorf("missing line %q in:\n%s", want, text)
	}
}

// TestReportCacheCreateFailed: cache dir cannot be created (base sits under a
// regular file) → failed line + issues.
func TestReportCacheCreateFailed(t *testing.T) {
	stubCommands(t, "docker", "xdg-open")
	a := &mockAdapter{images: bothImages()}
	blocker := filepath.Join(t.TempDir(), "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0o644); err != nil {
		t.Fatalf("writing blocker: %v", err)
	}
	paths := state.FromBaseDir(blocker)

	text, ok := Report(a, paths)

	want := joinLines(
		"[sandbox] docker: ok",
		"[sandbox] docker daemon: ok",
		"[sandbox] browser opener: ok",
		"[sandbox] cache writable: failed ("+paths.CacheDir()+")",
		"[sandbox] image: present ("+docker.ImageTag("")+")",
		"[sandbox] image: present ("+docker.ImageTag("nono")+")",
		kvmLine(),
		"[sandbox] doctor: issues found",
	)
	if text != want {
		t.Errorf("Report text:\n%s\nwant:\n%s", text, want)
	}
	if ok {
		t.Error("Report ok = true, want false")
	}
}

// TestReportCacheWriteFailed: dir exists but the write test fails
// (.write-test is a directory) → failed line + issues.
func TestReportCacheWriteFailed(t *testing.T) {
	stubCommands(t, "docker", "xdg-open")
	a := &mockAdapter{images: bothImages()}
	paths := state.FromBaseDir(t.TempDir())
	if err := os.MkdirAll(filepath.Join(paths.CacheDir(), ".write-test"), 0o755); err != nil {
		t.Fatalf("pre-creating write-test dir: %v", err)
	}

	text, ok := Report(a, paths)

	if ok {
		t.Error("Report ok = true, want false")
	}
	wantLine := "[sandbox] cache writable: failed (" + paths.CacheDir() + ")\n"
	if !strings.Contains(text, wantLine) {
		t.Errorf("missing line %q in:\n%s", wantLine, text)
	}
	if !strings.Contains(text, "[sandbox] doctor: issues found\n") {
		t.Errorf("missing issues footer in:\n%s", text)
	}
}

// TestReportImageAbsentIsInfoOnly pins Rust parity: a missing image prints
// "not present" but does NOT flip ok.
func TestReportImageAbsentIsInfoOnly(t *testing.T) {
	stubCommands(t, "docker", "xdg-open")
	a := &mockAdapter{images: map[string]bool{}}
	paths := state.FromBaseDir(t.TempDir())

	text, ok := Report(a, paths)

	if !ok {
		t.Error("Report ok = false, want true (image absence is info-only in Rust)")
	}
	if strings.Contains(text, "issues found") {
		t.Errorf("unexpected issues footer:\n%s", text)
	}
	for _, tag := range []string{docker.ImageTag(""), docker.ImageTag("nono")} {
		want := "[sandbox] image: not present (" + tag + ")\n"
		if !strings.Contains(text, want) {
			t.Errorf("missing line %q in:\n%s", want, text)
		}
	}
	// Both suffixes are probed, in Rust's order (plain then -nono).
	wantCalls := []string{docker.ImageTag(""), docker.ImageTag("nono")}
	if strings.Join(a.imageCalls, ",") != strings.Join(wantCalls, ",") {
		t.Errorf("ImageExists calls = %v, want %v", a.imageCalls, wantCalls)
	}
}

// ---------------------------------------------------------------------------
// Run
// ---------------------------------------------------------------------------

func TestRunExitCodesAndStderr(t *testing.T) {
	t.Run("clean", func(t *testing.T) {
		stubCommands(t, "docker", "xdg-open")
		a := &mockAdapter{images: bothImages()}
		paths := state.FromBaseDir(t.TempDir())

		out, code := captureStderr(t, func() int { return Run(a, paths) })

		if code != 0 {
			t.Errorf("Run = %d, want 0", code)
		}
		text, _ := Report(a, paths)
		if out != text {
			t.Errorf("stderr:\n%s\nwant report:\n%s", out, text)
		}
		if !strings.Contains(out, "[sandbox] docker: ok\n") {
			t.Errorf("stderr missing report lines:\n%s", out)
		}
	})

	t.Run("issues", func(t *testing.T) {
		stubCommands(t) // nothing on PATH
		a := &mockAdapter{}
		paths := state.FromBaseDir(t.TempDir())

		out, code := captureStderr(t, func() int { return Run(a, paths) })

		if code != 1 {
			t.Errorf("Run = %d, want 1", code)
		}
		if !strings.Contains(out, "[sandbox] doctor: issues found\n") {
			t.Errorf("stderr missing issues footer:\n%s", out)
		}
	})
}
