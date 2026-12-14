package monitoranalysis

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadRawMissingFilesReturnsPartialArtifacts(t *testing.T) {
	monitorDir := t.TempDir()

	artifacts, err := LoadRaw(monitorDir)
	if err != nil {
		t.Fatalf("LoadRaw should not return an error for missing files: %v", err)
	}
	if len(artifacts.Warnings) == 0 {
		t.Error("Expected warnings for missing files")
	}
}

func TestLoadRawPreservesEnrichedAttributionFields(t *testing.T) {
	monitorDir := t.TempDir()
	report := []byte(`{"schemaVersion":1,"status":"running","monitor":true,"monitorFs":false,"network":{},"filesystem":{},"timeline":[],"warnings":[]}`)
	if err := os.WriteFile(filepath.Join(monitorDir, "monitor-report.json"), report, 0o644); err != nil {
		t.Fatal(err)
	}
	line := `{"ts":"2026-12-11T00:00:01Z","type":"net_connect","proto":"tcp","ip":"1.2.3.4","port":443,"pid":42,"processKey":"42:100","attributionConfidence":"high","attributionNotes":"inode matched"}`
	if err := os.WriteFile(filepath.Join(monitorDir, "events.jsonl"), []byte(line+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	artifacts, err := LoadRaw(monitorDir)
	if err != nil {
		t.Fatalf("LoadRaw returned error: %v", err)
	}
	if len(artifacts.Events) != 1 {
		t.Fatalf("expected 1 event, got %d (%v)", len(artifacts.Events), artifacts.Events)
	}

	var ev map[string]any
	if err := json.Unmarshal([]byte(artifacts.Events[0]), &ev); err != nil {
		t.Fatalf("event should be valid JSON: %v", err)
	}
	if got := ev["pid"]; got != float64(42) {
		t.Fatalf("pid = %v, want 42", got)
	}
	if got := ev["processKey"]; got != "42:100" {
		t.Fatalf("processKey = %v, want 42:100", got)
	}
	if got := ev["attributionConfidence"]; got != "high" {
		t.Fatalf("attributionConfidence = %v, want high", got)
	}
	if got := ev["attributionNotes"]; got != "inode matched" {
		t.Fatalf("attributionNotes = %v, want inode matched", got)
	}
}

func TestLoadRawNoFsTraceWarningWhenMonitorFsDisabled(t *testing.T) {
	monitorDir := t.TempDir()
	report := []byte(`{"schemaVersion":1,"status":"running","monitor":true,"monitorFs":false,"network":{},"filesystem":{},"timeline":[],"warnings":[]}`)
	if err := os.WriteFile(filepath.Join(monitorDir, "monitor-report.json"), report, 0644); err != nil {
		t.Fatal(err)
	}
	artifacts, err := LoadRaw(monitorDir)
	if err != nil {
		t.Fatalf("LoadRaw: %v", err)
	}
	if strings.Contains(artifacts.Warnings, "Missing fs.trace") {
		t.Fatalf("unexpected fs.trace warning for monitorFs=false: %q", artifacts.Warnings)
	}
	if !artifacts.FsTraceMissing {
		t.Fatalf("FsTraceMissing = %v, want true", artifacts.FsTraceMissing)
	}
}

func TestLoadRawWarnsMissingFsTraceWhenMonitorFsEnabled(t *testing.T) {
	monitorDir := t.TempDir()
	report := []byte(`{"schemaVersion":1,"status":"running","monitor":true,"monitorFs":true,"network":{},"filesystem":{},"timeline":[],"warnings":[]}`)
	if err := os.WriteFile(filepath.Join(monitorDir, "monitor-report.json"), report, 0644); err != nil {
		t.Fatal(err)
	}
	artifacts, err := LoadRaw(monitorDir)
	if err != nil {
		t.Fatalf("LoadRaw: %v", err)
	}
	if !strings.Contains(artifacts.Warnings, "Missing fs.trace") {
		t.Fatalf("expected fs.trace warning for monitorFs=true, got %q", artifacts.Warnings)
	}
}
