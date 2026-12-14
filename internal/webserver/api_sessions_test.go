package webserver

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"app-sandbox/internal/session"
)

// ---------------------------------------------------------------------------
// fake adapter for the sessions API
// ---------------------------------------------------------------------------

// sessAdapter extends the canned fakeAdapter with the session endpoints'
// surface: canned ps/inspect/port output, call recording, and a LogsStream
// that can be gated and observed through the request context.
type sessAdapter struct {
	*fakeAdapter
	psOut      string
	inspectOut string
	portOut    string
	stopped    []string
	removed    []rmCall
	ports      []portCall
	logs       []logCall
	logLines   []string
	logGate    chan struct{} // non-nil: second and later lines wait for it
	logDone    chan struct{} // closed when a gated LogsStream sees ctx.Done
}

type rmCall struct {
	name  string
	force bool
}
type portCall struct {
	name string
	port int
}
type logCall struct {
	name   string
	tail   int
	follow bool
}

func newSessAdapter() *sessAdapter {
	return &sessAdapter{fakeAdapter: &fakeAdapter{}}
}

func (a *sessAdapter) PsManaged(string) (string, error) { return a.psOut, nil }

func (a *sessAdapter) Port(name string, port int) (string, error) {
	a.ports = append(a.ports, portCall{name: name, port: port})
	return a.portOut, nil
}

func (a *sessAdapter) Inspect(string) (string, error) { return a.inspectOut, nil }

func (a *sessAdapter) Stop(name string) error {
	a.stopped = append(a.stopped, name)
	return nil
}

func (a *sessAdapter) Rm(name string, force bool) error {
	a.removed = append(a.removed, rmCall{name: name, force: force})
	return nil
}

// LogsStream records the call, writes each canned line (gated after the
// first so the test can observe one chunk at a time), and — when gated —
// blocks until the request context is cancelled, closing logDone: the same
// contract exec.CommandContext gives `docker logs -f` on client disconnect.
func (a *sessAdapter) LogsStream(ctx context.Context, id string, tail int, follow bool, w io.Writer) error {
	a.logs = append(a.logs, logCall{name: id, tail: tail, follow: follow})
	for i, line := range a.logLines {
		if i > 0 && a.logGate != nil {
			<-a.logGate
		}
		if _, err := io.WriteString(w, line); err != nil {
			return err
		}
	}
	if a.logGate != nil {
		<-ctx.Done()
		if a.logDone != nil {
			close(a.logDone)
		}
		return ctx.Err()
	}
	return nil
}

// ---------------------------------------------------------------------------
// list
// ---------------------------------------------------------------------------

// TestSessionsList: GET /api/sessions returns exactly session.List's rows
// (same adapter, same parse), as a JSON array keyed by SessionRow's Go
// field names (no json tags on the struct — same passthrough rule as the
// configs API).
func TestSessionsList(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir()) // hermetic URL resolution
	ps := "box1\trunning\tmyapp\tdefault\t2026-12-09T00:00:00Z\n" +
		"box2\tExited (0) 2 minutes ago\t-\t-\t-\n"
	a := newSessAdapter()
	a.psOut = ps
	e, _ := newEngine(t, a)

	w := do(e, apiReq(http.MethodGet, "/api/sessions", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%q)", w.Code, w.Body.String())
	}
	var rows []session.SessionRow
	if err := json.Unmarshal(w.Body.Bytes(), &rows); err != nil {
		t.Fatalf("decoding %q: %v", w.Body.String(), err)
	}
	want, err := session.List(a, "")
	if err != nil {
		t.Fatalf("session.List: %v", err)
	}
	if !reflect.DeepEqual(rows, want) {
		t.Errorf("rows = %+v\nwant %+v", rows, want)
	}
	// Pin the JSON key shape the dashboard will consume.
	for _, key := range []string{`"Name"`, `"Status"`, `"App"`, `"Profile"`, `"Created"`, `"URL"`} {
		if !strings.Contains(w.Body.String(), key) {
			t.Errorf("body %q misses key %s", w.Body.String(), key)
		}
	}
}

// TestSessionsListEmpty: no managed containers → `[]`, never null.
func TestSessionsListEmpty(t *testing.T) {
	e, _ := newEngine(t, newSessAdapter())
	w := do(e, apiReq(http.MethodGet, "/api/sessions", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%q)", w.Code, w.Body.String())
	}
	if got := strings.TrimSpace(w.Body.String()); got != "[]" {
		t.Fatalf("body = %q, want []", got)
	}
}

// TestSessionsListDockerDown: a failing Version() surfaces as the JSON
// error envelope, not a panic or a 200 with null.
func TestSessionsListDockerDown(t *testing.T) {
	a := newSessAdapter()
	a.versionErr = errors.New("docker is required")
	e, _ := newEngine(t, a)

	w := do(e, apiReq(http.MethodGet, "/api/sessions", nil))
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500 (%q)", w.Code, w.Body.String())
	}
	if got := decodeEnvelope(t, w).Code; got != "session_list_failed" {
		t.Errorf("code = %q, want session_list_failed", got)
	}
}

// ---------------------------------------------------------------------------
// stop / rm / open / inspect
// ---------------------------------------------------------------------------

// TestSessionsStopAndRm: both controls reach the adapter with the right
// arguments (force=1 only when asked) and answer {ok:true}.
func TestSessionsStopAndRm(t *testing.T) {
	a := newSessAdapter()
	e, _ := newEngine(t, a)

	w := do(e, apiReq(http.MethodPost, "/api/sessions/box/stop", nil))
	if w.Code != http.StatusOK || w.Body.String() != `{"ok":true}` {
		t.Fatalf("stop = %d %q, want 200 {\"ok\":true}", w.Code, w.Body.String())
	}
	if !reflect.DeepEqual(a.stopped, []string{"box"}) {
		t.Errorf("stopped = %v, want [box]", a.stopped)
	}

	w = do(e, apiReq(http.MethodDelete, "/api/sessions/box?force=1", nil))
	if w.Code != http.StatusOK || w.Body.String() != `{"ok":true}` {
		t.Fatalf("force rm = %d %q, want 200 {\"ok\":true}", w.Code, w.Body.String())
	}
	w = do(e, apiReq(http.MethodDelete, "/api/sessions/box2", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("rm = %d %q, want 200", w.Code, w.Body.String())
	}
	want := []rmCall{{name: "box", force: true}, {name: "box2", force: false}}
	if !reflect.DeepEqual(a.removed, want) {
		t.Errorf("removed = %+v, want %+v", a.removed, want)
	}
}

// TestSessionsOpen: resolves the 6080 mapping into the noVNC URL and
// answers {url} — the response is the only side effect; no browser is
// spawned server-side (the dashboard calls window.open itself).
func TestSessionsOpen(t *testing.T) {
	a := newSessAdapter()
	a.portOut = "0.0.0.0:42069\n"
	e, _ := newEngine(t, a)

	w := do(e, apiReq(http.MethodPost, "/api/sessions/box/open", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%q)", w.Code, w.Body.String())
	}
	var body struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("decoding %q: %v", w.Body.String(), err)
	}
	want := "http://127.0.0.1:42069/vnc.html?autoconnect=true&resize=remote&path=websockify"
	if body.URL != want {
		t.Errorf("url = %q, want %q", body.URL, want)
	}
	if !reflect.DeepEqual(a.ports, []portCall{{name: "box", port: 6080}}) {
		t.Errorf("ports = %+v, want [{box 6080}]", a.ports)
	}
}

// TestSessionsInspect: serves session.Inspect's redacted output — Env
// values never reach the client — typed as JSON when it is JSON.
func TestSessionsInspect(t *testing.T) {
	a := newSessAdapter()
	a.inspectOut = `[{"Config":{"Env":["SECRET=hunter2","PATH=/bin"]}}]`
	e, _ := newEngine(t, a)

	w := do(e, apiReq(http.MethodGet, "/api/sessions/box/inspect", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%q)", w.Code, w.Body.String())
	}
	if ct := w.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Errorf("content-type = %q, want application/json", ct)
	}
	body := w.Body.String()
	if strings.Contains(body, "hunter2") {
		t.Errorf("body leaks an env value: %s", body)
	}
	if !strings.Contains(body, "SECRET=<redacted>") {
		t.Errorf("body misses redaction: %s", body)
	}
}

// ---------------------------------------------------------------------------
// audit
// ---------------------------------------------------------------------------

// TestSessionsAudit: serves the record run.Supervised wrote to
// state/audit/<name>.json byte-for-byte, and answers 404 audit_not_found
// when no record exists.
func TestSessionsAudit(t *testing.T) {
	e, deps := newEngine(t, &fakeAdapter{})
	fixture := "{\n  \"schemaVersion\": 1,\n  \"containerName\": \"box\"\n}"
	dir := filepath.Join(deps.Paths.StateDir(), "audit")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir audit: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "box.json"), []byte(fixture), 0o644); err != nil {
		t.Fatalf("writing fixture: %v", err)
	}

	w := do(e, apiReq(http.MethodGet, "/api/sessions/box/audit", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%q)", w.Code, w.Body.String())
	}
	if ct := w.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Errorf("content-type = %q, want application/json", ct)
	}
	if w.Body.String() != fixture {
		t.Errorf("body = %q, want fixture %q", w.Body.String(), fixture)
	}

	w = do(e, apiReq(http.MethodGet, "/api/sessions/ghost/audit", nil))
	if w.Code != http.StatusNotFound {
		t.Fatalf("missing audit status = %d, want 404 (%q)", w.Code, w.Body.String())
	}
	if got := decodeEnvelope(t, w).Code; got != "audit_not_found" {
		t.Errorf("code = %q, want audit_not_found", got)
	}
}

// ---------------------------------------------------------------------------
// logs
// ---------------------------------------------------------------------------

// TestSessionsLogs: non-follow streams the whole body with the CLI's
// defaults (tail 200, no follow); explicit query values are honored; a
// docker failure before any byte is written stays a JSON envelope.
func TestSessionsLogs(t *testing.T) {
	t.Run("defaults", func(t *testing.T) {
		a := newSessAdapter()
		a.logLines = []string{"one\n", "two\n"}
		e, _ := newEngine(t, a)

		w := do(e, apiReq(http.MethodGet, "/api/sessions/box/logs", nil))
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (%q)", w.Code, w.Body.String())
		}
		if got := w.Body.String(); got != "one\ntwo\n" {
			t.Errorf("body = %q, want %q", got, "one\ntwo\n")
		}
		if ct := w.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/plain") {
			t.Errorf("content-type = %q, want text/plain", ct)
		}
		want := []logCall{{name: "box", tail: 200, follow: false}}
		if !reflect.DeepEqual(a.logs, want) {
			t.Errorf("logs = %+v, want %+v", a.logs, want)
		}
	})

	t.Run("tail and follow", func(t *testing.T) {
		a := newSessAdapter()
		a.logLines = []string{"x\n"}
		e, _ := newEngine(t, a)

		w := do(e, apiReq(http.MethodGet, "/api/sessions/box/logs?tail=42&follow=1", nil))
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (%q)", w.Code, w.Body.String())
		}
		want := []logCall{{name: "box", tail: 42, follow: true}}
		if !reflect.DeepEqual(a.logs, want) {
			t.Errorf("logs = %+v, want %+v", a.logs, want)
		}
	})

	t.Run("docker down", func(t *testing.T) {
		a := newSessAdapter()
		a.versionErr = errors.New("docker is required")
		e, _ := newEngine(t, a)

		w := do(e, apiReq(http.MethodGet, "/api/sessions/box/logs?follow=1", nil))
		if w.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500 (%q)", w.Code, w.Body.String())
		}
		if got := decodeEnvelope(t, w).Code; got != "session_logs_failed" {
			t.Errorf("code = %q, want session_logs_failed", got)
		}
	})
}

// TestSessionsLogsFollowUntilCancel: follow=1 answers a chunked stream
// (one flushed chunk per adapter write), and cancelling the client request
// cancels the context LogsStream runs under — the same path that kills
// `docker logs -f` when the dashboard disconnects.
func TestSessionsLogsFollowUntilCancel(t *testing.T) {
	gate := make(chan struct{})
	done := make(chan struct{})
	a := newSessAdapter()
	a.logLines = []string{"line one\n", "line two\n"}
	a.logGate = gate
	a.logDone = done
	e, _ := newEngine(t, a)

	srv := httptest.NewServer(e)
	defer srv.Close() // runs last: outstanding handler must unblock first

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel() // before srv.Close (LIFO): releases the gated handler

	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		srv.URL+"/api/sessions/box/logs?tail=100&follow=1", nil)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/plain") {
		t.Errorf("content-type = %q, want text/plain", ct)
	}
	if len(resp.TransferEncoding) == 0 || resp.TransferEncoding[0] != "chunked" {
		t.Errorf("transfer encoding = %v, want [chunked]", resp.TransferEncoding)
	}

	// Chunk 1 arrives before the gate opens; chunk 2 only after we read it —
	// so two separate reads prove two flushed chunks.
	r := bufio.NewReader(resp.Body)
	line1, err := r.ReadString('\n')
	if err != nil {
		t.Fatalf("first chunk: %v", err)
	}
	if line1 != "line one\n" {
		t.Fatalf("first chunk = %q, want %q", line1, "line one\n")
	}
	gate <- struct{}{}
	line2, err := r.ReadString('\n')
	if err != nil {
		t.Fatalf("second chunk: %v", err)
	}
	if line2 != "line two\n" {
		t.Fatalf("second chunk = %q, want %q", line2, "line two\n")
	}

	// Client disconnect → request context cancelled → LogsStream returns.
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("LogsStream did not observe the cancelled request context")
	}
}

func TestSessionMonitorRawServesAllowedBasename(t *testing.T) {
	a := newSessAdapter()
	e, deps := newEngine(t, a)
	stateDir := deps.Paths.StateDir()
	name := "test-session"
	monDir := filepath.Join(stateDir, "monitor", name)
	if err := os.MkdirAll(monDir, 0o755); err != nil {
		t.Fatal(err)
	}
	want := "{\"ts\":\"2026-01-01T00:00:00Z\",\"type\":\"connect_seen\"}\n"
	if err := os.WriteFile(filepath.Join(monDir, "events.jsonl"), []byte(want), 0o644); err != nil {
		t.Fatal(err)
	}
	w := do(e, apiReq(http.MethodGet, "/api/sessions/"+name+"/monitor/raw/events.jsonl", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%q)", w.Code, w.Body.String())
	}
	if w.Body.String() != want {
		t.Fatalf("body = %q, want %q", w.Body.String(), want)
	}
}

func TestSessionMonitorRawPathTraversalRejected(t *testing.T) {
	a := newSessAdapter()
	e, deps := newEngine(t, a)
	stateDir := deps.Paths.StateDir()
	name := "test-session-2"
	monDir := filepath.Join(stateDir, "monitor", name)
	if err := os.MkdirAll(monDir, 0o755); err != nil {
		t.Fatal(err)
	}
	w := do(e, apiReq(http.MethodGet, "/api/sessions/"+name+"/monitor/raw/%2e%2e%2f..%2fsecret.txt", nil))
	if w.Code != http.StatusBadRequest && w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 400 or 404 (%q)", w.Code, w.Body.String())
	}
}

func TestGetSessionMonitorReportEnrichedPreference(t *testing.T) {
	a := newSessAdapter()
	e, deps := newEngine(t, a)
	stateDir := deps.Paths.StateDir()
	name := "my-session-enriched"

	monDir := filepath.Join(stateDir, "monitor", name)
	if err := os.MkdirAll(monDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Legacy report in monitor dir.
	legacy := map[string]any{"schemaVersion": 1, "status": "legacy"}
	writeJSONFile(t, filepath.Join(monDir, "monitor-report.json"), legacy)

	// Enriched report in host-controlled dir.
	enrichedDir := filepath.Join(stateDir, "monitor-reports")
	if err := os.MkdirAll(enrichedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	enriched := map[string]any{"schemaVersion": 2, "findings": []string{"issue1"}, "coverage": 0.5}
	writeJSONFile(t, filepath.Join(enrichedDir, name+".json"), enriched)

	w := do(e, apiReq(http.MethodGet, "/api/sessions/"+name+"/monitor", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%q)", w.Code, w.Body.String())
	}
	var got map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v (%q)", err, w.Body.String())
	}
	if got["schemaVersion"] != 2.0 {
		t.Fatalf("got = %#v, want schemaVersion 2", got)
	}
}
