package webserver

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
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"app-sandbox/internal/config"
	"app-sandbox/internal/docker"
	"app-sandbox/internal/domain"
	"app-sandbox/internal/imageprofile"
	"app-sandbox/internal/run"
	"app-sandbox/internal/state"
	"app-sandbox/internal/testutil"
)

// ---------------------------------------------------------------------------
// fake adapter
// ---------------------------------------------------------------------------

// mgrAdapter is the recording docker.Adapter for the run-manager tests:
// imageExists defaults true (no build on the normal paths), Running is
// always true (the container stays up until a control event ends the run),
// and every call is logged under a mutex because the run goroutines call in
// while the test body reads (-race).
type mgrAdapter struct {
	mu              sync.Mutex
	calls           []string
	imageExistsTags []string
	rmCalls         int
	imageExists     bool
	buildErr        error
	buildOutput     string
	buildGate       chan struct{} // non-nil → BuildImage blocks until closed
	waitExit        int
}

var _ docker.Adapter = (*mgrAdapter)(nil)

func newMgrAdapter() *mgrAdapter {
	return &mgrAdapter{imageExists: true}
}

func (a *mgrAdapter) record(call string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.calls = append(a.calls, call)
}

func (a *mgrAdapter) Version() error { return nil }
func (a *mgrAdapter) Info() error    { return nil }

func (a *mgrAdapter) ImageExists(tag string) (bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.calls = append(a.calls, "image-exists")
	a.imageExistsTags = append(a.imageExistsTags, tag)
	return a.imageExists, nil
}

func (a *mgrAdapter) BuildImage(string, string, map[string]string) error {
	a.mu.Lock()
	a.calls = append(a.calls, "build")
	gate, err := a.buildGate, a.buildErr
	a.mu.Unlock()
	if gate != nil {
		<-gate
	}
	return err
}

func (a *mgrAdapter) BuildImageCapture(string, string, map[string]string, int64) (string, error) {
	a.mu.Lock()
	a.calls = append(a.calls, "build-capture")
	err := a.buildErr
	out := a.buildOutput
	a.mu.Unlock()
	return out, err
}

func (a *mgrAdapter) BuildImageStream(_ string, _ string, _ map[string]string, w io.Writer) error {
	a.mu.Lock()
	a.calls = append(a.calls, "build-stream")
	gate, err, out := a.buildGate, a.buildErr, a.buildOutput
	a.mu.Unlock()
	if out != "" && w != nil {
		_, _ = w.Write([]byte(out))
	}
	if gate != nil {
		<-gate
	}
	return err
}

func (a *mgrAdapter) ImageEntrypoint(string) (string, error) { return "", nil }

func (a *mgrAdapter) TagImage(string, string) error { return nil }

func (a *mgrAdapter) RunDetached([]string) (string, error) {
	a.record("run")
	return "cid-mgr", nil
}

func (a *mgrAdapter) Port(string, int) (string, error) { return "127.0.0.1:32770", nil }
func (a *mgrAdapter) Inspect(string) (string, error)   { return "", nil }

// Running is always true: the container lives until Stop/Detach, so a ready
// run stays in Supervised's control poll instead of self-exiting.
func (a *mgrAdapter) Running(string) (bool, error) { return true, nil }

func (a *mgrAdapter) LogsStream(_ context.Context, _ string, _ int, _ bool, _ io.Writer) error {
	return nil
}

func (a *mgrAdapter) Stop(string) error {
	a.record("stop")
	return nil
}

func (a *mgrAdapter) Rm(string, bool) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.calls = append(a.calls, "rm")
	a.rmCalls++
	return nil
}

func (a *mgrAdapter) Wait(string) (int, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.calls = append(a.calls, "wait")
	return a.waitExit, nil
}

func (a *mgrAdapter) PsManaged(string) (string, error) { return "", nil }

func (a *mgrAdapter) snapshot() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.calls...)
}

func (a *mgrAdapter) imageExistsTagsSnapshot() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.imageExistsTags...)
}

func (a *mgrAdapter) hasCall(call string) bool {
	for _, c := range a.snapshot() {
		if c == call {
			return true
		}
	}
	return false
}

func (a *mgrAdapter) rmCallCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.rmCalls
}

// ---------------------------------------------------------------------------
// helpers
// ---------------------------------------------------------------------------

// runBody is the GET /api/runs/:id response — RunState's JSON shape.
type runBody struct {
	ID            string     `json:"id"`
	State         string     `json:"state"`
	NovncURL      string     `json:"novnc_url"`
	ContainerName string     `json:"container_name"`
	ExitCode      *int       `json:"exit_code"`
	Error         string     `json:"error"`
	StartedAt     *time.Time `json:"started_at"`
	FinishedAt    *time.Time `json:"finished_at"`
}

// setReadiness shortens the readiness loop so an accidental timeout path
// finishes fast; 10s still dwarfs every poll in these tests.
func setReadiness(t *testing.T) {
	t.Helper()
	t.Setenv("SANDBOX_READINESS_TIMEOUT", "10")
	t.Setenv("SANDBOX_READINESS_INTERVAL", "0.05")
}

// mgrSpec builds a valid spec: shell mode avoids an app-file fixture,
// everything else is DefaultRunSpec.
func mgrSpec(mutate func(*domain.RunSpec)) domain.RunSpec {
	s := domain.DefaultRunSpec()
	s.ShellMode = true
	if mutate != nil {
		mutate(&s)
	}
	return s
}

// newRunsFixture builds the production engine with a wired RunManager over
// deps rooted in a temp dir.
func newRunsFixture(t *testing.T, a docker.Adapter) (*gin.Engine, *RunManager) {
	t.Helper()
	base := state.FromBaseDir(t.TempDir())
	imageStore := imageprofile.NewStore(base)
	runs := NewRunManager(a, base, imageStore)
	deps := Deps{
		Paths:      base,
		Adapter:    a,
		Store:      config.NewStore(base),
		ImageStore: imageStore,
		Version:    "v0.0.0-test",
		Commit:     "testcommit",
		Date:       "2026-12-09T00:00:00Z",
		Runs:       runs,
	}
	return New(deps), runs
}

// readyServer answers 200 forever — the readiness probe succeeds on the
// first try. Returns the port the spec must carry.
func readyServer(t *testing.T) int {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(ts.Close)
	return ts.Listener.Addr().(*net.TCPAddr).Port
}

// flipServer answers 503 until makeReady is called — a readiness server
// that is deliberately late.
func flipServer(t *testing.T) (int, func()) {
	t.Helper()
	var ready atomic.Bool
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if ready.Load() {
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(ts.Close)
	port := ts.Listener.Addr().(*net.TCPAddr).Port
	return port, func() { ready.Store(true) }
}

// postJSON marshals v and POSTs it, returning the recorder.
func postJSON(t *testing.T, e *gin.Engine, target string, v any) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshalling %T: %v", v, err)
	}
	return do(e, apiReq(http.MethodPost, target, bytes.NewReader(raw)))
}

// startRun POSTs the spec and requires the 202 {id} contract.
func startRun(t *testing.T, e *gin.Engine, spec domain.RunSpec) string {
	t.Helper()
	w := postJSON(t, e, "/api/runs", spec)
	if w.Code != http.StatusAccepted {
		t.Fatalf("POST /api/runs status = %d, want 202 (%q)", w.Code, w.Body.String())
	}
	var body struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || body.ID == "" {
		t.Fatalf("body %q is not {\"id\": ...}: %v", w.Body.String(), err)
	}
	return body.ID
}

// getRun decodes one GET /api/runs/:id.
func getRun(t *testing.T, e *gin.Engine, id string) runBody {
	t.Helper()
	w := do(e, apiReq(http.MethodGet, "/api/runs/"+id, nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/runs/%s status = %d, want 200 (%q)", id, w.Code, w.Body.String())
	}
	var b runBody
	if err := json.Unmarshal(w.Body.Bytes(), &b); err != nil {
		t.Fatalf("decoding %q: %v", w.Body.String(), err)
	}
	return b
}

// pollRunState polls GET /api/runs/:id until the state matches want.
func pollRunState(t *testing.T, e *gin.Engine, id, want string, timeout time.Duration) runBody {
	t.Helper()
	deadline := time.Now().Add(timeout)
	var last runBody
	lastCode := 0
	for time.Now().Before(deadline) {
		w := do(e, apiReq(http.MethodGet, "/api/runs/"+id, nil))
		lastCode = w.Code
		if w.Code == http.StatusOK {
			if err := json.Unmarshal(w.Body.Bytes(), &last); err == nil && last.State == want {
				return last
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("run %s never reached %q (last status=%d state=%q err=%q)",
		id, want, lastCode, last.State, last.Error)
	return last
}

// terminalRunState reports whether s ends a run's lifecycle.
func terminalRunState(s string) bool {
	switch s {
	case "finished", "failed", "detached":
		return true
	}
	return false
}

// cleanupRun stops the run at test end and waits for a terminal state, so
// no control-mode goroutine outlives its test. Registered first, it runs
// last (t.Cleanup is LIFO).
func cleanupRun(t *testing.T, e *gin.Engine, id string) {
	t.Helper()
	t.Cleanup(func() {
		_ = do(e, apiReq(http.MethodPost, "/api/runs/"+id+"/stop", nil))
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			w := do(e, apiReq(http.MethodGet, "/api/runs/"+id, nil))
			if w.Code == http.StatusNotFound {
				return
			}
			var b runBody
			if err := json.Unmarshal(w.Body.Bytes(), &b); err == nil && terminalRunState(b.State) {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	})
}

// fakeClock is the injected RunManager.Now: test-controlled and guarded,
// because run goroutines stamp FinishedAt through it.
type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// ---------------------------------------------------------------------------
// TestStartReturns202Immediately
// ---------------------------------------------------------------------------

// TestStartReturns202Immediately pins the 202+poll contract: a run whose
// readiness server is still late answers POST /api/runs immediately (the
// probe must never sit on the request) with an id, and the run reports
// `launching` until readiness lands.
func TestStartReturns202Immediately(t *testing.T) {
	setReadiness(t)
	a := newMgrAdapter()
	e, _ := newRunsFixture(t, a)
	// Deliberately never released during the test: readiness is delayed.
	port, _ := flipServer(t)
	spec := mgrSpec(func(s *domain.RunSpec) { s.Port = &port })

	start := time.Now()
	w := postJSON(t, e, "/api/runs", spec)
	elapsed := time.Since(start)
	if w.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202 (%q)", w.Code, w.Body.String())
	}
	if elapsed >= 100*time.Millisecond {
		t.Errorf("POST /api/runs took %v, want <100ms (readiness must not delay the 202)", elapsed)
	}
	var body struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || body.ID == "" {
		t.Fatalf("body %q is not {\"id\": ...}: %v", w.Body.String(), err)
	}
	if !strings.HasPrefix(body.ID, "run-") {
		t.Errorf("id = %q, want run-<n>-<rand>", body.ID)
	}
	cleanupRun(t, e, body.ID)

	st := getRun(t, e, body.ID)
	if st.State != "launching" {
		t.Errorf("state = %q, want launching while readiness is delayed", st.State)
	}
	if st.NovncURL != "" {
		t.Errorf("novnc_url = %q before ready, want empty", st.NovncURL)
	}
	if st.StartedAt == nil {
		t.Error("started_at missing on a launched run")
	}
}

// ---------------------------------------------------------------------------
// TestPollUntilReady
// ---------------------------------------------------------------------------

// TestPollUntilReady pins the observable flip: the run reports `launching`
// while the readiness server is late, then `ready` carrying the novnc_url
// once it answers.
func TestPollUntilReady(t *testing.T) {
	setReadiness(t)
	a := newMgrAdapter()
	e, _ := newRunsFixture(t, a)
	port, makeReady := flipServer(t)
	id := startRun(t, e, mgrSpec(func(s *domain.RunSpec) { s.Port = &port }))
	cleanupRun(t, e, id)

	st := getRun(t, e, id)
	if st.State != "launching" {
		t.Fatalf("state = %q, want launching before the server is ready", st.State)
	}

	makeReady()
	st = pollRunState(t, e, id, "ready", 5*time.Second)
	wantPrefix := fmt.Sprintf("http://127.0.0.1:%d/vnc.html", port)
	if !strings.HasPrefix(st.NovncURL, wantPrefix) {
		t.Errorf("novnc_url = %q, want prefix %q", st.NovncURL, wantPrefix)
	}
	if st.Error != "" || st.ExitCode != nil {
		t.Errorf("ready run carries error/exit_code: %+v", st)
	}
	if st.FinishedAt != nil {
		t.Errorf("finished_at set on a ready run: %v", st.FinishedAt)
	}
}

// ---------------------------------------------------------------------------
// TestStopAndDetach
// ---------------------------------------------------------------------------

// TestStopAndDetach pins the control semantics: Stop drives the run to
// `finished` with the container's exit code, Detach to `detached` with the
// container left alone (no stop, no rm).
func TestStopAndDetach(t *testing.T) {
	t.Run("stop finalizes with the exit code", func(t *testing.T) {
		setReadiness(t)
		a := newMgrAdapter()
		a.waitExit = 3
		e, _ := newRunsFixture(t, a)
		port := readyServer(t)
		id := startRun(t, e, mgrSpec(func(s *domain.RunSpec) { s.Port = &port }))
		cleanupRun(t, e, id)
		pollRunState(t, e, id, "ready", 5*time.Second)

		w := do(e, apiReq(http.MethodPost, "/api/runs/"+id+"/stop", nil))
		if w.Code != http.StatusOK {
			t.Fatalf("stop status = %d, want 200 (%q)", w.Code, w.Body.String())
		}
		st := pollRunState(t, e, id, "finished", 5*time.Second)
		if st.ExitCode == nil || *st.ExitCode != 3 {
			t.Errorf("exit_code = %v, want 3", st.ExitCode)
		}
		if !a.hasCall("stop") {
			t.Errorf("container was not stopped (calls: %v)", a.snapshot())
		}
		if st.ContainerName == "" {
			t.Error("container_name empty; want it filled from the outcome")
		}
		if st.FinishedAt == nil {
			t.Error("finished_at missing on a finished run")
		}
	})

	t.Run("detach leaves the container running", func(t *testing.T) {
		setReadiness(t)
		a := newMgrAdapter()
		e, _ := newRunsFixture(t, a)
		port := readyServer(t)
		id := startRun(t, e, mgrSpec(func(s *domain.RunSpec) { s.Port = &port }))
		cleanupRun(t, e, id)
		pollRunState(t, e, id, "ready", 5*time.Second)

		w := do(e, apiReq(http.MethodPost, "/api/runs/"+id+"/detach", nil))
		if w.Code != http.StatusOK {
			t.Fatalf("detach status = %d, want 200 (%q)", w.Code, w.Body.String())
		}
		st := pollRunState(t, e, id, "detached", 5*time.Second)
		if a.rmCallCount() != 0 {
			t.Errorf("Rm called %d times on detach, want 0 (calls: %v)", a.rmCallCount(), a.snapshot())
		}
		if a.hasCall("stop") {
			t.Errorf("container stopped on detach (calls: %v)", a.snapshot())
		}
		if st.ContainerName == "" {
			t.Error("container_name empty; want it filled from the outcome")
		}
	})
}

// ---------------------------------------------------------------------------
// TestStopWhileLaunching
// ---------------------------------------------------------------------------

// TestStopWhileLaunchingSettlesFinished pins the launching-phase control
// contract (MUST-FIX h): Stop() while the image build is still gated (run
// state `launching`) must be queued in the buffered control channel and
// consumed by Supervised's readiness loop the moment the gate releases —
// the run settles `finished` with the container stopped, without ever
// reaching `ready`. The readiness server never answers, so only the
// pre-readiness control branch can finish the run inside the poll budget.
func TestStopWhileLaunchingSettlesFinished(t *testing.T) {
	setReadiness(t)
	a := newMgrAdapter()
	a.imageExists = false // force the build path
	gate := make(chan struct{})
	a.buildGate = gate
	e, _ := newRunsFixture(t, a)
	port, _ := flipServer(t) // never made ready: pre-readiness control only
	id := startRun(t, e, mgrSpec(func(s *domain.RunSpec) { s.Port = &port }))
	cleanupRun(t, e, id)

	st := getRun(t, e, id)
	if st.State != "launching" {
		t.Fatalf("state = %q, want launching while the build is gated", st.State)
	}

	w := do(e, apiReq(http.MethodPost, "/api/runs/"+id+"/stop", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("stop status = %d, want 200 (%q)", w.Code, w.Body.String())
	}
	// The gate is still closed: the stop is queued, not applied.
	if st := getRun(t, e, id); st.State != "launching" {
		t.Errorf("state = %q after stop, want launching until the gate opens", st.State)
	}

	close(gate)

	st = pollRunState(t, e, id, "finished", 5*time.Second)
	if st.ExitCode == nil || *st.ExitCode != 0 {
		t.Errorf("exit_code = %v, want 0 (container stopped by the queued control event)", st.ExitCode)
	}
	if !a.hasCall("stop") {
		t.Errorf("container was not stopped (calls: %v)", a.snapshot())
	}
	if st.ContainerName == "" {
		t.Error("container_name empty; want it filled from the outcome")
	}
	if st.FinishedAt == nil {
		t.Error("finished_at missing on a finished run")
	}
}

// ---------------------------------------------------------------------------
// TestValidationBeforeStart
// ---------------------------------------------------------------------------

// TestValidationBeforeStart pins ruling: validation runs synchronously, so a
// bad spec is a 400 before any goroutine, id, or docker invocation exists
// (Review Focus #5 — the mock docker log stays empty).
func TestValidationBeforeStart(t *testing.T) {
	_, logPath := testutil.MockDocker(t)
	base := state.FromBaseDir(t.TempDir())
	imageStore := imageprofile.NewStore(base)
	runs := NewRunManager(docker.CLIAdapter{}, base, imageStore)
	deps := Deps{
		Paths:      base,
		Adapter:    docker.CLIAdapter{},
		Store:      config.NewStore(base),
		ImageStore: imageStore,
		Version:    "v0.0.0-test",
		Commit:     "testcommit",
		Date:       "2026-12-09T00:00:00Z",
		Runs:       runs,
	}
	e := New(deps)

	// DefaultRunSpec without shell mode and without an app path trips the
	// first validation rule ("Missing <app> argument").
	spec := domain.DefaultRunSpec()
	w := postJSON(t, e, "/api/runs", spec)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 (%q)", w.Code, w.Body.String())
	}
	if env := decodeEnvelope(t, w); env.Code != "invalid_run_spec" {
		t.Errorf("code = %q, want invalid_run_spec", env.Code)
	}

	// No run was registered: the goroutine was never spawned.
	if n := runs.ActiveCount(); n != 0 {
		t.Errorf("ActiveCount = %d after a 400, want 0", n)
	}
	if got := runs.List(); len(got) != 0 {
		t.Errorf("List = %+v after a 400, want empty", got)
	}
	w = do(e, apiReq(http.MethodGet, "/api/runs", nil))
	if got := strings.TrimSpace(w.Body.String()); got != "[]" {
		t.Errorf("GET /api/runs = %s, want []", got)
	}

	// And no docker command was ever spawned.
	logged, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("reading docker log: %v", err)
	}
	if len(logged) != 0 {
		t.Errorf("docker log not empty after a 400: %q", logged)
	}
}

// ---------------------------------------------------------------------------
// TestFinishedRetainedThenPruned
// ---------------------------------------------------------------------------

// TestFinishedRetainedThenPruned pins the 5-minute retention: a finished run
// stays queryable through the injected clock, then Get misses and the API
// answers 404 once the window elapses.
func TestFinishedRetainedThenPruned(t *testing.T) {
	setReadiness(t)
	clock := &fakeClock{now: time.Now()}
	a := newMgrAdapter()
	e, runs := newRunsFixture(t, a)
	runs.Now = clock.Now // before the first Start stamps a time
	port := readyServer(t)
	id := startRun(t, e, mgrSpec(func(s *domain.RunSpec) { s.Port = &port }))
	cleanupRun(t, e, id)
	pollRunState(t, e, id, "ready", 5*time.Second)

	w := do(e, apiReq(http.MethodPost, "/api/runs/"+id+"/stop", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("stop status = %d, want 200 (%q)", w.Code, w.Body.String())
	}
	pollRunState(t, e, id, "finished", 5*time.Second)

	// Retained right after exit...
	if _, ok := runs.Get(id); !ok {
		t.Fatal("finished run missing right after exit")
	}
	if w := do(e, apiReq(http.MethodGet, "/api/runs/"+id, nil)); w.Code != http.StatusOK {
		t.Errorf("GET after finish status = %d, want 200 (%q)", w.Code, w.Body.String())
	}

	// ...and still retained inside the window.
	clock.Advance(4 * time.Minute)
	if _, ok := runs.Get(id); !ok {
		t.Error("run pruned before the 5-minute retention elapsed")
	}

	// Past the window the run is gone: Get misses and the API 404s.
	clock.Advance(time.Minute)
	if _, ok := runs.Get(id); ok {
		t.Error("run still present after 5 minutes")
	}
	if w := do(e, apiReq(http.MethodGet, "/api/runs/"+id, nil)); w.Code != http.StatusNotFound {
		t.Errorf("GET after retention status = %d, want 404 (%q)", w.Code, w.Body.String())
	}
}

// ---------------------------------------------------------------------------
// TestDuplicateStop
// ---------------------------------------------------------------------------

// TestDuplicateStop pins the only 409 the runs API has: stopping (or
// detaching) an already-terminal run answers `already_finished` — never a
// busy error for a live run.
func TestDuplicateStop(t *testing.T) {
	setReadiness(t)
	a := newMgrAdapter()
	e, _ := newRunsFixture(t, a)
	port := readyServer(t)
	id := startRun(t, e, mgrSpec(func(s *domain.RunSpec) { s.Port = &port }))
	cleanupRun(t, e, id)
	pollRunState(t, e, id, "ready", 5*time.Second)

	w := do(e, apiReq(http.MethodPost, "/api/runs/"+id+"/stop", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("first stop status = %d, want 200 (%q)", w.Code, w.Body.String())
	}
	pollRunState(t, e, id, "finished", 5*time.Second)

	w = do(e, apiReq(http.MethodPost, "/api/runs/"+id+"/stop", nil))
	if w.Code != http.StatusConflict {
		t.Fatalf("duplicate stop status = %d, want 409 (%q)", w.Code, w.Body.String())
	}
	if env := decodeEnvelope(t, w); env.Code != "already_finished" {
		t.Errorf("code = %q, want already_finished", env.Code)
	}

	// Detach on a finished run is refused the same way.
	w = do(e, apiReq(http.MethodPost, "/api/runs/"+id+"/detach", nil))
	if w.Code != http.StatusConflict {
		t.Errorf("detach-after-finish status = %d, want 409 (%q)", w.Code, w.Body.String())
	}

	// An unknown id is a 404, on every control route.
	w = do(e, apiReq(http.MethodPost, "/api/runs/run-nope/stop", nil))
	if w.Code != http.StatusNotFound {
		t.Errorf("stop unknown id status = %d, want 404 (%q)", w.Code, w.Body.String())
	}
	w = do(e, apiReq(http.MethodGet, "/api/runs/run-nope", nil))
	if w.Code != http.StatusNotFound {
		t.Errorf("GET unknown id status = %d, want 404 (%q)", w.Code, w.Body.String())
	}
}

// ---------------------------------------------------------------------------
// TestPreviewNoSideEffects
// ---------------------------------------------------------------------------

// TestPreviewNoSideEffects pins POST /api/runs/preview: validity and
// dangerous warnings are reported in the body over HTTP 200, with zero
// docker invocations and no run registered — Review Focus #5 extends to
// preview.
func TestPreviewNoSideEffects(t *testing.T) {
	_, logPath := testutil.MockDocker(t)
	base := state.FromBaseDir(t.TempDir())
	imageStore := imageprofile.NewStore(base)
	runs := NewRunManager(docker.CLIAdapter{}, base, imageStore)
	deps := Deps{
		Paths:      base,
		Adapter:    docker.CLIAdapter{},
		Store:      config.NewStore(base),
		ImageStore: imageStore,
		Version:    "v0.0.0-test",
		Commit:     "testcommit",
		Date:       "2026-12-09T00:00:00Z",
		Runs:       runs,
	}
	e := New(deps)

	type previewBody struct {
		Valid    bool     `json:"valid"`
		Errors   []string `json:"errors"`
		Warnings []string `json:"warnings"`
	}
	decode := func(w *httptest.ResponseRecorder) previewBody {
		t.Helper()
		var p previewBody
		if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil {
			t.Fatalf("decoding %q: %v", w.Body.String(), err)
		}
		return p
	}

	// Invalid spec → validity lives in the body, not the status code.
	invalid := domain.DefaultRunSpec()
	invalid.ShellMode = true
	invalid.Resolution = "1920x1080"
	w := postJSON(t, e, "/api/runs/preview", invalid)
	if w.Code != http.StatusOK {
		t.Fatalf("invalid preview status = %d, want 200 (%q)", w.Code, w.Body.String())
	}
	p := decode(w)
	if p.Valid {
		t.Error("valid = true for a bad resolution")
	}
	if len(p.Errors) == 0 || !strings.Contains(strings.Join(p.Errors, " "), "resolution") {
		t.Errorf("errors = %v, want the resolution message", p.Errors)
	}

	// Risky-but-valid spec → the dangerous_warnings entries.
	risky := domain.DefaultRunSpec()
	risky.ShellMode = true
	risky.Bind = "0.0.0.0"
	risky.GPU = true
	w = postJSON(t, e, "/api/runs/preview", risky)
	if w.Code != http.StatusOK {
		t.Fatalf("risky preview status = %d, want 200 (%q)", w.Code, w.Body.String())
	}
	p = decode(w)
	if !p.Valid {
		t.Errorf("valid = false for a risky-but-valid spec (errors: %v)", p.Errors)
	}
	joined := strings.Join(p.Warnings, "\n")
	if !strings.Contains(joined, "Bind address exposes noVNC beyond localhost") {
		t.Errorf("warnings = %v, want the bind warning", p.Warnings)
	}
	if !strings.Contains(joined, "GPU passthrough") {
		t.Errorf("warnings = %v, want the GPU warning", p.Warnings)
	}

	// Zero side effects: no docker invocation, no run registered.
	logged, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("reading docker log: %v", err)
	}
	if len(logged) != 0 {
		t.Errorf("docker log not empty after preview: %q", logged)
	}
	if n := runs.ActiveCount(); n != 0 {
		t.Errorf("ActiveCount = %d after preview, want 0", n)
	}
}

// ---------------------------------------------------------------------------
// TestConcurrentRuns
// ---------------------------------------------------------------------------

// TestConcurrentRuns pins spec §7.3: any number of runs may be active at
// once. Two launches back to back both answer 202 (no 409-busy anywhere),
// both reach ready independently, and the list/status views count them.
func TestConcurrentRuns(t *testing.T) {
	setReadiness(t)
	a := newMgrAdapter()
	e, runs := newRunsFixture(t, a)
	port := readyServer(t)
	specFor := func() domain.RunSpec {
		return mgrSpec(func(s *domain.RunSpec) { s.Port = &port })
	}

	// Two launches back to back: neither is refused (startRun requires 202).
	idA := startRun(t, e, specFor())
	idB := startRun(t, e, specFor())
	cleanupRun(t, e, idA)
	cleanupRun(t, e, idB)
	if idA == idB {
		t.Fatalf("duplicate run id %q", idA)
	}

	// Both reach ready independently.
	pollRunState(t, e, idA, "ready", 5*time.Second)
	pollRunState(t, e, idB, "ready", 5*time.Second)

	// The list (API and manager) shows both; status counts both active.
	w := do(e, apiReq(http.MethodGet, "/api/runs", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/runs status = %d, want 200 (%q)", w.Code, w.Body.String())
	}
	var list []runBody
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
		t.Fatalf("decoding list %q: %v", w.Body.String(), err)
	}
	if len(list) != 2 {
		t.Errorf("list has %d runs, want 2 (%+v)", len(list), list)
	}
	if n := len(runs.List()); n != 2 {
		t.Errorf("List() = %d runs, want 2", n)
	}
	if n := runs.ActiveCount(); n != 2 {
		t.Errorf("ActiveCount = %d, want 2", n)
	}
	w = do(e, apiReq(http.MethodGet, "/api/status", nil))
	var status statusBody
	if err := json.Unmarshal(w.Body.Bytes(), &status); err != nil {
		t.Fatalf("decoding status %q: %v", w.Body.String(), err)
	}
	if status.ActiveRuns != 2 {
		t.Errorf("active_runs = %d, want 2", status.ActiveRuns)
	}

	// Stopping both drains the active count; neither stop is a 409.
	for _, id := range []string{idA, idB} {
		w := do(e, apiReq(http.MethodPost, "/api/runs/"+id+"/stop", nil))
		if w.Code != http.StatusOK {
			t.Errorf("stop %s status = %d, want 200 (%q)", id, w.Code, w.Body.String())
		}
	}
	pollRunState(t, e, idA, "finished", 5*time.Second)
	pollRunState(t, e, idB, "finished", 5*time.Second)
	w = do(e, apiReq(http.MethodGet, "/api/status", nil))
	if err := json.Unmarshal(w.Body.Bytes(), &status); err != nil {
		t.Fatalf("decoding status %q: %v", w.Body.String(), err)
	}
	if status.ActiveRuns != 0 {
		t.Errorf("active_runs after stops = %d, want 0", status.ActiveRuns)
	}
}

func validProfileDockerfile() string {
	return "FROM debian:bookworm-slim\nCOPY entrypoint.sh /usr/local/bin/sandbox-entrypoint.sh\nCOPY system.jwmrc /etc/system.jwmrc\nENTRYPOINT [\"/usr/local/bin/sandbox-entrypoint.sh\"]\nUSER sandbox\n"
}

// ---------------------------------------------------------------------------
// TestRunManagerUsesImageResolver
// ---------------------------------------------------------------------------

func TestRunManagerUsesImageResolver(t *testing.T) {
	t.Run("no image uses built-in path", func(t *testing.T) {
		setReadiness(t)
		a := newMgrAdapter()
		base := state.FromBaseDir(t.TempDir())
		store := imageprofile.NewStore(base)
		runs := NewRunManager(a, base, store)
		deps := Deps{Paths: base, Adapter: a, Store: config.NewStore(base), Version: "v", Commit: "c", Date: "d", Runs: runs}
		e := New(deps)
		port := readyServer(t)
		id := startRun(t, e, mgrSpec(func(s *domain.RunSpec) { s.Port = &port }))
		cleanupRun(t, e, id)
		pollRunState(t, e, id, "ready", 5*time.Second)
		tags := a.imageExistsTagsSnapshot()
		want := docker.ImageTag("none")
		foundBuiltIn := false
		for _, tag := range tags {
			if tag == want {
				foundBuiltIn = true
			}
			if strings.Contains(tag, "app-sandbox-img:") {
				t.Fatalf("unexpected profile image tag check on built-in path: %v", tags)
			}
		}
		if !foundBuiltIn {
			t.Fatalf("expected built-in image tag %q check, got %v", want, tags)
		}
	})

	t.Run("image profile uses resolver", func(t *testing.T) {
		setReadiness(t)
		a := newMgrAdapter()
		base := state.FromBaseDir(t.TempDir())
		store := imageprofile.NewStore(base)
		if err := store.Save(&imageprofile.Profile{Name: "myimg", Dockerfile: validProfileDockerfile()}); err != nil {
			t.Fatal(err)
		}
		runs := NewRunManager(a, base, store)
		deps := Deps{Paths: base, Adapter: a, Store: config.NewStore(base), Version: "v", Commit: "c", Date: "d", Runs: runs}
		e := New(deps)
		port := readyServer(t)
		id := startRun(t, e, mgrSpec(func(s *domain.RunSpec) { s.Port = &port; name := "myimg"; s.Image = &name }))
		cleanupRun(t, e, id)
		st := pollRunState(t, e, id, "ready", 5*time.Second)
		_ = st
		// profile path should have checked the profile-tag image
		foundProfileTag := false
		for _, tag := range a.imageExistsTagsSnapshot() {
			if strings.Contains(tag, "app-sandbox-img:myimg-") {
				foundProfileTag = true
				break
			}
		}
		if !foundProfileTag {
			t.Fatalf("expected profile image tag check, got tags %v", a.imageExistsTagsSnapshot())
		}
	})

	t.Run("missing image profile fails run", func(t *testing.T) {
		setReadiness(t)
		a := newMgrAdapter()
		base := state.FromBaseDir(t.TempDir())
		store := imageprofile.NewStore(base)
		runs := NewRunManager(a, base, store)
		deps := Deps{Paths: base, Adapter: a, Store: config.NewStore(base), Version: "v", Commit: "c", Date: "d", Runs: runs}
		e := New(deps)
		port := readyServer(t)
		id := startRun(t, e, mgrSpec(func(s *domain.RunSpec) { s.Port = &port; name := "nosuch"; s.Image = &name }))
		st := pollRunState(t, e, id, "failed", 5*time.Second)
		if !strings.Contains(st.Error, "image profile not found") {
			t.Fatalf("error = %q, want missing profile error", st.Error)
		}
	})

	t.Run("whitespace image uses built-in path", func(t *testing.T) {
		setReadiness(t)
		a := newMgrAdapter()
		base := state.FromBaseDir(t.TempDir())
		store := imageprofile.NewStore(base)
		runs := NewRunManager(a, base, store)
		deps := Deps{Paths: base, Adapter: a, Store: config.NewStore(base), Version: "v", Commit: "c", Date: "d", Runs: runs}
		e := New(deps)
		port := readyServer(t)
		id := startRun(t, e, mgrSpec(func(s *domain.RunSpec) { s.Port = &port; ws := "   "; s.Image = &ws }))
		cleanupRun(t, e, id)
		pollRunState(t, e, id, "ready", 5*time.Second)
		tags := a.imageExistsTagsSnapshot()
		want := docker.ImageTag("none")
		foundBuiltIn := false
		for _, tag := range tags {
			if tag == want {
				foundBuiltIn = true
			}
			if strings.Contains(tag, "app-sandbox-img:") {
				t.Fatalf("unexpected profile image tag check on whitespace image path: %v", tags)
			}
		}
		if !foundBuiltIn {
			t.Fatalf("expected built-in image tag %q check, got %v", want, tags)
		}
	})
}

// ---------------------------------------------------------------------------
// TestSlowImageBuildStill202
// ---------------------------------------------------------------------------

// TestSlowImageBuildStill202 pins ruling 1: EnsureImage runs inside the run
// goroutine, so a blocking first-launch build cannot delay the 202, and a
// build failure surfaces as run state `failed` — never as an HTTP 500 on
// the POST.
func TestSlowImageBuildStill202(t *testing.T) {
	t.Run("blocking build does not delay the 202", func(t *testing.T) {
		setReadiness(t)
		gate := make(chan struct{})
		var once sync.Once
		release := func() { once.Do(func() { close(gate) }) }
		a := newMgrAdapter()
		a.imageExists = false // first launch → EnsureImage must build
		a.buildGate = gate
		e, _ := newRunsFixture(t, a)
		port := readyServer(t)
		spec := mgrSpec(func(s *domain.RunSpec) { s.Port = &port })

		start := time.Now()
		w := postJSON(t, e, "/api/runs", spec)
		elapsed := time.Since(start)
		if w.Code != http.StatusAccepted {
			t.Fatalf("status = %d, want 202 while the build is pending (%q)", w.Code, w.Body.String())
		}
		if elapsed >= 100*time.Millisecond {
			t.Errorf("POST /api/runs took %v, want <100ms with BuildImage blocked", elapsed)
		}
		var body struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || body.ID == "" {
			t.Fatalf("body %q is not {\"id\": ...}: %v", w.Body.String(), err)
		}
		id := body.ID
		// Registered first → runs last: stop the run after the release.
		cleanupRun(t, e, id)
		t.Cleanup(release)

		// The run is parked in the build and still reports launching.
		st := getRun(t, e, id)
		if st.State != "launching" {
			t.Errorf("state = %q, want launching while the build is blocked", st.State)
		}

		// Releasing the build carries the run all the way to ready.
		release()
		pollRunState(t, e, id, "ready", 5*time.Second)
	})

	t.Run("build failure fails the run, not the POST", func(t *testing.T) {
		setReadiness(t)
		a := newMgrAdapter()
		a.imageExists = false
		a.buildErr = errors.New("docker build failed: no space left on device")
		e, _ := newRunsFixture(t, a)
		port := readyServer(t)

		w := postJSON(t, e, "/api/runs", mgrSpec(func(s *domain.RunSpec) { s.Port = &port }))
		if w.Code != http.StatusAccepted {
			t.Fatalf("status = %d, want 202 (build errors surface via polling, never as HTTP 500) (%q)",
				w.Code, w.Body.String())
		}
		var body struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || body.ID == "" {
			t.Fatalf("body %q is not {\"id\": ...}: %v", w.Body.String(), err)
		}
		st := pollRunState(t, e, body.ID, "failed", 5*time.Second)
		if !strings.Contains(st.Error, "no space left on device") {
			t.Errorf("error = %q, want the build failure", st.Error)
		}
		if st.ExitCode != nil {
			t.Errorf("exit_code = %v on a failed build, want unset", *st.ExitCode)
		}
	})
}

func TestMonitorReportResolvedPathOutsideMonitorDir(t *testing.T) {
	base := state.FromBaseDir(t.TempDir())
	runs := NewRunManager(newMgrAdapter(), base, imageprofile.NewStore(base))
	runID := "run-path-test"
	container := "container-path-test"
	monDir := filepath.Join(base.StateDir(), "monitor", container)
	if err := os.MkdirAll(monDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeJSONFile(t, filepath.Join(base.StateDir(), "runs", runID+".json"), run.RunIndex{
		SchemaVersion: 1,
		RunID:         runID,
		ContainerName: container,
		MonitorDir:    monDir,
		CreatedAt:     time.Now().UTC().Format(time.RFC3339Nano),
	})

	// Create enriched report
	enrichedDir := filepath.Join(base.StateDir(), "monitor-reports")
	if err := os.MkdirAll(enrichedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeJSONFile(t, filepath.Join(enrichedDir, container+".json"), map[string]any{"schemaVersion": 2})

	path, err := runs.MonitorReport(runID)
	if err != nil {
		t.Fatalf("MonitorReport error: %v", err)
	}

	wantPrefix := filepath.Join(base.StateDir(), "monitor-reports")
	if !strings.HasPrefix(path, wantPrefix) {
		t.Fatalf("resolved report path = %q, want under %q (outside monitor dir)", path, wantPrefix)
	}
	if strings.Contains(path, filepath.Join("monitor", container)) {
		t.Fatalf("resolved report path = %q erroneously falls under monitor dir", path)
	}
}

func TestRunManager_BuildingStateAndLog(t *testing.T) {
	setReadiness(t)
	port := readyServer(t)
	a := newMgrAdapter()
	a.mu.Lock()
	a.imageExists = false
	a.buildOutput = "step 1\nstep 2\n"
	a.buildGate = make(chan struct{})
	a.mu.Unlock()
	e, m := newRunsFixture(t, a)

	id := startRun(t, e, mgrSpec(func(s *domain.RunSpec) { s.Port = &port }))
	pollRunState(t, e, id, "building", 2*time.Second)
	st, _ := m.Get(id)
	if st.Image == "" {
		t.Fatal("expected image tag during building")
	}
	data, start, next, truncated, ok := m.BuildLog(id, 0)
	if !ok || truncated || start != 0 || next == 0 || !strings.Contains(string(data), "step 1") {
		t.Fatalf("build log: ok=%v truncated=%v start=%d next=%d data=%q", ok, truncated, start, next, string(data))
	}
	a.mu.Lock()
	close(a.buildGate)
	a.buildGate = nil
	a.mu.Unlock()
	pollRunState(t, e, id, "ready", 5*time.Second)
	data, _, _, _, ok = m.BuildLog(id, 0)
	if !ok || !strings.Contains(string(data), "step 2") {
		t.Fatalf("log after ready: ok=%v data=%q", ok, string(data))
	}
}

func TestRunManager_BuildFailureKeepsLog(t *testing.T) {
	a := newMgrAdapter()
	a.mu.Lock()
	a.imageExists = false
	a.buildOutput = "partial\n"
	a.buildErr = errors.New("boom")
	a.mu.Unlock()
	_, m := newRunsFixture(t, a)

	id, err := m.Start(mgrSpec(nil))
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		st, ok := m.Get(id)
		if ok && st.State == "failed" {
			if !strings.Contains(st.Error, "boom") {
				t.Fatalf("error=%q", st.Error)
			}
			data, _, _, _, ok := m.BuildLog(id, 0)
			if !ok || !strings.Contains(string(data), "partial") {
				t.Fatalf("log: ok=%v data=%q", ok, string(data))
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	st, _ := m.Get(id)
	t.Fatalf("state=%s err=%s", st.State, st.Error)
}

func TestRunManager_NoBuildSkipsBuilding(t *testing.T) {
	setReadiness(t)
	port := readyServer(t)
	a := newMgrAdapter()
	e, m := newRunsFixture(t, a)
	id := startRun(t, e, mgrSpec(func(s *domain.RunSpec) { s.Port = &port }))
	pollRunState(t, e, id, "ready", 5*time.Second)
	st, _ := m.Get(id)
	if st.Image != "" {
		t.Fatalf("unexpected image tag %q when no build ran", st.Image)
	}
	data, _, next, _, ok := m.BuildLog(id, 0)
	if !ok || next != 0 || len(data) != 0 {
		t.Fatalf("unexpected build log: ok=%v next=%d data=%q", ok, next, string(data))
	}
}
