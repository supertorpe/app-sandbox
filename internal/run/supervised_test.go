package run

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"app-sandbox/internal/docker"
	"app-sandbox/internal/domain"
)

// ---------------------------------------------------------------------------
// fake adapter
// ---------------------------------------------------------------------------

type portResult struct {
	out string
	err error
}

// rmRecord captures one Rm call; auditExisted records whether the audit file
// was already on disk when removal ran (proves audit-before-rm ordering).
type rmRecord struct {
	id           string
	force        bool
	auditExisted bool
}

// fakeAdapter records every Adapter interaction for lifecycle assertions.
// All state sits behind a mutex because control tests drive Supervised from
// a goroutine while the test body reads the log (-race).
type fakeAdapter struct {
	mu           sync.Mutex
	calls        []string
	runArgs      [][]string
	runErr       error
	runEmpty     bool
	portResults  []portResult
	portCalls    int
	runningSeq   []bool
	runningCalls int
	runningErr   error
	waitExit     int
	waitErr      error
	logsTails    []int
	auditPath    string // stat'd inside Rm to prove audit-before-removal
	rms          []rmRecord
}

func (f *fakeAdapter) Version() error                                     { return nil }
func (f *fakeAdapter) Info() error                                        { return nil }
func (f *fakeAdapter) ImageExists(string) (bool, error)                   { return false, nil }
func (f *fakeAdapter) BuildImage(string, string, map[string]string) error { return nil }
func (f *fakeAdapter) BuildImageCapture(string, string, map[string]string, int64) (string, error) {
	return "", nil
}
func (f *fakeAdapter) BuildImageStream(string, string, map[string]string, io.Writer) error {
	return nil
}
func (f *fakeAdapter) ImageEntrypoint(string) (string, error) { return "", nil }
func (f *fakeAdapter) TagImage(string, string) error          { return nil }
func (f *fakeAdapter) Inspect(string) (string, error)         { return "", nil }
func (f *fakeAdapter) PsManaged(string) (string, error)       { return "", nil }

func (f *fakeAdapter) RunDetached(args []string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "run")
	f.runArgs = append(f.runArgs, append([]string(nil), args...))
	if f.runErr != nil {
		return "", f.runErr
	}
	if f.runEmpty {
		return "", nil
	}
	return fmt.Sprintf("cid%d", len(f.runArgs)), nil
}

func (f *fakeAdapter) Port(id string, containerPort int) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "port")
	f.portCalls++
	if len(f.portResults) == 0 {
		return "127.0.0.1:32770", nil
	}
	i := f.portCalls - 1
	if i >= len(f.portResults) {
		i = len(f.portResults) - 1
	}
	return f.portResults[i].out, f.portResults[i].err
}

func (f *fakeAdapter) Running(id string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "running")
	if f.runningErr != nil {
		return false, f.runningErr
	}
	if len(f.runningSeq) == 0 {
		return true, nil
	}
	f.runningCalls++
	i := f.runningCalls - 1
	if i >= len(f.runningSeq) {
		i = len(f.runningSeq) - 1
	}
	return f.runningSeq[i], nil
}

func (f *fakeAdapter) LogsStream(ctx context.Context, id string, tail int, follow bool, w io.Writer) error {
	f.mu.Lock()
	f.calls = append(f.calls, "logs")
	f.logsTails = append(f.logsTails, tail)
	f.mu.Unlock()
	_, err := io.WriteString(w, "fake-container-log\n")
	return err
}

func (f *fakeAdapter) Stop(id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "stop")
	return nil
}

func (f *fakeAdapter) Rm(id string, force bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "rm")
	rec := rmRecord{id: id, force: force}
	if f.auditPath != "" {
		_, err := os.Stat(f.auditPath)
		rec.auditExisted = err == nil
	}
	f.rms = append(f.rms, rec)
	return nil
}

func (f *fakeAdapter) Wait(id string) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "wait")
	return f.waitExit, f.waitErr
}

func (f *fakeAdapter) snapshot() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

func (f *fakeAdapter) hasCall(call string) bool {
	for _, c := range f.snapshot() {
		if c == call {
			return true
		}
	}
	return false
}

func (f *fakeAdapter) callIndex(call string) int {
	for i, c := range f.snapshot() {
		if c == call {
			return i
		}
	}
	return -1
}

func (f *fakeAdapter) argsAt(run int) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if run < len(f.runArgs) {
		return f.runArgs[run]
	}
	return nil
}

// The fake must satisfy the interface Supervised consumes.
var _ docker.Adapter = (*fakeAdapter)(nil)

func assertCallOrder(t *testing.T, f *fakeAdapter, first, second string) {
	t.Helper()
	i, j := f.callIndex(first), f.callIndex(second)
	if i < 0 || j < 0 {
		t.Fatalf("missing call %q or %q in %v", first, second, f.snapshot())
	}
	if i >= j {
		t.Errorf("expected %q before %q, calls: %v", first, second, f.snapshot())
	}
}

// ---------------------------------------------------------------------------
// helpers
// ---------------------------------------------------------------------------

func testSpec(mutate func(*domain.RunSpec)) *domain.ValidatedRunSpec {
	s := domain.DefaultRunSpec()
	s.ShellMode = true // a valid spec without needing an app fixture
	// Preserve legacy test baseline; lifecycle tests opt in explicitly.
	s.KeepOnFailure = false
	s.Audit = false
	if mutate != nil {
		mutate(&s)
	}
	return &domain.ValidatedRunSpec{Spec: s}
}

// newServer starts an httptest server answering with status and returns its
// port (the bind address is always 127.0.0.1).
func newServer(t *testing.T, status int) int {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
	}))
	t.Cleanup(ts.Close)
	return ts.Listener.Addr().(*net.TCPAddr).Port
}

func unsetEnv(t *testing.T, key string) {
	t.Helper()
	old, had := os.LookupEnv(key)
	if err := os.Unsetenv(key); err != nil {
		t.Fatalf("unset %s: %v", key, err)
	}
	t.Cleanup(func() {
		if had {
			_ = os.Setenv(key, old)
		}
	})
}

func argValue(args []string, flag string) string {
	for i, a := range args {
		if a == flag && i+1 < len(args) {
			return args[i+1]
		}
	}
	return ""
}

func wantUID() int {
	if u := os.Getuid(); u >= 0 {
		return u
	}
	return 1000
}

func wantGID() int {
	if g := os.Getgid(); g >= 0 {
		return g
	}
	return 1000
}

func readAudit(t *testing.T, path string) (AuditRecord, string) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read audit file %s: %v", path, err)
	}
	var rec AuditRecord
	if err := json.Unmarshal(raw, &rec); err != nil {
		t.Fatalf("unmarshal audit file: %v\n%s", err, raw)
	}
	return rec, string(raw)
}

// ---------------------------------------------------------------------------
// TestLifecycleMatrix
// ---------------------------------------------------------------------------

func TestLifecycleMatrix(t *testing.T) {
	const (
		modeExit    = "exit"
		modeDeath   = "death"
		modeTimeout = "timeout"
	)

	cases := []struct {
		name          string
		mode          string
		keep          bool
		keepOnFailure bool
		audit         bool
		auditReport   bool
		stateDirNil   bool
		waitExit      int
		wantRm        bool
		wantExit      int
		wantAudit     bool
		wantStop      bool
	}{
		// Normal completion: exit code from docker wait.
		{name: "exit0_plain", mode: modeExit, waitExit: 0, wantRm: true, wantExit: 0},
		{name: "exit0_keep", mode: modeExit, keep: true, waitExit: 0, wantRm: false, wantExit: 0},
		{name: "exit1_plain", mode: modeExit, waitExit: 1, wantRm: true, wantExit: 1},
		{name: "exit1_keep_on_failure", mode: modeExit, keepOnFailure: true, waitExit: 1, wantRm: false, wantExit: 1},
		{name: "exit1_keep", mode: modeExit, keep: true, waitExit: 1, wantRm: false, wantExit: 1},
		// Audit axis: file written (before rm when rm happens) only when set.
		{name: "exit0_audit", mode: modeExit, audit: true, waitExit: 0, wantRm: true, wantExit: 0, wantAudit: true},
		{name: "exit0_keep_audit", mode: modeExit, keep: true, audit: true, waitExit: 0, wantRm: false, wantExit: 0, wantAudit: true},
		{name: "exit1_kof_audit", mode: modeExit, keepOnFailure: true, audit: true, waitExit: 1, wantRm: false, wantExit: 1, wantAudit: true},
		{name: "exit0_audit_report", mode: modeExit, audit: true, auditReport: true, waitExit: 0, wantRm: true, wantExit: 0, wantAudit: true},
		{name: "exit0_no_audit_file", mode: modeExit, waitExit: 0, wantRm: true, wantExit: 0, wantAudit: false},
		{name: "exit0_audit_state_dir_nil", mode: modeExit, audit: true, stateDirNil: true, waitExit: 0, wantRm: true, wantExit: 0, wantAudit: false},
		// Pre-ready death: logs tail 200, wait, finalize; never stop.
		{name: "death_plain", mode: modeDeath, waitExit: 137, wantRm: true, wantExit: 137},
		{name: "death_keep", mode: modeDeath, keep: true, waitExit: 137, wantRm: false, wantExit: 137},
		{name: "death_audit", mode: modeDeath, audit: true, waitExit: 137, wantRm: true, wantExit: 137, wantAudit: true},
		// Readiness timeout: logs, stop, exit 1, finalize; never wait.
		{name: "timeout_plain", mode: modeTimeout, wantRm: true, wantExit: 1, wantStop: true},
		{name: "timeout_keep_on_failure", mode: modeTimeout, keepOnFailure: true, wantRm: false, wantExit: 1, wantStop: true},
		{name: "timeout_audit", mode: modeTimeout, audit: true, wantRm: true, wantExit: 1, wantStop: true, wantAudit: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Short readiness knobs keep any accidental timeout path fast;
			// the timeout cases deliberately run against it.
			t.Setenv("SANDBOX_READINESS_TIMEOUT", "10")
			t.Setenv("SANDBOX_READINESS_INTERVAL", "0.05")
			if tc.mode == modeTimeout {
				t.Setenv("SANDBOX_READINESS_TIMEOUT", "0.3")
			}

			fake := &fakeAdapter{waitExit: tc.waitExit}
			serverPort := 59000
			switch tc.mode {
			case modeExit:
				serverPort = newServer(t, http.StatusOK)
			case modeDeath:
				fake.runningSeq = []bool{false} // died before readiness
			case modeTimeout:
				serverPort = newServer(t, http.StatusServiceUnavailable) // never ready
			}

			name := "t7case"
			stateDir := t.TempDir()
			reportPath := filepath.Join(t.TempDir(), "reports", "custom.json")
			spec := testSpec(func(s *domain.RunSpec) {
				s.Name = &name
				s.Bind = "127.0.0.1"
				port := serverPort
				s.Port = &port
				s.Keep = tc.keep
				s.KeepOnFailure = tc.keepOnFailure
				s.Audit = tc.audit
				if tc.auditReport {
					s.AuditReport = &reportPath
				}
			})

			auditPath := reportPath
			if !tc.auditReport {
				auditPath = filepath.Join(stateDir, "audit", name+".json")
			}
			if tc.audit {
				fake.auditPath = auditPath // order probe for rm
			}

			var stderr bytes.Buffer
			opts := Options{
				Adapter: fake,
				Spec:    spec,
				Image:   "app-sandbox:test",
				Stdout:  io.Discard, // ready cases print Open: — keep -v output pristine
				Stderr:  &stderr,
			}
			if !tc.stateDirNil {
				opts.StateDir = &stateDir
			}

			out, err := Supervised(context.Background(), opts)
			if err != nil {
				t.Fatalf("Supervised: %v (calls: %v)", err, fake.snapshot())
			}
			if out.ExitCode != tc.wantExit {
				t.Errorf("ExitCode = %d, want %d", out.ExitCode, tc.wantExit)
			}
			if out.Detached {
				t.Error("Detached = true, want false")
			}
			if out.ContainerName != name {
				t.Errorf("ContainerName = %q, want %q", out.ContainerName, name)
			}
			if out.ContainerID != "cid1" {
				t.Errorf("ContainerID = %q, want cid1", out.ContainerID)
			}

			// keep = Keep || (exit != 0 && KeepOnFailure) → preserved line, no rm.
			wantKeep := tc.keep || (tc.wantExit != 0 && tc.keepOnFailure)
			if wantKeep {
				if !strings.Contains(stderr.String(), "[sandbox] Preserved container: cid1") {
					t.Errorf("missing preserved line in stderr: %q", stderr.String())
				}
			}
			if tc.wantRm {
				if len(fake.rms) != 1 {
					t.Fatalf("Rm calls = %d, want 1 (calls: %v)", len(fake.rms), fake.snapshot())
				}
				if !fake.rms[0].force {
					t.Error("Rm must be force=true")
				}
				if tc.wantAudit && !fake.rms[0].auditExisted {
					t.Error("audit file must be written before removal")
				}
			} else if len(fake.rms) != 0 {
				t.Errorf("Rm called %d times, want 0 (calls: %v)", len(fake.rms), fake.snapshot())
			}

			// Audit file presence/absence (Audit=false → NO file).
			if tc.wantAudit {
				rec, raw := readAudit(t, auditPath)
				if !strings.Contains(raw, `"schemaVersion": 1`) {
					t.Errorf("audit JSON missing schemaVersion:1:\n%s", raw)
				}
				if rec.SchemaVersion != 1 || rec.ContainerName != name || rec.Image != "app-sandbox:test" || rec.ExitCode != tc.wantExit {
					t.Errorf("audit record = %+v", rec)
				}
				if !strings.Contains(raw, "app-sandbox.managed=1") {
					t.Errorf("audit record missing managed label:\n%s", raw)
				}
			} else {
				// Negative case: nothing may land under StateDir/audit/.
				if _, err := os.Stat(filepath.Join(stateDir, "audit")); !os.IsNotExist(err) {
					t.Errorf("unexpected audit dir/file under StateDir/audit (err=%v)", err)
				}
				if tc.auditReport {
					if _, err := os.Stat(reportPath); !os.IsNotExist(err) {
						t.Errorf("audit report written despite Audit=false (err=%v)", err)
					}
				}
			}
			// AuditReport wins; the default state path stays untouched.
			if tc.auditReport && tc.wantAudit {
				if _, err := os.Stat(filepath.Join(stateDir, "audit")); !os.IsNotExist(err) {
					t.Errorf("default audit path written despite AuditReport (err=%v)", err)
				}
			}

			// Mode-specific call shapes and ordering. rm-order checks only
			// apply when removal is expected (keep cases never rm).
			switch tc.mode {
			case modeExit:
				if !fake.hasCall("wait") {
					t.Errorf("exit mode must block in Wait (calls: %v)", fake.snapshot())
				}
				if tc.wantRm {
					assertCallOrder(t, fake, "wait", "rm")
				}
			case modeDeath:
				if !fake.hasCall("logs") {
					t.Errorf("death path must dump logs (calls: %v)", fake.snapshot())
				}
				if len(fake.logsTails) == 0 || fake.logsTails[0] != 200 {
					t.Errorf("logs tail = %v, want 200", fake.logsTails)
				}
				if !strings.Contains(stderr.String(), "Container exited before readiness") {
					t.Errorf("missing exited-before-readiness line: %q", stderr.String())
				}
				if !strings.Contains(stderr.String(), "fake-container-log") {
					t.Errorf("logs not written to Stderr: %q", stderr.String())
				}
				if fake.hasCall("stop") {
					t.Errorf("death path must not stop (calls: %v)", fake.snapshot())
				}
				assertCallOrder(t, fake, "logs", "wait")
				if tc.wantRm {
					assertCallOrder(t, fake, "wait", "rm")
				}
			case modeTimeout:
				if !fake.hasCall("stop") {
					t.Errorf("timeout path must stop (calls: %v)", fake.snapshot())
				}
				if fake.hasCall("wait") {
					t.Errorf("timeout path must not wait (calls: %v)", fake.snapshot())
				}
				if !strings.Contains(stderr.String(), "Timed out waiting for noVNC") {
					t.Errorf("missing timeout line: %q", stderr.String())
				}
				assertCallOrder(t, fake, "logs", "stop")
				if tc.wantRm {
					assertCallOrder(t, fake, "stop", "rm")
				}
			}
		})
	}
}

// ---------------------------------------------------------------------------
// TestStopControl
// ---------------------------------------------------------------------------

func TestStopControl(t *testing.T) {
	t.Run("before_ready", func(t *testing.T) {
		t.Setenv("SANDBOX_READINESS_TIMEOUT", "10")
		ctrl := make(chan ControlEvent, 1)
		ctrl <- ControlStop
		fake := &fakeAdapter{waitExit: 3}
		port := 8080 // never probed: control is checked first
		spec := testSpec(func(s *domain.RunSpec) {
			name := "t7stop"
			s.Name = &name
			s.Bind = "127.0.0.1"
			s.Port = &port
		})
		var stderr bytes.Buffer
		out, err := Supervised(context.Background(), Options{
			Adapter: fake, Spec: spec, Image: "img", Control: ctrl, Stderr: &stderr,
		})
		if err != nil {
			t.Fatalf("Supervised: %v", err)
		}
		if out.ExitCode != 3 || out.Detached {
			t.Errorf("outcome = %+v, want exit 3 not detached", out)
		}
		if !fake.hasCall("stop") || !fake.hasCall("wait") {
			t.Errorf("stop path must stop then wait (calls: %v)", fake.snapshot())
		}
		if len(fake.rms) != 1 {
			t.Errorf("finalize must rm (calls: %v)", fake.snapshot())
		}
		// Rust checks control before container_running (run.rs:345 vs 370).
		if fake.hasCall("running") {
			t.Errorf("control handled before running check (calls: %v)", fake.snapshot())
		}
	})

	t.Run("after_ready", func(t *testing.T) {
		t.Setenv("SANDBOX_READINESS_TIMEOUT", "10")
		t.Setenv("SANDBOX_READINESS_INTERVAL", "0.05")
		port := newServer(t, http.StatusOK)
		ctrl := make(chan ControlEvent) // unbuffered: sent once ready
		urlCh := make(chan string, 1)
		opened := make(chan string, 1)
		fake := &fakeAdapter{waitExit: 5}
		spec := testSpec(func(s *domain.RunSpec) {
			name := "t7stop2"
			s.Name = &name
			s.Bind = "127.0.0.1"
			s.Port = &port
		})
		var stderr bytes.Buffer
		type result struct {
			out *Outcome
			err error
		}
		done := make(chan result, 1)
		go func() {
			out, err := Supervised(context.Background(), Options{
				Adapter: fake, Spec: spec, Image: "img",
				Control: ctrl, URL: urlCh, OpenBrowser: func(u string) { opened <- u },
				Stdout: io.Discard, Stderr: &stderr,
			})
			done <- result{out, err}
		}()

		select {
		case u := <-urlCh:
			want := fmt.Sprintf("http://127.0.0.1:%d/", port)
			if !strings.HasPrefix(u, want) {
				t.Errorf("URL = %q, want prefix %q", u, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for ready URL")
		}
		ctrl <- ControlStop

		var res result
		select {
		case res = <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for Supervised after stop")
		}
		if res.err != nil {
			t.Fatalf("Supervised: %v", res.err)
		}
		if res.out.ExitCode != 5 || res.out.Detached {
			t.Errorf("outcome = %+v, want exit 5 not detached", res.out)
		}
		if !fake.hasCall("stop") || len(fake.rms) != 1 {
			t.Errorf("post-ready stop must stop+finalize (calls: %v)", fake.snapshot())
		}
		// Control mode must never auto-open the browser (run.rs:389).
		if len(opened) != 0 {
			t.Errorf("OpenBrowser invoked in control mode: %v", opened)
		}
	})
}

// ---------------------------------------------------------------------------
// TestDetachControl
// ---------------------------------------------------------------------------

// assertDetached pins detach semantics: container left running — no stop, no
// rm, no audit — and the outcome identifies the container.
func assertDetached(t *testing.T, out *Outcome, fake *fakeAdapter, stateDir, name string) {
	t.Helper()
	if !out.Detached || out.ExitCode != 0 {
		t.Errorf("outcome = %+v, want detached exit 0", out)
	}
	if out.ContainerID == "" || out.ContainerName != name {
		t.Errorf("outcome identity = %+v", out)
	}
	if fake.hasCall("stop") || fake.hasCall("rm") {
		t.Errorf("detach must not stop/rm (calls: %v)", fake.snapshot())
	}
	if _, err := os.Stat(filepath.Join(stateDir, "audit")); !os.IsNotExist(err) {
		t.Errorf("detach must not write audit (err=%v)", err)
	}
}

func TestDetachControl(t *testing.T) {
	detachCase := func(t *testing.T, beforeReady bool) {
		t.Setenv("SANDBOX_READINESS_TIMEOUT", "10")
		t.Setenv("SANDBOX_READINESS_INTERVAL", "0.05")
		fake := &fakeAdapter{}
		stateDir := t.TempDir()
		name := "t7detach"
		spec := testSpec(func(s *domain.RunSpec) {
			s.Name = &name
			s.Bind = "127.0.0.1"
			s.Audit = true // detach must skip finalize entirely: no audit
		})
		var stderr bytes.Buffer
		opts := Options{
			Adapter: fake, Spec: spec, Image: "img",
			StateDir: &stateDir, Stdout: io.Discard, Stderr: &stderr,
		}

		if beforeReady {
			// Pre-readiness detach: pre-loaded event, no server needed.
			ctrl := make(chan ControlEvent, 1)
			ctrl <- ControlDetach
			opts.Control = ctrl
			port := 8080
			spec.Spec.Port = &port
			out, err := Supervised(context.Background(), opts)
			if err != nil {
				t.Fatalf("Supervised: %v", err)
			}
			assertDetached(t, out, fake, stateDir, name)
			return
		}

		// Post-readiness detach: drive via goroutine once the URL lands.
		port := newServer(t, http.StatusOK)
		spec.Spec.Port = &port
		ctrl := make(chan ControlEvent)
		urlCh := make(chan string, 1)
		opts.Control = ctrl
		opts.URL = urlCh
		opts.OpenBrowser = func(string) { t.Error("OpenBrowser invoked in control mode") }
		type result struct {
			out *Outcome
			err error
		}
		done := make(chan result, 1)
		go func() {
			out, err := Supervised(context.Background(), opts)
			done <- result{out, err}
		}()
		select {
		case <-urlCh:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for ready URL")
		}
		ctrl <- ControlDetach
		var res result
		select {
		case res = <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for Supervised after detach")
		}
		if res.err != nil {
			t.Fatalf("Supervised: %v", res.err)
		}
		assertDetached(t, res.out, fake, stateDir, name)
	}

	t.Run("before_ready", func(t *testing.T) { detachCase(t, true) })
	t.Run("after_ready", func(t *testing.T) { detachCase(t, false) })
}

// ---------------------------------------------------------------------------
// TestReadinessSuccess
// ---------------------------------------------------------------------------

func TestReadinessSuccess(t *testing.T) {
	t.Setenv("SANDBOX_READINESS_TIMEOUT", "10")
	t.Setenv("SANDBOX_READINESS_INTERVAL", "0.05")
	port := newServer(t, http.StatusOK)

	fake := &fakeAdapter{waitExit: 0}
	spec := testSpec(func(s *domain.RunSpec) {
		// Name left nil → generated app-sandbox-<pid>-<unixmilli>.
		s.Bind = "127.0.0.1"
		s.Port = &port
	})
	urlCh := make(chan string, 1)
	var opened []string
	var stdout bytes.Buffer
	var stderr bytes.Buffer

	out, err := Supervised(context.Background(), Options{
		Adapter: fake, Spec: spec, Image: "app-sandbox:test",
		URL: urlCh, OpenBrowser: func(u string) { opened = append(opened, u) },
		Stdout: &stdout, Stderr: &stderr,
	})
	if err != nil {
		t.Fatalf("Supervised: %v", err)
	}
	if out.ExitCode != 0 || out.Detached {
		t.Errorf("outcome = %+v, want exit 0", out)
	}

	wantURL := fmt.Sprintf("http://127.0.0.1:%d/vnc.html?autoconnect=true&resize=remote&path=websockify", port)
	select {
	case u := <-urlCh:
		if u != wantURL {
			t.Errorf("URL = %q, want %q", u, wantURL)
		}
	default:
		t.Error("no URL delivered on URL chan")
	}
	if len(opened) != 1 || opened[0] != wantURL {
		t.Errorf("OpenBrowser calls = %v, want [%q]", opened, wantURL)
	}

	if got := stderr.String(); !strings.Contains(got, "[sandbox] Waiting for noVNC at http://127.0.0.1:"+strconv.Itoa(port)+"/") {
		t.Errorf("missing waiting line: %q", got)
	}
	// Rust run.rs:385 println! — Open: goes to stdout, never stderr.
	if got := stdout.String(); !strings.Contains(got, "Open: "+wantURL) {
		t.Errorf("missing Open line on stdout: %q", got)
	}
	if got := stderr.String(); strings.Contains(got, "Open:") {
		t.Errorf("Open: line must not go to stderr: %q", got)
	}

	// Generated name format (app-sandbox-<pid>-<unixmilli>).
	if matched := regexp.MustCompile(`^app-sandbox-\d+-\d+$`).MatchString(out.ContainerName); !matched {
		t.Errorf("ContainerName = %q, want app-sandbox-<pid>-<unixmilli>", out.ContainerName)
	}
	if out.ContainerID != "cid1" {
		t.Errorf("ContainerID = %q, want cid1", out.ContainerID)
	}

	// uid/gid come from os.Getuid/os.Getgid with the Rust 1000 fallback.
	args := fake.argsAt(0)
	if v := argValue(args, "--user"); v != fmt.Sprintf("%d:%d", wantUID(), wantGID()) {
		t.Errorf("--user = %q, want %d:%d", v, wantUID(), wantGID())
	}
	if v := argValue(args, "--name"); v != out.ContainerName {
		t.Errorf("--name = %q, want %q", v, out.ContainerName)
	}
}

// ---------------------------------------------------------------------------
// TestStateFileURLParity
// ---------------------------------------------------------------------------

// TestStateFileURLParity pins MUST-FIX (g), the GO-SIDE URL parity with
// session.readContainerURL: readiness success with a StateDir writes
// <StateDir>/containers/<name>.state as a single "URL=<novnc_url>" line —
// the first source `list`'s URL column reads (state file → label → "-") —
// and with a nil StateDir nothing is written anywhere (no hidden XDG
// write). The legacy Bash shim (write_container_state) wrote this file;
// the Rust GUI never did, so under Go the column showed "-".
func TestStateFileURLParity(t *testing.T) {
	t.Setenv("SANDBOX_READINESS_TIMEOUT", "10")
	t.Setenv("SANDBOX_READINESS_INTERVAL", "0.05")
	port := newServer(t, http.StatusOK)
	wantURL := fmt.Sprintf("http://127.0.0.1:%d/vnc.html?autoconnect=true&resize=remote&path=websockify", port)

	specWithPort := func() *domain.ValidatedRunSpec {
		return testSpec(func(s *domain.RunSpec) {
			name := "statefile-box"
			s.Name = &name
			s.Bind = "127.0.0.1"
			s.Port = &port
		})
	}

	t.Run("StateDir set writes the URL= line", func(t *testing.T) {
		stateDir := t.TempDir()
		fake := &fakeAdapter{waitExit: 0}
		out, err := Supervised(context.Background(), Options{
			Adapter: fake, Spec: specWithPort(), Image: "app-sandbox:test",
			StateDir: &stateDir, Stdout: io.Discard, Stderr: io.Discard,
		})
		if err != nil {
			t.Fatalf("Supervised: %v", err)
		}
		path := filepath.Join(stateDir, "containers", out.ContainerName+".state")
		data, rerr := os.ReadFile(path)
		if rerr != nil {
			t.Fatalf("state file missing: %v", rerr)
		}
		if want := "URL=" + wantURL + "\n"; string(data) != want {
			t.Errorf("state file = %q, want %q", string(data), want)
		}
	})

	t.Run("nil StateDir writes no state file", func(t *testing.T) {
		xdg := t.TempDir()
		t.Setenv("XDG_STATE_HOME", xdg)
		fake := &fakeAdapter{waitExit: 0}
		if _, err := Supervised(context.Background(), Options{
			Adapter: fake, Spec: specWithPort(), Image: "app-sandbox:test",
			Stdout: io.Discard, Stderr: io.Discard,
		}); err != nil {
			t.Fatalf("Supervised: %v", err)
		}
		var found []string
		_ = filepath.Walk(xdg, func(p string, info os.FileInfo, err error) error {
			if err == nil && !info.IsDir() && strings.HasSuffix(p, ".state") {
				found = append(found, p)
			}
			return nil
		})
		if len(found) != 0 {
			t.Errorf("state files written despite nil StateDir: %v", found)
		}
	})
}

// ---------------------------------------------------------------------------
// TestReadinessTimeout
// ---------------------------------------------------------------------------

func TestReadinessTimeout(t *testing.T) {
	t.Setenv("SANDBOX_READINESS_TIMEOUT", "0.3")
	t.Setenv("SANDBOX_READINESS_INTERVAL", "0.05")
	port := newServer(t, http.StatusServiceUnavailable) // never ready

	fake := &fakeAdapter{}
	name := "t7timeout"
	spec := testSpec(func(s *domain.RunSpec) {
		s.Name = &name
		s.Bind = "127.0.0.1"
		s.Port = &port
	})
	var stderr bytes.Buffer
	out, err := Supervised(context.Background(), Options{
		Adapter: fake, Spec: spec, Image: "img", Stderr: &stderr,
	})
	if err != nil {
		t.Fatalf("Supervised: %v", err)
	}
	if out.ExitCode != 1 {
		t.Errorf("ExitCode = %d, want 1", out.ExitCode)
	}
	if !fake.hasCall("stop") {
		t.Errorf("timeout must stop the container (calls: %v)", fake.snapshot())
	}
	if !fake.hasCall("logs") || fake.logsTails[0] != 200 {
		t.Errorf("timeout must dump logs tail 200 (tails: %v)", fake.logsTails)
	}
	if len(fake.rms) != 1 {
		t.Errorf("timeout finalize must rm (calls: %v)", fake.snapshot())
	}
	if !strings.Contains(stderr.String(), "Timed out waiting for noVNC") {
		t.Errorf("missing timeout line: %q", stderr.String())
	}
	if !strings.Contains(stderr.String(), "fake-container-log") {
		t.Errorf("logs not written to Stderr: %q", stderr.String())
	}
}

// ---------------------------------------------------------------------------
// TestAuditRedaction
// ---------------------------------------------------------------------------

func TestAuditRedaction(t *testing.T) {
	t.Setenv("SANDBOX_READINESS_TIMEOUT", "10")
	t.Setenv("SANDBOX_READINESS_INTERVAL", "0.05")
	port := newServer(t, http.StatusOK)

	fake := &fakeAdapter{}
	stateDir := t.TempDir()
	spec := testSpec(func(s *domain.RunSpec) {
		s.Bind = "127.0.0.1"
		s.Port = &port
		s.Audit = true
		s.EnvVars = []string{"SECRET=hunter2", "TOKEN=s3cr3t", "NOEQ"}
	})
	var stderr bytes.Buffer
	out, err := Supervised(context.Background(), Options{
		Adapter: fake, Spec: spec, Image: "app-sandbox:test",
		StateDir: &stateDir, Stdout: io.Discard, Stderr: &stderr,
	})
	if err != nil {
		t.Fatalf("Supervised: %v", err)
	}

	path := filepath.Join(stateDir, "audit", out.ContainerName+".json")
	rec, raw := readAudit(t, path)
	if strings.Contains(raw, "hunter2") {
		t.Errorf("audit leaks SECRET value:\n%s", raw)
	}
	if strings.Contains(raw, "s3cr3t") {
		t.Errorf("audit leaks TOKEN value:\n%s", raw)
	}
	if !strings.Contains(raw, "SECRET") || !strings.Contains(raw, "TOKEN") {
		t.Errorf("audit missing env keys:\n%s", raw)
	}
	wantKeys := []string{"SECRET", "TOKEN"} // "NOEQ" has no '=' → dropped (Rust filter_map)
	if len(rec.EnvKeys) != len(wantKeys) {
		t.Fatalf("EnvKeys = %v, want %v", rec.EnvKeys, wantKeys)
	}
	for i, k := range wantKeys {
		if rec.EnvKeys[i] != k {
			t.Errorf("EnvKeys = %v, want %v", rec.EnvKeys, wantKeys)
		}
	}
	if rec.SchemaVersion != 1 {
		t.Errorf("SchemaVersion = %d, want 1", rec.SchemaVersion)
	}
	if len(rec.Labels) != 1 || rec.Labels[0] != "app-sandbox.managed=1" {
		t.Errorf("Labels = %v, want [app-sandbox.managed=1]", rec.Labels)
	}
	if rec.Image != "app-sandbox:test" || rec.ExitCode != 0 {
		t.Errorf("record = %+v", rec)
	}
}

// ---------------------------------------------------------------------------
// TestPortDiscovery
// ---------------------------------------------------------------------------

func TestPortDiscovery(t *testing.T) {
	t.Run("uses_discovered_port_in_url", func(t *testing.T) {
		t.Setenv("SANDBOX_READINESS_TIMEOUT", "0.3")
		t.Setenv("SANDBOX_READINESS_INTERVAL", "0.05")
		fake := &fakeAdapter{
			// Multi-line output: only the first line is parsed (Rust lines().next()).
			portResults: []portResult{{out: "127.0.0.1:32770\n[::]:32770"}},
		}
		name := "t7disc"
		spec := testSpec(func(s *domain.RunSpec) {
			s.Name = &name
			s.Bind = "127.0.0.1"
			s.Port = nil // ephemeral → discovery
		})
		var stderr bytes.Buffer
		out, err := Supervised(context.Background(), Options{
			Adapter: fake, Spec: spec, Image: "img", Stderr: &stderr,
		})
		if err != nil {
			t.Fatalf("Supervised: %v", err)
		}
		if out.ExitCode != 1 { // short timeout path
			t.Errorf("ExitCode = %d, want 1", out.ExitCode)
		}
		if want := "[sandbox] Waiting for noVNC at http://127.0.0.1:32770/"; !strings.Contains(stderr.String(), want) {
			t.Errorf("URL does not use discovered port; stderr: %q", stderr.String())
		}
		if !fake.hasCall("run") {
			t.Error("no run recorded")
		}
		if fake.portCalls != 1 {
			t.Errorf("Port calls = %d, want 1", fake.portCalls)
		}
	})

	t.Run("retries_once_after_port_failure", func(t *testing.T) {
		t.Setenv("SANDBOX_READINESS_TIMEOUT", "0.3")
		t.Setenv("SANDBOX_READINESS_INTERVAL", "0.05")
		fake := &fakeAdapter{
			portResults: []portResult{
				{err: errors.New("no mapping yet")},
				{out: "127.0.0.1:32771"},
			},
		}
		name := "t7disc"
		spec := testSpec(func(s *domain.RunSpec) {
			s.Name = &name
			s.Bind = "127.0.0.1"
			s.Port = nil
		})
		var stderr bytes.Buffer
		_, err := Supervised(context.Background(), Options{
			Adapter: fake, Spec: spec, Image: "img", Stderr: &stderr,
		})
		if err != nil {
			t.Fatalf("Supervised: %v", err)
		}
		if want := "[sandbox] Waiting for noVNC at http://127.0.0.1:32771/"; !strings.Contains(stderr.String(), want) {
			t.Errorf("retry did not use second mapping; stderr: %q", stderr.String())
		}
		if fake.portCalls != 2 {
			t.Errorf("Port calls = %d, want 2", fake.portCalls)
		}
		if len(fake.argsAt(1)) == 0 {
			t.Fatal("no second run")
		}
		if v := argValue(fake.argsAt(1), "--name"); v != "t7disc-retry" {
			t.Errorf("retry --name = %q, want t7disc-retry", v)
		}
		// rms: retry rm of cid1, then finalize rm of cid2 (timeout, no keep).
		if len(fake.rms) != 2 {
			t.Fatalf("rm records = %+v, want cid1(retry) + cid2(finalize)", fake.rms)
		}
		if fake.rms[0].id != "cid1" || !fake.rms[0].force {
			t.Errorf("first rm = %+v, want force-rm of cid1", fake.rms[0])
		}
		if fake.rms[1].id != "cid2" {
			t.Errorf("second rm = %+v, want cid2 from finalize", fake.rms[1])
		}
		// Sequence: run, port(fail), rm, run, port(ok), …
		wantPrefix := []string{"run", "port", "rm", "run", "port"}
		calls := fake.snapshot()
		if len(calls) < len(wantPrefix) {
			t.Fatalf("calls = %v, want prefix %v", calls, wantPrefix)
		}
		for i, w := range wantPrefix {
			if calls[i] != w {
				t.Fatalf("calls = %v, want prefix %v", calls, wantPrefix)
			}
		}
	})

	t.Run("fails_when_both_discoveries_fail", func(t *testing.T) {
		fake := &fakeAdapter{
			// Malformed mapping both times: parse failure carries Rust's
			// "Failed to discover mapped host port" context.
			portResults: []portResult{
				{out: "garbage"},
				{out: "garbage"},
			},
		}
		name := "t7disc"
		spec := testSpec(func(s *domain.RunSpec) {
			s.Name = &name
			s.Bind = "127.0.0.1"
			s.Port = nil
		})
		out, err := Supervised(context.Background(), Options{
			Adapter: fake, Spec: spec, Image: "img", Stderr: io.Discard,
		})
		if err == nil {
			t.Fatal("want error when both discoveries fail")
		}
		if !strings.Contains(err.Error(), "Failed to discover mapped host port") {
			t.Errorf("error = %v", err)
		}
		if out != nil {
			t.Errorf("outcome = %+v, want nil", out)
		}
		// Both the original and the retry container must be cleaned up.
		if len(fake.rms) != 2 {
			t.Errorf("expected 2 rm calls (original + retry), got %d (calls: %v)", len(fake.rms), fake.snapshot())
		}
		calls := fake.snapshot()
		stopCount := 0
		for _, c := range calls {
			if c == "stop" {
				stopCount++
			}
		}
		if stopCount != 1 {
			t.Errorf("expected 1 stop call for retry container, got %d (calls: %v)", stopCount, calls)
		}
	})
}

// ---------------------------------------------------------------------------
// TestReadinessConfig (env overrides — Rust readiness_config parity)
// ---------------------------------------------------------------------------

func TestReadinessConfig(t *testing.T) {
	t.Run("defaults_when_unset", func(t *testing.T) {
		unsetEnv(t, "SANDBOX_READINESS_TIMEOUT")
		unsetEnv(t, "SANDBOX_READINESS_INTERVAL")
		cfg := readinessConfig()
		if cfg.timeout != 60*time.Second || cfg.interval != 500*time.Millisecond {
			t.Errorf("cfg = %+v, want 60s/500ms", cfg)
		}
	})

	t.Run("env_overrides", func(t *testing.T) {
		// Mirrors tests/docker_run_args.rs::readiness_env_vars_override_defaults.
		t.Setenv("SANDBOX_READINESS_TIMEOUT", "12")
		t.Setenv("SANDBOX_READINESS_INTERVAL", "0.25")
		cfg := readinessConfig()
		if cfg.timeout != 12*time.Second || cfg.interval != 250*time.Millisecond {
			t.Errorf("cfg = %+v, want 12s/250ms", cfg)
		}
	})

	t.Run("invalid_or_nonpositive_falls_back", func(t *testing.T) {
		for _, v := range []string{"abc", "0", "-1"} {
			t.Setenv("SANDBOX_READINESS_TIMEOUT", v)
			t.Setenv("SANDBOX_READINESS_INTERVAL", v)
			cfg := readinessConfig()
			if cfg.timeout != 60*time.Second || cfg.interval != 500*time.Millisecond {
				t.Errorf("value %q: cfg = %+v, want defaults", v, cfg)
			}
		}
	})
}

// ---------------------------------------------------------------------------
// Additional Rust-branch pins
// ---------------------------------------------------------------------------

// TestRunningErrorIsSwallowed pins the carry-forward ruling: Adapter.Running
// spawn errors must map to false (Rust container_running, run.rs:510-515),
// taking the died-before-readiness path without surfacing an error.
func TestRunningErrorIsSwallowed(t *testing.T) {
	t.Setenv("SANDBOX_READINESS_TIMEOUT", "10")
	fake := &fakeAdapter{runningErr: errors.New("inspect spawn failed"), waitExit: 9}
	port := 8080
	spec := testSpec(func(s *domain.RunSpec) {
		name := "t7running"
		s.Name = &name
		s.Bind = "127.0.0.1"
		s.Port = &port
	})
	out, err := Supervised(context.Background(), Options{
		Adapter: fake, Spec: spec, Image: "img", Stderr: io.Discard,
	})
	if err != nil {
		t.Fatalf("Supervised must swallow Running error, got: %v", err)
	}
	if out.ExitCode != 9 {
		t.Errorf("ExitCode = %d, want 9 (wait after presumed death)", out.ExitCode)
	}
	if !fake.hasCall("logs") {
		t.Errorf("expected died-before-readiness path (calls: %v)", fake.snapshot())
	}
}

// TestWaitErrorFallsBackToExit1 pins Rust's wait().unwrap_or(1).
func TestWaitErrorFallsBackToExit1(t *testing.T) {
	t.Setenv("SANDBOX_READINESS_TIMEOUT", "10")
	t.Setenv("SANDBOX_READINESS_INTERVAL", "0.05")
	port := newServer(t, http.StatusOK)
	fake := &fakeAdapter{waitErr: errors.New("docker wait failed")}
	spec := testSpec(func(s *domain.RunSpec) {
		s.Bind = "127.0.0.1"
		s.Port = &port
	})
	out, err := Supervised(context.Background(), Options{
		Adapter: fake, Spec: spec, Image: "img", Stdout: io.Discard, Stderr: io.Discard,
	})
	if err != nil {
		t.Fatalf("Supervised: %v", err)
	}
	if out.ExitCode != 1 {
		t.Errorf("ExitCode = %d, want 1", out.ExitCode)
	}
}

// TestStartFailures pins the two run_detached failure branches: spawn error
// propagates, empty id bails with Rust's message (run.rs:315-318).
func TestStartFailures(t *testing.T) {
	spec := testSpec(func(s *domain.RunSpec) {
		name := "t7start"
		s.Name = &name
	})

	t.Run("spawn_error_propagates", func(t *testing.T) {
		fake := &fakeAdapter{runErr: errors.New("docker run failed")}
		out, err := Supervised(context.Background(), Options{
			Adapter: fake, Spec: spec, Image: "img", Stderr: io.Discard,
		})
		if err == nil || !strings.Contains(err.Error(), "docker run failed") {
			t.Errorf("err = %v, want docker run failed", err)
		}
		if out != nil {
			t.Errorf("outcome = %+v, want nil", out)
		}
		if len(fake.snapshot()) != 1 { // only the run attempt
			t.Errorf("calls = %v, want only run", fake.snapshot())
		}
	})

	t.Run("empty_id_bails", func(t *testing.T) {
		fake := &fakeAdapter{runEmpty: true}
		_, err := Supervised(context.Background(), Options{
			Adapter: fake, Spec: spec, Image: "img", Stderr: io.Discard,
		})
		if err == nil || err.Error() != "Failed to start container" {
			t.Errorf("err = %v, want Failed to start container", err)
		}
	})
}

// TestWildcardBindConnectHost: 0.0.0.0/::/[::] probe 127.0.0.1 (run.rs:334-337).
func TestWildcardBindConnectHost(t *testing.T) {
	t.Setenv("SANDBOX_READINESS_TIMEOUT", "10")
	t.Setenv("SANDBOX_READINESS_INTERVAL", "0.05")
	port := newServer(t, http.StatusOK)

	for _, bind := range []string{"0.0.0.0", "::", "[::]"} {
		t.Run(bind, func(t *testing.T) {
			spec := testSpec(func(s *domain.RunSpec) {
				s.Bind = bind
				s.Port = &port
			})
			urlCh := make(chan string, 1)
			out, err := Supervised(context.Background(), Options{
				Adapter: &fakeAdapter{}, Spec: spec, Image: "img",
				URL: urlCh, Stdout: io.Discard, Stderr: io.Discard,
			})
			if err != nil {
				t.Fatalf("Supervised: %v", err)
			}
			if out.ExitCode != 0 {
				t.Errorf("ExitCode = %d, want 0", out.ExitCode)
			}
			u := <-urlCh
			if !strings.HasPrefix(u, "http://127.0.0.1:") {
				t.Errorf("URL = %q, want 127.0.0.1 connect host", u)
			}
		})
	}
}

// TestControlPollContainerExit: control mode where the container exits on its
// own after readiness → wait + finalize without any control event (run.rs:436).
func TestControlPollContainerExit(t *testing.T) {
	t.Setenv("SANDBOX_READINESS_TIMEOUT", "10")
	t.Setenv("SANDBOX_READINESS_INTERVAL", "0.05")
	port := newServer(t, http.StatusOK)
	fake := &fakeAdapter{waitExit: 7, runningSeq: []bool{true, false}}
	name := "t7pollexit"
	spec := testSpec(func(s *domain.RunSpec) {
		s.Name = &name
		s.Bind = "127.0.0.1"
		s.Port = &port
	})
	ctrl := make(chan ControlEvent) // never signalled
	urlCh := make(chan string, 1)
	var stderr bytes.Buffer
	out, err := Supervised(context.Background(), Options{
		Adapter: fake, Spec: spec, Image: "img",
		Control: ctrl, URL: urlCh, Stdout: io.Discard, Stderr: &stderr,
	})
	if err != nil {
		t.Fatalf("Supervised: %v", err)
	}
	if out.ExitCode != 7 || out.Detached {
		t.Errorf("outcome = %+v, want exit 7", out)
	}
	if !fake.hasCall("wait") || len(fake.rms) != 1 {
		t.Errorf("want wait+finalize (calls: %v)", fake.snapshot())
	}
	if fake.hasCall("stop") {
		t.Errorf("container self-exit must not stop (calls: %v)", fake.snapshot())
	}
}

// TestAppDirParent pins Rust Path::parent semantics for the app mount dir.
func TestAppDirParent(t *testing.T) {
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"", "", false},
		{"/", "", false},
		{"foo", "", true},   // Rust: Some("")
		{"/foo", "/", true}, // Rust: Some("/")
		{"/a/b", "/a", true},
		{"a/b", "a", true},
		{"a/b/", "a", true}, // trailing slash trimmed
		{"./myapp", ".", true},
	}
	for _, tc := range cases {
		got, ok := appDirParent(tc.in)
		if got != tc.want || ok != tc.ok {
			t.Errorf("appDirParent(%q) = (%q, %v), want (%q, %v)", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

// TestContextCancellationReturnsEarly pins design §7.3 SIGINT semantics: ctx
// cancellation aborts without finalize — no stop, no rm, no audit.
func TestContextCancellationReturnsEarly(t *testing.T) {
	t.Setenv("SANDBOX_READINESS_TIMEOUT", "30") // long: only ctx ends the run
	t.Setenv("SANDBOX_READINESS_INTERVAL", "0.05")
	port := newServer(t, http.StatusServiceUnavailable)
	fake := &fakeAdapter{}
	stateDir := t.TempDir()
	name := "t7cancel"
	spec := testSpec(func(s *domain.RunSpec) {
		s.Name = &name
		s.Bind = "127.0.0.1"
		s.Port = &port
		s.Audit = true
	})
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(150 * time.Millisecond)
		cancel()
	}()
	out, err := Supervised(ctx, Options{
		Adapter: fake, Spec: spec, Image: "img", StateDir: &stateDir, Stderr: io.Discard,
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if out != nil {
		t.Errorf("outcome = %+v, want nil", out)
	}
	if len(fake.rms) != 0 || fake.hasCall("stop") {
		t.Errorf("cancellation must not finalize (calls: %v)", fake.snapshot())
	}
	if _, err := os.Stat(filepath.Join(stateDir, "audit")); !os.IsNotExist(err) {
		t.Errorf("cancellation must not write audit (err=%v)", err)
	}
}

func TestSupervisedCreatesMonitorDirAndRunIndex(t *testing.T) {
	t.Setenv("SANDBOX_READINESS_TIMEOUT", "10")
	t.Setenv("SANDBOX_READINESS_INTERVAL", "0.05")

	fake := &fakeAdapter{}
	serverPort := newServer(t, http.StatusOK)
	name := "mon-case"
	stateDir := t.TempDir()
	spec := testSpec(func(s *domain.RunSpec) {
		s.Name = &name
		s.Bind = "127.0.0.1"
		port := serverPort
		s.Port = &port
	})

	var stderr bytes.Buffer
	out, err := Supervised(context.Background(), Options{
		Adapter:  fake,
		Spec:     spec,
		Image:    "app-sandbox:test",
		StateDir: &stateDir,
		RunID:    "run-123",
		Stdout:   io.Discard,
		Stderr:   &stderr,
	})
	if err != nil {
		t.Fatalf("Supervised: %v (calls: %v stderr=%q)", err, fake.snapshot(), stderr.String())
	}
	if out.ContainerName != name {
		t.Fatalf("ContainerName = %q, want %q", out.ContainerName, name)
	}

	monitorDirPath := filepath.Join(stateDir, "monitor", name)
	st, err := os.Stat(monitorDirPath)
	if err != nil {
		t.Fatalf("monitor dir stat: %v", err)
	}
	if !st.IsDir() {
		t.Fatalf("monitor path is not dir: %s", monitorDirPath)
	}

	indexPath := filepath.Join(stateDir, "runs", "run-123.json")
	raw, err := os.ReadFile(indexPath)
	if err != nil {
		t.Fatalf("read run index: %v", err)
	}
	var idx RunIndex
	if err := json.Unmarshal(raw, &idx); err != nil {
		t.Fatalf("unmarshal run index: %v\n%s", err, raw)
	}
	if idx.SchemaVersion != 1 {
		t.Errorf("SchemaVersion = %d, want 1", idx.SchemaVersion)
	}
	if idx.RunID != "run-123" {
		t.Errorf("RunID = %q, want %q", idx.RunID, "run-123")
	}
	if idx.ContainerName != name {
		t.Errorf("ContainerName = %q, want %q", idx.ContainerName, name)
	}
	if idx.MonitorDir != monitorDirPath {
		t.Errorf("MonitorDir = %q, want %q", idx.MonitorDir, monitorDirPath)
	}
	if idx.CreatedAt == "" {
		t.Error("CreatedAt is empty")
	}

	args := fake.argsAt(0)
	gotMonitorMount := false
	for i, a := range args {
		if a == "-v" && i+1 < len(args) && args[i+1] == monitorDirPath+":/sandbox-monitor:rw" {
			gotMonitorMount = true
		}
	}
	if !gotMonitorMount {
		t.Fatalf("run args missing monitor mount for %s: %v", monitorDirPath, args)
	}
}

func TestSupervisedMonitorDisabledNoMonitorDir(t *testing.T) {
	t.Setenv("SANDBOX_READINESS_TIMEOUT", "10")
	t.Setenv("SANDBOX_READINESS_INTERVAL", "0.05")

	fake := &fakeAdapter{}
	serverPort := newServer(t, http.StatusOK)
	name := "nomon-case"
	stateDir := t.TempDir()
	spec := testSpec(func(s *domain.RunSpec) {
		s.Name = &name
		s.Bind = "127.0.0.1"
		port := serverPort
		s.Port = &port
		s.Monitor = domain.BoolPtr(false)
		s.MonitorFS = domain.BoolPtr(false)
	})

	var stderr bytes.Buffer
	_, err := Supervised(context.Background(), Options{
		Adapter:  fake,
		Spec:     spec,
		Image:    "app-sandbox:test",
		StateDir: &stateDir,
		RunID:    "run-456",
		Stdout:   io.Discard,
		Stderr:   &stderr,
	})
	if err != nil {
		t.Fatalf("Supervised: %v (calls: %v stderr=%q)", err, fake.snapshot(), stderr.String())
	}

	monitorDirPath := filepath.Join(stateDir, "monitor", name)
	if _, err := os.Stat(monitorDirPath); err == nil {
		t.Fatalf("monitor dir should not exist when monitoring disabled: %s", monitorDirPath)
	}

	args := fake.argsAt(0)
	for i, a := range args {
		if a == "-v" && i+1 < len(args) && strings.Contains(args[i+1], ":/sandbox-monitor:") {
			t.Fatalf("unexpected monitor mount in run args: %v", args)
		}
	}

	// Run index is still written when RunID is set (dashboard resolution).
	indexPath := filepath.Join(stateDir, "runs", "run-456.json")
	raw, err := os.ReadFile(indexPath)
	if err != nil {
		t.Fatalf("read run index: %v", err)
	}
	var idx RunIndex
	if err := json.Unmarshal(raw, &idx); err != nil {
		t.Fatalf("unmarshal run index: %v\n%s", err, raw)
	}
	if idx.RunID != "run-456" {
		t.Errorf("RunID = %q, want %q", idx.RunID, "run-456")
	}
	if idx.ContainerName != name {
		t.Errorf("ContainerName = %q, want %q", idx.ContainerName, name)
	}
	if idx.MonitorDir != "" {
		t.Errorf("MonitorDir = %q, want empty when disabled", idx.MonitorDir)
	}
}

func TestSupervisedMonitorDisabledNoIndexRequired(t *testing.T) {
	t.Setenv("SANDBOX_READINESS_TIMEOUT", "10")
	t.Setenv("SANDBOX_READINESS_INTERVAL", "0.05")

	fake := &fakeAdapter{}
	serverPort := newServer(t, http.StatusOK)
	name := "nomon-noindex"
	stateDir := t.TempDir()
	spec := testSpec(func(s *domain.RunSpec) {
		s.Name = &name
		s.Bind = "127.0.0.1"
		port := serverPort
		s.Port = &port
		s.Monitor = domain.BoolPtr(false)
		s.MonitorFS = domain.BoolPtr(false)
	})

	_, err := Supervised(context.Background(), Options{
		Adapter:  fake,
		Spec:     spec,
		Image:    "app-sandbox:test",
		StateDir: &stateDir,
		// RunID empty: no index required
		Stdout: io.Discard,
		Stderr: io.Discard,
	})
	if err != nil {
		t.Fatalf("Supervised: %v", err)
	}

	if _, err := os.Stat(filepath.Join(stateDir, "monitor", name)); err == nil {
		t.Fatalf("monitor dir should not exist when monitoring disabled")
	}
	if _, err := os.Stat(filepath.Join(stateDir, "runs")); err == nil {
		t.Fatalf("runs dir should not exist when no RunID")
	}
	args := fake.argsAt(0)
	for i, a := range args {
		if a == "-v" && i+1 < len(args) && strings.Contains(args[i+1], ":/sandbox-monitor:") {
			t.Fatalf("unexpected monitor mount in run args: %v", args)
		}
	}
}

func TestSupervisedMonitorSetupFailureDoesNotFailRun(t *testing.T) {
	t.Setenv("SANDBOX_READINESS_TIMEOUT", "10")
	t.Setenv("SANDBOX_READINESS_INTERVAL", "0.05")

	fake := &fakeAdapter{}
	serverPort := newServer(t, http.StatusOK)
	name := "mon-fail"
	stateDir := t.TempDir()
	// Force monitor dir creation to fail by making "monitor" a file.
	if err := os.WriteFile(filepath.Join(stateDir, "monitor"), []byte("x"), 0o644); err != nil {
		t.Fatalf("setup: %v", err)
	}
	// Force run index write to fail by making "runs" a file.
	if err := os.WriteFile(filepath.Join(stateDir, "runs"), []byte("x"), 0o644); err != nil {
		t.Fatalf("setup: %v", err)
	}

	spec := testSpec(func(s *domain.RunSpec) {
		s.Name = &name
		s.Bind = "127.0.0.1"
		port := serverPort
		s.Port = &port
	})

	var stderr bytes.Buffer
	out, err := Supervised(context.Background(), Options{
		Adapter:  fake,
		Spec:     spec,
		Image:    "app-sandbox:test",
		StateDir: &stateDir,
		RunID:    "run-fail",
		Stdout:   io.Discard,
		Stderr:   &stderr,
	})
	if err != nil {
		t.Fatalf("Supervised should not fail on monitor setup error: %v (stderr=%q)", err, stderr.String())
	}
	if out == nil || out.ContainerName != name {
		t.Fatalf("unexpected outcome: %+v", out)
	}

	args := fake.argsAt(0)
	for i, a := range args {
		if a == "-v" && i+1 < len(args) && strings.Contains(args[i+1], ":/sandbox-monitor:") {
			t.Fatalf("monitor mount should be skipped on setup failure: %v", args)
		}
	}
	if !strings.Contains(stderr.String(), "Warning: monitor disabled:") {
		t.Errorf("missing monitor disabled warning, stderr=%q", stderr.String())
	}
	if !strings.Contains(stderr.String(), "Warning: write run index:") {
		t.Errorf("missing run index warning, stderr=%q", stderr.String())
	}
}

func TestSupervisedFinalizesEnrichedMonitorReport(t *testing.T) {
	t.Setenv("SANDBOX_READINESS_TIMEOUT", "10")
	t.Setenv("SANDBOX_READINESS_INTERVAL", "0.05")

	fake := &fakeAdapter{}
	serverPort := newServer(t, http.StatusOK)
	name := "mon-finalize"
	stateDir := t.TempDir()
	spec := testSpec(func(s *domain.RunSpec) {
		s.Name = &name
		s.Bind = "127.0.0.1"
		port := serverPort
		s.Port = &port
	})

	// Pre-create monitor dir with a collector report (simulates helper output).
	monDir := filepath.Join(stateDir, "monitor", name)
	if err := os.MkdirAll(monDir, 0o755); err != nil {
		t.Fatal(err)
	}
	collector := []byte(`{"schemaVersion":1,"status":"complete","monitor":true,"monitorFs":false,"timeline":[],"warnings":[]}`)
	if err := os.WriteFile(filepath.Join(monDir, "monitor-report.json"), collector, 0o644); err != nil {
		t.Fatal(err)
	}

	var stderr bytes.Buffer
	out, err := Supervised(context.Background(), Options{
		Adapter:  fake,
		Spec:     spec,
		Image:    "app-sandbox:test",
		StateDir: &stateDir,
		Stdout:   io.Discard,
		Stderr:   &stderr,
	})
	if err != nil {
		t.Fatalf("Supervised: %v stderr=%q", err, stderr.String())
	}
	if out.ExitCode != 0 {
		t.Fatalf("exit code = %d, want 0", out.ExitCode)
	}

	// Enriched report written to host-controlled path outside monitor dir.
	enrichedPath := filepath.Join(stateDir, "monitor-reports", name+".json")
	b, err := os.ReadFile(enrichedPath)
	if err != nil {
		t.Fatalf("read enriched report: %v", err)
	}
	var report map[string]any
	if err := json.Unmarshal(b, &report); err != nil {
		t.Fatalf("unmarshal enriched report: %v\n%s", err, b)
	}
	if report["schemaVersion"] != float64(2) {
		t.Fatalf("schemaVersion = %v, want 2", report["schemaVersion"])
	}
	// Raw collector file still exists in monitor dir.
	if _, err := os.Stat(filepath.Join(monDir, "monitor-report.json")); err != nil {
		t.Fatalf("raw collector report missing: %v", err)
	}
	// Enriched path must be outside monitor dir.
	if strings.HasPrefix(enrichedPath, monDir+string(filepath.Separator)) {
		t.Fatalf("enriched path %q is inside monitor dir %q", enrichedPath, monDir)
	}
}

func TestSupervisedMonitorFinalizeErrorDoesNotFailRun(t *testing.T) {
	t.Setenv("SANDBOX_READINESS_TIMEOUT", "10")
	t.Setenv("SANDBOX_READINESS_INTERVAL", "0.05")

	fake := &fakeAdapter{}
	serverPort := newServer(t, http.StatusOK)
	name := "mon-finalize-err"
	stateDir := t.TempDir()
	spec := testSpec(func(s *domain.RunSpec) {
		s.Name = &name
		s.Bind = "127.0.0.1"
		port := serverPort
		s.Port = &port
	})

	// Pre-create monitor dir with a collector report.
	monDir := filepath.Join(stateDir, "monitor", name)
	if err := os.MkdirAll(monDir, 0o755); err != nil {
		t.Fatal(err)
	}
	collector := []byte(`{"schemaVersion":1,"status":"complete","monitor":true}`)
	if err := os.WriteFile(filepath.Join(monDir, "monitor-report.json"), collector, 0o644); err != nil {
		t.Fatal(err)
	}
	// Force finalize error by making monitor-reports a file (not dir).
	if err := os.WriteFile(filepath.Join(stateDir, "monitor-reports"), []byte("block"), 0o644); err != nil {
		t.Fatal(err)
	}

	var stderr bytes.Buffer
	out, err := Supervised(context.Background(), Options{
		Adapter:  fake,
		Spec:     spec,
		Image:    "app-sandbox:test",
		StateDir: &stateDir,
		Stdout:   io.Discard,
		Stderr:   &stderr,
	})
	if err != nil {
		t.Fatalf("Supervised should not fail on finalize error: %v stderr=%q", err, stderr.String())
	}
	if out.ExitCode != 0 {
		t.Fatalf("exit code = %d, want 0 (original outcome preserved)", out.ExitCode)
	}
	if !strings.Contains(strings.ToLower(stderr.String()), "warn") {
		t.Fatalf("expected warning on stderr, got %q", stderr.String())
	}
}
