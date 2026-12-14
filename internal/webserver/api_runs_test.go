package webserver

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"app-sandbox/internal/config"
	"app-sandbox/internal/imageprofile"
	"app-sandbox/internal/run"
	"app-sandbox/internal/state"
)

func newRunsEngine(t *testing.T) (*gin.Engine, state.Paths, *RunManager) {
	t.Helper()
	base := state.FromBaseDir(t.TempDir())
	imageStore := imageprofile.NewStore(base)
	runs := NewRunManager(&fakeAdapter{}, base, imageStore)
	deps := Deps{
		Paths:      base,
		Adapter:    &fakeAdapter{},
		Store:      config.NewStore(base),
		ImageStore: imageStore,
		Version:    "v0.0.0-test",
		Commit:     "testcommit",
		Date:       "2026-12-09T00:00:00Z",
		Runs:       runs,
	}
	return New(deps), base, runs
}

func writeJSONFile(t *testing.T, path string, v any) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func TestGetRunMonitorReportNotFound(t *testing.T) {
	e, _, _ := newRunsEngine(t)
	w := do(e, apiReq(http.MethodGet, "/api/runs/x/monitor", nil))
	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 (%q)", w.Code, w.Body.String())
	}
	if got := decodeEnvelope(t, w).Code; got != "monitor_not_found" {
		t.Fatalf("code = %q, want monitor_not_found", got)
	}
}

func TestGetRunMonitorReportResolvesFromIndex(t *testing.T) {
	e, base, _ := newRunsEngine(t)
	runID := "run-1-abc"
	container := "app-sandbox-123"
	monDir := filepath.Join(base.StateDir(), "monitor", container)
	if err := os.MkdirAll(monDir, 0o755); err != nil {
		t.Fatal(err)
	}
	report := map[string]any{"schemaVersion": 1, "run_id": runID, "status": "complete", "monitor": true, "monitorFs": false, "network": map[string]any{"status": "active"}, "filesystem": map[string]any{"status": "disabled"}, "processes": []any{}, "timeline": []any{}, "warnings": []any{}}
	writeJSONFile(t, filepath.Join(monDir, "monitor-report.json"), report)
	writeJSONFile(t, filepath.Join(base.StateDir(), "runs", runID+".json"), run.RunIndex{
		SchemaVersion: 1,
		RunID:         runID,
		ContainerName: container,
		MonitorDir:    monDir,
		CreatedAt:     time.Now().UTC().Format(time.RFC3339Nano),
	})

	w := do(e, apiReq(http.MethodGet, "/api/runs/"+runID+"/monitor", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%q)", w.Code, w.Body.String())
	}
	var got map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v (%q)", err, w.Body.String())
	}
	// Bounded refresh finalizes raw collector report into enriched report.
	if got["schemaVersion"] != float64(2) {
		t.Fatalf("schemaVersion = %v, want 2", got["schemaVersion"])
	}
	if got["status"] != "complete" {
		t.Fatalf("status = %v, want complete", got["status"])
	}
}

func TestGetRunMonitorReportEnrichedPreference(t *testing.T) {
	e, base, _ := newRunsEngine(t)
	runID := "run-enriched"
	container := "app-enriched"
	monDir := filepath.Join(base.StateDir(), "monitor", container)
	if err := os.MkdirAll(monDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Legacy report in monitor dir.
	legacy := map[string]any{"schemaVersion": 1, "status": "legacy"}
	writeJSONFile(t, filepath.Join(monDir, "monitor-report.json"), legacy)

	// Enriched report in host-controlled dir.
	enrichedDir := filepath.Join(base.StateDir(), "monitor-reports")
	if err := os.MkdirAll(enrichedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	enriched := map[string]any{"schemaVersion": 2, "findings": []string{"issue1"}, "coverage": 0.5}
	writeJSONFile(t, filepath.Join(enrichedDir, container+".json"), enriched)

	writeJSONFile(t, filepath.Join(base.StateDir(), "runs", runID+".json"), run.RunIndex{
		SchemaVersion: 1,
		RunID:         runID,
		ContainerName: container,
		MonitorDir:    monDir,
		CreatedAt:     time.Now().UTC().Format(time.RFC3339Nano),
	})

	w := do(e, apiReq(http.MethodGet, "/api/runs/"+runID+"/monitor", nil))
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

func TestGetSessionMonitorReportByName(t *testing.T) {
	e, base, _ := newRunsEngine(t)
	name := "my-session"
	monDir := filepath.Join(base.StateDir(), "monitor", name)
	if err := os.MkdirAll(monDir, 0o755); err != nil {
		t.Fatal(err)
	}
	report := map[string]any{"schemaVersion": 1, "container_name": name, "status": "complete", "monitor": true, "monitorFs": false, "network": map[string]any{"status": "active"}, "filesystem": map[string]any{"status": "disabled"}, "processes": []any{}, "timeline": []any{}, "warnings": []any{}}
	writeJSONFile(t, filepath.Join(monDir, "monitor-report.json"), report)

	w := do(e, apiReq(http.MethodGet, "/api/sessions/"+name+"/monitor", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%q)", w.Code, w.Body.String())
	}
	var got map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v (%q)", err, w.Body.String())
	}
	// Bounded refresh finalizes raw collector report into enriched report.
	if got["schemaVersion"] != float64(2) {
		t.Fatalf("schemaVersion = %v, want 2", got["schemaVersion"])
	}
	if got["status"] != "complete" {
		t.Fatalf("status = %v, want complete", got["status"])
	}
}

func TestMonitorRawPathTraversalRejected(t *testing.T) {
	e, base, _ := newRunsEngine(t)
	runID := "run-2-abc"
	container := "app-sandbox-456"
	monDir := filepath.Join(base.StateDir(), "monitor", container)
	if err := os.MkdirAll(monDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// A file outside monitor dir that must never be served.
	secret := filepath.Join(base.StateDir(), "secret.txt")
	if err := os.WriteFile(secret, []byte("top-secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeJSONFile(t, filepath.Join(base.StateDir(), "runs", runID+".json"), run.RunIndex{
		SchemaVersion: 1,
		RunID:         runID,
		ContainerName: container,
		MonitorDir:    monDir,
		CreatedAt:     time.Now().UTC().Format(time.RFC3339Nano),
	})

	// Path traversal via .. segment.
	w := do(e, apiReq(http.MethodGet, "/api/runs/"+runID+"/monitor/raw/%2e%2e%2f..%2fsecret.txt", nil))
	if w.Code != http.StatusBadRequest && w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 400 or 404 (%q)", w.Code, w.Body.String())
	}
	if w.Body.String() == "top-secret" {
		t.Fatalf("path traversal served secret file")
	}

	// Unknown basename also rejected.
	w2 := do(e, apiReq(http.MethodGet, "/api/runs/"+runID+"/monitor/raw/../../etc/passwd", nil))
	if w2.Code != http.StatusBadRequest && w2.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 400 or 404 (%q)", w2.Code, w2.Body.String())
	}
}

func TestMonitorRawServesAllowedBasename(t *testing.T) {
	e, base, _ := newRunsEngine(t)
	runID := "run-raw-ok"
	container := "app-sandbox-raw"
	monDir := filepath.Join(base.StateDir(), "monitor", container)
	if err := os.MkdirAll(monDir, 0o755); err != nil {
		t.Fatal(err)
	}
	want := "{\"ts\":\"2026-01-01T00:00:00Z\",\"type\":\"connect_seen\"}\n"
	if err := os.WriteFile(filepath.Join(monDir, "events.jsonl"), []byte(want), 0o644); err != nil {
		t.Fatal(err)
	}
	writeJSONFile(t, filepath.Join(base.StateDir(), "runs", runID+".json"), run.RunIndex{
		SchemaVersion: 1,
		RunID:         runID,
		ContainerName: container,
		MonitorDir:    monDir,
		CreatedAt:     time.Now().UTC().Format(time.RFC3339Nano),
	})

	w := do(e, apiReq(http.MethodGet, "/api/runs/"+runID+"/monitor/raw/events.jsonl", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%q)", w.Code, w.Body.String())
	}
	if w.Body.String() != want {
		t.Fatalf("body = %q, want %q", w.Body.String(), want)
	}
	if ct := w.Header().Get("Content-Type"); !strings.Contains(ct, "application/x-ndjson") {
		t.Fatalf("content-type = %q", ct)
	}
}

func TestRunsHistoryListsPersistedIndexes(t *testing.T) {
	e, base, _ := newRunsEngine(t)
	now := time.Now().UTC()
	older := run.RunIndex{SchemaVersion: 1, RunID: "run-old", ContainerName: "c-old", CreatedAt: now.Add(-time.Hour).Format(time.RFC3339Nano)}
	newer := run.RunIndex{SchemaVersion: 1, RunID: "run-new", ContainerName: "c-new", CreatedAt: now.Format(time.RFC3339Nano)}
	writeJSONFile(t, filepath.Join(base.StateDir(), "runs", older.RunID+".json"), older)
	writeJSONFile(t, filepath.Join(base.StateDir(), "runs", newer.RunID+".json"), newer)

	w := do(e, apiReq(http.MethodGet, "/api/runs/history", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%q)", w.Code, w.Body.String())
	}
	var got []run.RunIndex
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v (%q)", err, w.Body.String())
	}
	if len(got) != 2 {
		t.Fatalf("len = %d, want 2 (%+v)", len(got), got)
	}
	if got[0].RunID != "run-new" || got[1].RunID != "run-old" {
		t.Fatalf("order = [%s %s], want [run-new run-old]", got[0].RunID, got[1].RunID)
	}
}

func TestGetRunMonitorReportRefreshesFromRawWhenNoEnriched(t *testing.T) {
	e, base, _ := newRunsEngine(t)
	runID := "run-refresh"
	container := "app-refresh"
	monDir := filepath.Join(base.StateDir(), "monitor", container)
	if err := os.MkdirAll(monDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// Raw collector report exists, but no host-owned enriched report.
	raw := map[string]any{"schemaVersion": 1, "status": "complete", "monitor": true, "monitorFs": false, "timeline": []any{}, "warnings": []any{}}
	writeJSONFile(t, filepath.Join(monDir, "monitor-report.json"), raw)
	writeJSONFile(t, filepath.Join(base.StateDir(), "runs", runID+".json"), run.RunIndex{
		SchemaVersion: 1,
		RunID:         runID,
		ContainerName: container,
		MonitorDir:    monDir,
		CreatedAt:     time.Now().UTC().Format(time.RFC3339Nano),
	})

	w := do(e, apiReq(http.MethodGet, "/api/runs/"+runID+"/monitor", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%q)", w.Code, w.Body.String())
	}
	var got map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v (%q)", err, w.Body.String())
	}
	if got["schemaVersion"] != float64(2) {
		t.Fatalf("schemaVersion = %v, want 2 (refreshed enriched report)", got)
	}
	// Enriched report was written to host-controlled path.
	enrichedPath := filepath.Join(base.StateDir(), "monitor-reports", container+".json")
	if _, err := os.Stat(enrichedPath); err != nil {
		t.Fatalf("expected enriched report at %s: %v", enrichedPath, err)
	}
	// Raw collector report still exists.
	if _, err := os.Stat(filepath.Join(monDir, "monitor-report.json")); err != nil {
		t.Fatalf("raw collector report missing: %v", err)
	}
}

func TestGetRunMonitorReportRefreshSkipsFreshEnriched(t *testing.T) {
	e, base, _ := newRunsEngine(t)
	runID := "run-refresh-skip"
	container := "app-refresh-skip"
	monDir := filepath.Join(base.StateDir(), "monitor", container)
	if err := os.MkdirAll(monDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// Raw collector report exists.
	raw := map[string]any{"schemaVersion": 1, "status": "complete", "monitor": true}
	writeJSONFile(t, filepath.Join(monDir, "monitor-report.json"), raw)
	// Fresh enriched report exists (should not be overwritten).
	enrichedDir := filepath.Join(base.StateDir(), "monitor-reports")
	if err := os.MkdirAll(enrichedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	enrichedPath := filepath.Join(enrichedDir, container+".json")
	fresh := map[string]any{"schemaVersion": 2, "status": "complete", "findings": []any{"keep-me"}, "coverage": []any{}}
	writeJSONFile(t, enrichedPath, fresh)
	// Make sure it's fresh.
	now := time.Now()
	if err := os.Chtimes(enrichedPath, now, now); err != nil {
		t.Fatal(err)
	}

	writeJSONFile(t, filepath.Join(base.StateDir(), "runs", runID+".json"), run.RunIndex{
		SchemaVersion: 1,
		RunID:         runID,
		ContainerName: container,
		MonitorDir:    monDir,
		CreatedAt:     time.Now().UTC().Format(time.RFC3339Nano),
	})

	w := do(e, apiReq(http.MethodGet, "/api/runs/"+runID+"/monitor", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%q)", w.Code, w.Body.String())
	}
	var got map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v (%q)", err, w.Body.String())
	}
	findings, _ := got["findings"].([]any)
	if len(findings) != 1 || findings[0] != "keep-me" {
		t.Fatalf("expected fresh enriched report to be preserved, got %#v", got)
	}
}

func TestGetRunMonitorReportRefreshesStaleEnriched(t *testing.T) {
	e, base, _ := newRunsEngine(t)
	runID := "run-refresh-stale"
	container := "app-refresh-stale"
	monDir := filepath.Join(base.StateDir(), "monitor", container)
	if err := os.MkdirAll(monDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// Raw collector report exists.
	raw := map[string]any{"schemaVersion": 1, "status": "complete", "monitor": true, "monitorFs": false, "timeline": []any{}, "warnings": []any{}}
	writeJSONFile(t, filepath.Join(monDir, "monitor-report.json"), raw)
	// Stale enriched report exists (should be refreshed).
	enrichedDir := filepath.Join(base.StateDir(), "monitor-reports")
	if err := os.MkdirAll(enrichedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	enrichedPath := filepath.Join(enrichedDir, container+".json")
	stale := map[string]any{"schemaVersion": 2, "status": "stale-marker"}
	writeJSONFile(t, enrichedPath, stale)
	old := time.Now().Add(-10 * time.Second)
	if err := os.Chtimes(enrichedPath, old, old); err != nil {
		t.Fatal(err)
	}

	writeJSONFile(t, filepath.Join(base.StateDir(), "runs", runID+".json"), run.RunIndex{
		SchemaVersion: 1,
		RunID:         runID,
		ContainerName: container,
		MonitorDir:    monDir,
		CreatedAt:     time.Now().UTC().Format(time.RFC3339Nano),
	})

	w := do(e, apiReq(http.MethodGet, "/api/runs/"+runID+"/monitor", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%q)", w.Code, w.Body.String())
	}
	var got map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v (%q)", err, w.Body.String())
	}
	if got["status"] == "stale-marker" {
		t.Fatalf("expected stale enriched report to be refreshed, got %#v", got)
	}
	if got["schemaVersion"] != float64(2) {
		t.Fatalf("schemaVersion = %v, want 2", got["schemaVersion"])
	}
}

func TestGetRunMonitorReportFallsBackToLegacyWhenRefreshFails(t *testing.T) {
	e, base, _ := newRunsEngine(t)
	runID := "run-fallback"
	container := "app-fallback"
	monDir := filepath.Join(base.StateDir(), "monitor", container)
	if err := os.MkdirAll(monDir, 0o755); err != nil {
		t.Fatal(err)
	}
	legacy := map[string]any{"schemaVersion": 1, "status": "legacy-ok"}
	writeJSONFile(t, filepath.Join(monDir, "monitor-report.json"), legacy)
	// Block enriched report creation so refresh finalization fails.
	if err := os.WriteFile(filepath.Join(base.StateDir(), "monitor-reports"), []byte("block"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeJSONFile(t, filepath.Join(base.StateDir(), "runs", runID+".json"), run.RunIndex{
		SchemaVersion: 1,
		RunID:         runID,
		ContainerName: container,
		MonitorDir:    monDir,
		CreatedAt:     time.Now().UTC().Format(time.RFC3339Nano),
	})

	w := do(e, apiReq(http.MethodGet, "/api/runs/"+runID+"/monitor", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%q)", w.Code, w.Body.String())
	}
	var got map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v (%q)", err, w.Body.String())
	}
	if got["status"] != "legacy-ok" {
		t.Fatalf("expected legacy fallback when refresh fails, got %#v", got)
	}
}

func TestRefreshEnrichedMonitorReportSkipsWhenCollectorReportMissing(t *testing.T) {
	base := t.TempDir()
	monitorDir := filepath.Join(base, "monitor", "app-skip")
	if err := os.MkdirAll(monitorDir, 0o755); err != nil {
		t.Fatal(err)
	}
	enrichedPath := filepath.Join(base, "monitor-reports", "app-skip.json")

	// No monitor-report.json yet: must not produce a transient missing-report enriched error.
	refreshEnrichedMonitorReport(monitorDir, enrichedPath, "app-skip", 5*time.Second)
	if _, err := os.Stat(enrichedPath); !os.IsNotExist(err) {
		t.Fatalf("enriched report should not be created before collector report exists, stat err=%v", err)
	}

	// Once collector report appears, refresh should produce enriched report.
	raw := map[string]any{"schemaVersion": 1, "status": "active", "monitor": true, "monitorFs": false, "network": map[string]any{"status": "active"}, "filesystem": map[string]any{"status": "disabled"}, "timeline": []any{}, "warnings": []any{}}
	writeJSONFile(t, filepath.Join(monitorDir, "monitor-report.json"), raw)
	refreshEnrichedMonitorReport(monitorDir, enrichedPath, "app-skip", 5*time.Second)
	b, err := os.ReadFile(enrichedPath)
	if err != nil {
		t.Fatalf("expected enriched report after collector report exists: %v", err)
	}
	var got map[string]any
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatalf("decode enriched: %v", err)
	}
	if got["schemaVersion"] != float64(2) {
		t.Fatalf("schemaVersion = %v, want 2", got["schemaVersion"])
	}
	if got["status"] == "error" {
		t.Fatalf("status should not be missing-collector error after raw report exists: %v", got["status"])
	}
}

func TestGetRunMonitorReportRefreshFailureIsBounded(t *testing.T) {
	e, base, _ := newRunsEngine(t)
	runID := "run-refresh-bounded"
	container := "app-refresh-bounded"
	monDir := filepath.Join(base.StateDir(), "monitor", container)
	if err := os.MkdirAll(monDir, 0o755); err != nil {
		t.Fatal(err)
	}
	raw := map[string]any{"schemaVersion": 1, "status": "raw-only", "monitor": true, "monitorFs": false, "timeline": []any{}, "warnings": []any{}}
	writeJSONFile(t, filepath.Join(monDir, "monitor-report.json"), raw)
	// Block enriched report creation so refresh finalization cannot produce output.
	blockPath := filepath.Join(base.StateDir(), "monitor-reports")
	if err := os.WriteFile(blockPath, []byte("block"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeJSONFile(t, filepath.Join(base.StateDir(), "runs", runID+".json"), run.RunIndex{
		SchemaVersion: 1,
		RunID:         runID,
		ContainerName: container,
		MonitorDir:    monDir,
		CreatedAt:     time.Now().UTC().Format(time.RFC3339Nano),
	})

	// First read: refresh fails, falls back to legacy.
	w1 := do(e, apiReq(http.MethodGet, "/api/runs/"+runID+"/monitor", nil))
	if w1.Code != http.StatusOK {
		t.Fatalf("first status = %d, want 200 (%q)", w1.Code, w1.Body.String())
	}
	var got1 map[string]any
	if err := json.Unmarshal(w1.Body.Bytes(), &got1); err != nil {
		t.Fatalf("decode first: %v", err)
	}
	if got1["status"] != "raw-only" {
		t.Fatalf("first read = %#v, want legacy fallback", got1)
	}

	// Unblock output path; a second immediate read must NOT retry refresh because
	// the failed attempt is within the bounded interval.
	if err := os.Remove(blockPath); err != nil {
		t.Fatal(err)
	}
	w2 := do(e, apiReq(http.MethodGet, "/api/runs/"+runID+"/monitor", nil))
	if w2.Code != http.StatusOK {
		t.Fatalf("second status = %d, want 200 (%q)", w2.Code, w2.Body.String())
	}
	var got2 map[string]any
	if err := json.Unmarshal(w2.Body.Bytes(), &got2); err != nil {
		t.Fatalf("decode second: %v", err)
	}
	if got2["schemaVersion"] != float64(1) {
		t.Fatalf("second read schemaVersion = %v, want 1 (bounded: no retry yet)", got2["schemaVersion"])
	}
	enrichedPath := filepath.Join(base.StateDir(), "monitor-reports", container+".json")
	if _, err := os.Stat(enrichedPath); err == nil {
		t.Fatalf("expected no enriched report on bounded retry skip")
	}

	// After the attempt marker ages out, refresh should run and produce enriched output.
	attemptPath := filepath.Join(monDir, ".enrich-refresh-attempt")
	old := time.Now().Add(-10 * time.Second)
	if err := os.Chtimes(attemptPath, old, old); err != nil {
		t.Fatalf("chtimes attempt marker: %v", err)
	}
	w3 := do(e, apiReq(http.MethodGet, "/api/runs/"+runID+"/monitor", nil))
	if w3.Code != http.StatusOK {
		t.Fatalf("third status = %d, want 200 (%q)", w3.Code, w3.Body.String())
	}
	var got3 map[string]any
	if err := json.Unmarshal(w3.Body.Bytes(), &got3); err != nil {
		t.Fatalf("decode third: %v", err)
	}
	if got3["schemaVersion"] != float64(2) {
		t.Fatalf("third read schemaVersion = %v, want 2 (refresh after backoff)", got3["schemaVersion"])
	}
	if _, err := os.Stat(enrichedPath); err != nil {
		t.Fatalf("expected enriched report after backoff retry: %v", err)
	}
}
