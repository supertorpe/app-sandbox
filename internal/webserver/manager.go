package webserver

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"app-sandbox/internal/docker"
	"app-sandbox/internal/domain"
	"app-sandbox/internal/imageprofile"
	"app-sandbox/internal/monitoranalysis"
	"app-sandbox/internal/run"
	"app-sandbox/internal/state"
)

// finishedRetention is how long terminal runs stay queryable after they end
// (spec §7.4: "finished runs remain queryable for 5 minutes after exit").
const finishedRetention = 5 * time.Minute

// Sentinel control errors, mapped onto the API envelope by the routes.
var (
	ErrNotFound        = errors.New("run not found")
	ErrAlreadyFinished = errors.New("run already finished")
	ErrControlPending  = errors.New("run control already pending")
)

// RunState is the pollable state of one dashboard-launched run — the body
// of GET /api/runs and GET /api/runs/:id.
//
// State machine (the transitions the API exposes):
//
//	launching ──novnc_url──▶ ready ──stop / container exit──▶ finished
//	    │                    └──detach──────────────────────▶ detached
//	    └──build or supervised error─────────────────────────▶ failed
//
// `ready` is the steady state while the container is up: a run stays ready
// until a terminal transition, so a 500 ms poller always observes the
// readiness flip (parity with the Rust GUI's UrlReady → RunFinished events,
// which had no separate "running" state either). ContainerName is filled
// only from Supervised's Outcome at completion — the name is generated
// inside Supervised and not exposed mid-run — so it is empty before a
// terminal state.
type RunState struct {
	ID            string     `json:"id"`
	State         string     `json:"state"` // launching|building|ready|failed|finished|detached
	Image         string     `json:"image,omitempty"`
	StartedAt     *time.Time `json:"started_at,omitempty"`
	FinishedAt    *time.Time `json:"finished_at,omitempty"`
	NovncURL      string     `json:"novnc_url,omitempty"`
	ContainerName string     `json:"container_name,omitempty"`
	ExitCode      *int       `json:"exit_code,omitempty"`
	Error         string     `json:"error,omitempty"`
}

// RunManager owns dashboard-launched runs (spec §7.3, port of the GUI's
// jobs.rs): one goroutine per run, a mutex-guarded registry, and a control
// channel carrying Stop/Detach into run.Supervised. Any number of runs may
// be active at once — there is deliberately no busy/409 guard.
//
// The manager never cancels a run's context: dashboard runs outlive HTTP
// shutdown (spec §7.3 process-exit semantics) and end only via Stop, Detach,
// container exit, or failure. Tests stop their runs instead of relying on a
// shutdown hook.
type RunManager struct {
	mu         sync.Mutex
	runs       map[string]*runEntry
	seq        uint64
	a          docker.Adapter
	paths      state.Paths
	imageStore *imageprofile.Store

	// Now is the clock; tests inject a fake one to exercise the 5-minute
	// retention without sleeping. Set it before the first Start.
	Now func() time.Time
}

// runEntry is one registry row: the state and the run's control channel.
type runEntry struct {
	st       RunState
	control  chan run.ControlEvent
	buildLog *runBuildLog
}

// NewRunManager builds a manager over the adapter (image/container work)
// and paths (cache dir for builds, state dir for audit records).
func NewRunManager(a docker.Adapter, p state.Paths, imageStore *imageprofile.Store) *RunManager {
	return &RunManager{
		runs:       make(map[string]*runEntry),
		a:          a,
		paths:      p,
		imageStore: imageStore,
		Now:        time.Now,
	}
}

// Start validates spec synchronously — an invalid spec returns an error
// before any goroutine, id, or docker call exists (the route turns it into
// 400) — then registers the run as `launching` and spawns its goroutine.
// The image build and the readiness probe run inside the goroutine, so the
// caller (and the 202 response) never wait on docker.
func (m *RunManager) Start(spec domain.RunSpec) (string, error) {
	validated, err := spec.Validate()
	if err != nil {
		return "", err
	}

	m.mu.Lock()
	m.seq++
	id := fmt.Sprintf("run-%d-%s", m.seq, randID())
	started := m.Now()
	entry := &runEntry{
		st:       RunState{ID: id, State: "launching", StartedAt: &started},
		control:  make(chan run.ControlEvent, 1),
		buildLog: newRunBuildLog(defaultBuildLogCap),
	}
	m.runs[id] = entry
	m.mu.Unlock()

	go m.execute(id, validated, entry.control, make(chan string, 1))
	return id, nil
}

// execute is the goroutine behind one run: ensure the image, then hand off
// to run.Supervised and translate its outcome onto the RunState. The image
// build happens here, never in Start, so a slow docker build cannot delay
// the 202 and a build failure lands as run state `failed`.
func (m *RunManager) execute(id string, spec *domain.ValidatedRunSpec, control chan run.ControlEvent, urlCh chan string) {
	// A spec may pin its own daemon (for example a kata daemon); without one
	// the manager's injected adapter stays authoritative, which also keeps
	// tests and alternative adapters in the picture.
	a := m.a
	if spec.Spec.DockerHost != nil {
		a = docker.CLIAdapter{DockerHost: *spec.Spec.DockerHost}
	}
	var rep *docker.BuildReporter
	m.mu.Lock()
	if e, ok := m.runs[id]; ok && e.buildLog != nil {
		rep = &docker.BuildReporter{
			Started: func(tag string) { m.markBuilding(id, tag) },
			Output:  e.buildLog,
		}
	}
	m.mu.Unlock()
	image, err := docker.ResolveImage(a, m.imageStore, &spec.Spec, m.paths.CacheDir(), rep)
	if err != nil {
		m.fail(id, err)
		return
	}
	m.markLaunching(id)

	// The URL watcher applies the launching→ready flip as soon as Supervised
	// reports the noVNC URL. The channel is buffered — Supervised must never
	// block on it — and is closed below so this goroutine always exits, URL
	// or no URL.
	go func() {
		if u, ok := <-urlCh; ok {
			m.markReady(id, u)
		}
	}()

	stateDir := m.paths.StateDir()
	outcome, err := run.Supervised(context.Background(), run.Options{
		Adapter:  a,
		Spec:     spec,
		Image:    image,
		StateDir: &stateDir,
		RunID:    id,
		Control:  control,
		URL:      urlCh,
		// Output is swallowed: the dashboard reads container logs through
		// the sessions API, so there is nothing to retain here.
		Stdout: io.Discard,
		Stderr: io.Discard,
	})
	close(urlCh)

	switch {
	case err != nil:
		m.fail(id, err)
	case outcome.Detached:
		m.settle(id, "detached", outcome, nil)
	default:
		code := outcome.ExitCode
		m.settle(id, "finished", outcome, &code)
	}
}

// Stop asks the run to stop: ControlStop into the run's channel, which
// Supervised answers by stopping the container, waiting for its exit code,
// and finalizing (state → finished + exit_code).
func (m *RunManager) Stop(id string) error { return m.signal(id, run.ControlStop) }

// Detach asks the run to detach: ControlDetach leaves the container running
// and skips finalize entirely — no stop, no rm — → state detached.
func (m *RunManager) Detach(id string) error { return m.signal(id, run.ControlDetach) }

// signal queues ev for the run. ErrNotFound for an unknown id,
// ErrAlreadyFinished for a terminal one — the API's only 409. A duplicate
// event on a live run is dropped (one is already pending), never a busy
// error: any number of runs may be active (spec §7.3).
func (m *RunManager) signal(id string, ev run.ControlEvent) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.runs[id]
	if !ok {
		return ErrNotFound
	}
	if terminalState(e.st.State) {
		return ErrAlreadyFinished
	}
	select {
	case e.control <- ev:
		return nil
	default:
		return ErrControlPending
	}
}

// Get returns the run's state, first pruning terminal runs past
// finishedRetention. A pruned (or unknown) id reports ok=false.
func (m *RunManager) Get(id string) (RunState, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pruneLocked()
	e, ok := m.runs[id]
	if !ok {
		return RunState{}, false
	}
	return e.st, true
}

// List returns every retained run, oldest first.
func (m *RunManager) List() []RunState {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pruneLocked()
	out := make([]RunState, 0, len(m.runs))
	for _, e := range m.runs {
		out = append(out, e.st)
	}
	sort.Slice(out, func(i, j int) bool {
		ti, tj := out[i].StartedAt, out[j].StartedAt
		if ti != nil && tj != nil && !ti.Equal(*tj) {
			return ti.Before(*tj)
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// ActiveCount is the number of runs that have not reached a terminal state
// (launching or ready) — GET /api/status's active_runs.
func (m *RunManager) ActiveCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pruneLocked()
	n := 0
	for _, e := range m.runs {
		if !terminalState(e.st.State) {
			n++
		}
	}
	return n
}

// Preview validates spec and computes the dangerous-condition warnings
// without touching docker or the registry — the side-effect-free twin of
// Start behind POST /api/runs/preview.
func (m *RunManager) Preview(spec domain.RunSpec) (valid bool, errs, warnings []string) {
	errs = make([]string, 0)
	warnings = make([]string, 0)
	if _, err := spec.Validate(); err != nil {
		errs = append(errs, err.Error())
	} else {
		valid = true
	}
	warnings = append(warnings, domain.DangerousWarnings(&spec)...)
	return valid, errs, warnings
}

// fail records a terminal failure (image build or Supervised error).
func (m *RunManager) fail(id string, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.runs[id]
	if !ok || terminalState(e.st.State) {
		return
	}
	now := m.Now()
	e.st.State = "failed"
	e.st.Error = err.Error()
	e.st.FinishedAt = &now
}

// settle records a terminal outcome from Supervised: the container name is
// known only here (Supervised generates it internally and returns it with
// the outcome), so it stays empty on every earlier state. exitCode is nil
// for a detached run — its container is still running.
func (m *RunManager) settle(id, next string, outcome *run.Outcome, exitCode *int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.runs[id]
	if !ok || terminalState(e.st.State) {
		return
	}
	now := m.Now()
	e.st.State = next
	e.st.ContainerName = outcome.ContainerName
	e.st.ExitCode = exitCode
	e.st.FinishedAt = &now
}

// markReady applies the launching/building→ready flip with the noVNC URL. A
// run that reached a terminal state first keeps the URL but not the state flip.
func (m *RunManager) markReady(id, url string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.runs[id]
	if !ok {
		return
	}
	if e.st.NovncURL == "" {
		e.st.NovncURL = url
	}
	if e.st.State == "launching" || e.st.State == "building" {
		e.st.State = "ready"
	}
}

// markBuilding flips the run into the building phase and records the image
// tag. A terminal run is never moved back.
func (m *RunManager) markBuilding(id, image string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.runs[id]
	if !ok || terminalState(e.st.State) {
		return
	}
	e.st.State = "building"
	e.st.Image = image
}

// markLaunching flips a building run back to launching after the image build
// completes. Runs in any other state are left untouched.
func (m *RunManager) markLaunching(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.runs[id]
	if !ok || e.st.State != "building" {
		return
	}
	e.st.State = "launching"
}

// BuildLog returns the buffered image-build output for a run.
func (m *RunManager) BuildLog(id string, offset int64) (data []byte, start, next int64, truncated bool, ok bool) {
	m.mu.Lock()
	m.pruneLocked()
	e, exists := m.runs[id]
	m.mu.Unlock()
	if !exists || e.buildLog == nil {
		return nil, 0, 0, false, false
	}
	data, start, next, truncated = e.buildLog.Read(offset)
	return data, start, next, truncated, true
}

// pruneLocked drops terminal runs older than finishedRetention. Callers
// hold m.mu.
func (m *RunManager) pruneLocked() {
	now := m.Now()
	for id, e := range m.runs {
		if terminalState(e.st.State) && e.st.FinishedAt != nil &&
			now.Sub(*e.st.FinishedAt) >= finishedRetention {
			delete(m.runs, id)
		}
	}
}

// terminalState reports whether s ends a run's lifecycle.
func terminalState(s string) bool {
	switch s {
	case "finished", "failed", "detached":
		return true
	}
	return false
}

// ErrMonitorNotFound is returned when a run/session monitor report or raw file
// is missing or not resolvable.
var ErrMonitorNotFound = errors.New("monitor not found")

var allowedMonitorRawFiles = map[string]string{
	"monitor-report.json": "application/json; charset=utf-8",
	"events.jsonl":        "application/x-ndjson; charset=utf-8",
	"fs.trace":            "application/octet-stream",
}

func (m *RunManager) runIndexPath(runID string) (string, error) {
	name := filepath.Base(strings.TrimSpace(runID))
	if name == "" || name == "." || name != runID || strings.Contains(runID, string(filepath.Separator)) {
		return "", ErrMonitorNotFound
	}
	path := filepath.Join(m.paths.StateDir(), "runs", name+".json")
	path = filepath.Clean(path)
	base := filepath.Clean(filepath.Join(m.paths.StateDir(), "runs")) + string(filepath.Separator)
	if !strings.HasPrefix(path, base) {
		return "", ErrMonitorNotFound
	}
	return path, nil
}

func (m *RunManager) readRunIndex(runID string) (run.RunIndex, error) {
	path, err := m.runIndexPath(runID)
	if err != nil {
		return run.RunIndex{}, err
	}
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return run.RunIndex{}, ErrMonitorNotFound
		}
		return run.RunIndex{}, err
	}
	var idx run.RunIndex
	if err := json.Unmarshal(b, &idx); err != nil {
		return run.RunIndex{}, err
	}
	if strings.TrimSpace(idx.ContainerName) == "" && strings.TrimSpace(idx.MonitorDir) == "" {
		return run.RunIndex{}, ErrMonitorNotFound
	}
	return idx, nil
}

const monitorRefreshInterval = 5 * time.Second

func (m *RunManager) maybeRefreshEnrichedReport(idx run.RunIndex) {
	monDir, err := m.resolveMonitorDir(idx.MonitorDir, idx.ContainerName)
	if err != nil {
		return
	}
	enrichedPath, err := m.enrichedMonitorReportPath(idx.ContainerName)
	if err != nil {
		return
	}
	refreshEnrichedMonitorReport(monDir, enrichedPath, idx.ContainerName, monitorRefreshInterval)
}

// refreshEnrichedMonitorReport performs a bounded, best-effort finalization from
// raw collector artifacts into the host-controlled enriched report path. It skips
// when the monitor dir is missing, the raw collector report is not ready yet, the
// enriched report is newer than maxAge, or a recent refresh attempt already ran
// (bounds retries when finalization fails or produces no enriched output). Errors
// are intentionally ignored so reads fall back to existing report behavior.
func refreshEnrichedMonitorReport(monitorDir, enrichedPath, containerName string, maxAge time.Duration) {
	st, err := os.Stat(monitorDir)
	if err != nil || !st.IsDir() {
		return
	}
	// Avoid publishing a transient "missing collector report" enriched error when
	// the monitor dir exists but the collector hasn't written monitor-report.json yet.
	reportPath := filepath.Join(monitorDir, "monitor-report.json")
	if _, err := os.Stat(reportPath); err != nil {
		return
	}
	if info, err := os.Stat(enrichedPath); err == nil {
		if time.Since(info.ModTime()) < maxAge {
			return
		}
	}
	attemptPath := filepath.Join(monitorDir, ".enrich-refresh-attempt")
	if info, err := os.Stat(attemptPath); err == nil {
		if time.Since(info.ModTime()) < maxAge {
			return
		}
	}
	// Record the attempt before finalizing so failed/empty-output refreshes are bounded.
	if err := os.WriteFile(attemptPath, []byte(time.Now().UTC().Format(time.RFC3339Nano)), 0o644); err != nil {
		// If we cannot record the attempt, still try once best-effort.
		_, _ = monitoranalysis.Finalize(monitorDir, enrichedPath, monitoranalysis.FinalizeOptions{ContainerName: containerName})
		return
	}
	_, _ = monitoranalysis.Finalize(monitorDir, enrichedPath, monitoranalysis.FinalizeOptions{
		ContainerName: containerName,
	})
}

// MonitorReport returns the path to monitor-report.json for the run, resolved
// via the persisted run index. It prefers a host-controlled enriched report
// when present, else falls back to the legacy collector report in the monitor dir.
func (m *RunManager) MonitorReport(runID string) (string, error) {
	idx, err := m.readRunIndex(runID)
	if err != nil {
		return "", err
	}

	// Bounded best-effort refresh for active/detached runs (also safe for finished runs).
	m.maybeRefreshEnrichedReport(idx)

	// 1. Prefer host-owned enriched report.
	enrichedPath, err := m.enrichedMonitorReportPath(idx.ContainerName)
	if err == nil {
		if _, err := os.Stat(enrichedPath); err == nil {
			return enrichedPath, nil
		}
	}

	// 2. Fall back to legacy.
	monDir, err := m.resolveMonitorDir(idx.MonitorDir, idx.ContainerName)
	if err != nil {
		return "", err
	}
	path := filepath.Clean(filepath.Join(monDir, "monitor-report.json"))
	if !strings.HasPrefix(path, monDir+string(filepath.Separator)) {
		return "", ErrMonitorNotFound
	}
	return path, nil
}

// enrichedMonitorReportPath resolves to a host-controlled location outside the mounted monitor dir.
func (m *RunManager) enrichedMonitorReportPath(containerName string) (string, error) {
	name := filepath.Base(strings.TrimSpace(containerName))
	if name == "" || name == "." || name != strings.TrimSpace(containerName) || strings.Contains(name, string(filepath.Separator)) {
		return "", ErrMonitorNotFound
	}
	// Use stateDir/monitor-reports/<safe container name>.json
	path := filepath.Join(m.paths.StateDir(), "monitor-reports", name+".json")
	return path, nil
}

// ReadMonitorReport reads the monitor-report.json for the run.
func (m *RunManager) ReadMonitorReport(runID string) ([]byte, error) {
	path, err := m.MonitorReport(runID)
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, ErrMonitorNotFound
		}
		return nil, err
	}
	return b, nil
}

// ReadMonitorRaw reads an allowed raw monitor file for the run.
func (m *RunManager) ReadMonitorRaw(runID, file string) ([]byte, string, error) {
	contentType, ok := allowedMonitorRawFiles[file]
	if !ok || filepath.Base(file) != file || strings.Contains(file, string(filepath.Separator)) {
		return nil, "", ErrMonitorNotFound
	}
	idx, err := m.readRunIndex(runID)
	if err != nil {
		return nil, "", err
	}
	monDir, err := m.resolveMonitorDir(idx.MonitorDir, idx.ContainerName)
	if err != nil {
		return nil, "", err
	}
	path := filepath.Clean(filepath.Join(monDir, file))
	if !strings.HasPrefix(path, monDir+string(filepath.Separator)) {
		return nil, "", ErrMonitorNotFound
	}
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, "", ErrMonitorNotFound
		}
		return nil, "", err
	}
	return b, contentType, nil
}

func (m *RunManager) resolveMonitorDir(monitorDir, containerName string) (string, error) {
	base := filepath.Clean(filepath.Join(m.paths.StateDir(), "monitor")) + string(filepath.Separator)
	candidate := strings.TrimSpace(monitorDir)
	if candidate == "" {
		name := filepath.Base(strings.TrimSpace(containerName))
		if name == "" || name == "." || name != strings.TrimSpace(containerName) {
			return "", ErrMonitorNotFound
		}
		candidate = filepath.Join(m.paths.StateDir(), "monitor", name)
	}
	candidate = filepath.Clean(candidate)
	if !strings.HasPrefix(candidate, base) && candidate != filepath.Clean(filepath.Join(m.paths.StateDir(), "monitor")) {
		return "", ErrMonitorNotFound
	}
	// Ensure it is inside monitor base (not the base itself).
	if !strings.HasPrefix(candidate+string(filepath.Separator), base) {
		return "", ErrMonitorNotFound
	}
	return candidate, nil
}

// ListRunHistory returns persisted run indexes newest-first.
func (m *RunManager) ListRunHistory() ([]run.RunIndex, error) {
	dir := filepath.Join(m.paths.StateDir(), "runs")
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return []run.RunIndex{}, nil
		}
		return nil, err
	}
	out := make([]run.RunIndex, 0, len(entries))
	for _, ent := range entries {
		if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".json") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, ent.Name()))
		if err != nil {
			continue
		}
		var idx run.RunIndex
		if err := json.Unmarshal(b, &idx); err != nil {
			continue
		}
		out = append(out, idx)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt != out[j].CreatedAt {
			return out[i].CreatedAt > out[j].CreatedAt
		}
		return out[i].RunID > out[j].RunID
	})
	return out, nil
}

func maybeRefreshSessionEnrichedReport(stateDir, name string) {
	name = strings.TrimSpace(name)
	if name == "" || filepath.Base(name) != name || strings.Contains(name, string(filepath.Separator)) {
		return
	}
	monDir := filepath.Clean(filepath.Join(stateDir, "monitor", name))
	base := filepath.Clean(filepath.Join(stateDir, "monitor")) + string(filepath.Separator)
	if !strings.HasPrefix(monDir+string(filepath.Separator), base) {
		return
	}
	enrichedPath := filepath.Join(stateDir, "monitor-reports", name+".json")
	refreshEnrichedMonitorReport(monDir, enrichedPath, name, monitorRefreshInterval)
}

// ReadSessionMonitorReport reads monitor-report.json for a container name.
func ReadSessionMonitorReport(stateDir, name string) ([]byte, error) {
	name = strings.TrimSpace(name)
	if name == "" || filepath.Base(name) != name || strings.Contains(name, string(filepath.Separator)) {
		return nil, ErrMonitorNotFound
	}
	maybeRefreshSessionEnrichedReport(stateDir, name)
	// 1. Prefer host-owned enriched report.
	enrichedPath := filepath.Join(stateDir, "monitor-reports", name+".json")
	if b, err := os.ReadFile(enrichedPath); err == nil {
		return b, nil
	}

	// 2. Fall back to legacy.
	base := filepath.Clean(filepath.Join(stateDir, "monitor")) + string(filepath.Separator)
	path := filepath.Clean(filepath.Join(stateDir, "monitor", name, "monitor-report.json"))
	if !strings.HasPrefix(path, base) {
		return nil, ErrMonitorNotFound
	}
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, ErrMonitorNotFound
		}
		return nil, err
	}
	return b, nil
}

// ReadSessionMonitorRaw reads an allowed raw monitor file for a container name.
func ReadSessionMonitorRaw(stateDir, name, file string) ([]byte, string, error) {
	name = strings.TrimSpace(name)
	if name == "" || filepath.Base(name) != name || strings.Contains(name, string(filepath.Separator)) {
		return nil, "", ErrMonitorNotFound
	}
	contentType, ok := allowedMonitorRawFiles[file]
	if !ok || filepath.Base(file) != file || strings.Contains(file, string(filepath.Separator)) {
		return nil, "", ErrMonitorNotFound
	}
	base := filepath.Clean(filepath.Join(stateDir, "monitor")) + string(filepath.Separator)
	path := filepath.Clean(filepath.Join(stateDir, "monitor", name, file))
	if !strings.HasPrefix(path, base) {
		return nil, "", ErrMonitorNotFound
	}
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, "", ErrMonitorNotFound
		}
		return nil, "", err
	}
	return b, contentType, nil
}

// randID is the random half of the "run-<n>-<rand>" id (2 bytes → 4 hex).
func randID() string {
	var b [2]byte
	_, _ = rand.Read(b[:]) // crypto/rand never fails on supported Go
	return hex.EncodeToString(b[:])
}
