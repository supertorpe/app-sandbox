package monitoranalysis

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func intPtr(v int) *int { return &v }

func TestFinalizeWritesEnrichedReportAtomically(t *testing.T) {
	monitorDir := t.TempDir()
	outputPath := filepath.Join(t.TempDir(), "container1.json")
	monitorReportPath := filepath.Join(monitorDir, "monitor-report.json")

	minimalReport := []byte(`{"schemaVersion": 1, "status": "complete", "monitor": true, "monitorFs": false, "network": {"status":"active"}, "filesystem": {"status":"disabled"}, "processes": [], "timeline": [], "warnings": []}`)
	if err := os.WriteFile(monitorReportPath, minimalReport, 0644); err != nil {
		t.Fatal(err)
	}

	opts := FinalizeOptions{ContainerName: "container1", ExitCode: intPtr(0)}
	_, err := Finalize(monitorDir, outputPath, opts)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := os.Stat(outputPath); os.IsNotExist(err) {
		t.Error("Output file should exist")
	}
	if filepath.Dir(outputPath) == monitorDir {
		t.Error("Output path should not be inside monitor dir")
	}

	if _, err := os.Stat(monitorReportPath); os.IsNotExist(err) {
		t.Error("Raw monitor-report.json should still exist")
	}

	// Assert enriched output
	enrichedContent, err := os.ReadFile(outputPath)
	if err != nil {
		t.Fatal(err)
	}
	var report Report
	if err := json.Unmarshal(enrichedContent, &report); err != nil {
		t.Fatal(err)
	}

	if report.SchemaVersion != SchemaVersionEnriched {
		t.Errorf("Expected schema version %d, got %d", SchemaVersionEnriched, report.SchemaVersion)
	}
	if report.Status != "complete" {
		t.Errorf("Expected status 'complete', got '%s'", report.Status)
	}
	if report.Monitor != true {
		t.Errorf("Expected Monitor=true, got %v", report.Monitor)
	}
}

func TestFinalizeCorruptCollectorReportStillWritesErrorReport(t *testing.T) {
	monitorDir := t.TempDir()
	outputPath := filepath.Join(t.TempDir(), "container2.json")
	monitorReportPath := filepath.Join(monitorDir, "monitor-report.json")

	corruptReport := []byte(`invalid json`)
	if err := os.WriteFile(monitorReportPath, corruptReport, 0644); err != nil {
		t.Fatal(err)
	}

	opts := FinalizeOptions{ContainerName: "container2", ExitCode: intPtr(1)}
	_, err := Finalize(monitorDir, outputPath, opts)
	if err != nil {
		t.Fatal(err)
	}

	// Assert output file exists and reflects error state
	if _, err := os.Stat(outputPath); os.IsNotExist(err) {
		t.Error("Output file should exist even with corrupt collector report")
	}

	enrichedContent, err := os.ReadFile(outputPath)
	if err != nil {
		t.Fatal(err)
	}
	var report Report
	if err := json.Unmarshal(enrichedContent, &report); err != nil {
		t.Fatal(err)
	}

	if report.Status == "" || report.Status == "complete" {
		t.Errorf("Expected status to indicate error or partial, got '%s'", report.Status)
	}
	if report.Status != "error" && report.Status != "partial" {
		t.Errorf("Expected status error/partial for corrupt report, got '%s'", report.Status)
	}
	foundCorruptWarning := false
	for _, w := range report.Warnings {
		if strings.Contains(w, "Corrupt collector report") {
			foundCorruptWarning = true
			break
		}
	}
	if !foundCorruptWarning {
		t.Errorf("Expected warning about corrupt report, got %v", report.Warnings)
	}
	if len(report.Coverage) == 0 {
		t.Fatalf("Expected coverage entries for corrupt report")
	}
	// corrupt report should reflect error coverage
	for _, c := range report.Coverage {
		if c.Status != "error" {
			t.Errorf("Expected corrupt report coverage %s to be error, got %s", c.Mechanism, c.Status)
		}
	}
}

func TestFinalizeRedactsCmdlineInEnrichedReport(t *testing.T) {
	monitorDir := t.TempDir()
	outputPath := filepath.Join(t.TempDir(), "container3.json")
	monitorReportPath := filepath.Join(monitorDir, "monitor-report.json")

	// Example with sensitive info in cmdline
	cmdlineReport := []byte(`{"schemaVersion": 1, "processes": [{"pid": 1, "cmdline": "--token=abc123 --password=def456 --other=val", "exePath": "/usr/bin/myapp"}]}`)
	if err := os.WriteFile(monitorReportPath, cmdlineReport, 0644); err != nil {
		t.Fatal(err)
	}

	opts := FinalizeOptions{ContainerName: "container3", ExitCode: intPtr(0)}
	_, err := Finalize(monitorDir, outputPath, opts)
	if err != nil {
		t.Fatal(err)
	}

	outputContent, err := os.ReadFile(outputPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(outputContent) == "" {
		t.Error("Output file should not be empty")
	}

	var report Report
	if err := json.Unmarshal(outputContent, &report); err != nil {
		t.Fatal(err)
	}

	if len(report.Processes) == 0 {
		t.Fatal("Expected at least one process in the report")
	}

	// Assert redaction
	redactedCmdline := report.Processes[0].Cmdline
	if redactedCmdline == "" {
		t.Error("Cmdline should not be empty after redaction")
	}
	if strings.Contains(redactedCmdline, "--token=abc123") || strings.Contains(redactedCmdline, "--password=def456") {
		t.Errorf("Sensitive information not redacted from cmdline: %s", redactedCmdline)
	}
	if !strings.Contains(redactedCmdline, "[REDACTED]") {
		t.Errorf("Expected '[REDACTED]' in redacted cmdline, got: %s", redactedCmdline)
	}
}

func TestFinalizeNormalCompleteCollectorGivesCompleteCoverageAndStatus(t *testing.T) {
	monitorDir := t.TempDir()
	outputPath := filepath.Join(t.TempDir(), "complete.json")
	monitorReportPath := filepath.Join(monitorDir, "monitor-report.json")

	collector := []byte(`{
		"schemaVersion": 1,
		"status": "complete",
		"monitor": true,
		"monitorFs": true,
		"network": {"status": "complete"},
		"filesystem": {"status": "complete"},
		"resources": {"status": "complete", "available": true},
		"processes": [{"pid": 1, "cmdline": "/bin/sh"}]
	}`)
	if err := os.WriteFile(monitorReportPath, collector, 0644); err != nil {
		t.Fatal(err)
	}

	report, err := Finalize(monitorDir, outputPath, FinalizeOptions{ContainerName: "complete", ExitCode: intPtr(0)})
	if err != nil {
		t.Fatal(err)
	}

	if report.Status != "complete" {
		t.Fatalf("expected status complete, got %s", report.Status)
	}
	if len(report.Coverage) == 0 {
		t.Fatalf("expected coverage entries")
	}
	byMech := map[string]string{}
	for _, c := range report.Coverage {
		if c.Mechanism == "" {
			t.Fatalf("coverage entry missing mechanism: %+v", c)
		}
		byMech[c.Mechanism] = c.Status
	}
	for _, mech := range []string{"network_procfs", "filesystem_strace"} {
		st, ok := byMech[mech]
		if !ok {
			t.Fatalf("missing coverage entry for %s", mech)
		}
		if st != "complete" {
			t.Fatalf("expected %s complete, got %s", mech, st)
		}
	}
	if st := byMech["resources_probe"]; st != "complete" {
		t.Fatalf("expected resources_probe complete, got %s", st)
	}
}

func TestFinalizeDisabledMonitorGivesDisabledStatus(t *testing.T) {
	monitorDir := t.TempDir()
	outputPath := filepath.Join(t.TempDir(), "disabled.json")
	monitorReportPath := filepath.Join(monitorDir, "monitor-report.json")

	collector := []byte(`{
		"schemaVersion": 1,
		"status": "disabled",
		"monitor": false,
		"monitorFs": false
	}`)
	if err := os.WriteFile(monitorReportPath, collector, 0644); err != nil {
		t.Fatal(err)
	}

	report, err := Finalize(monitorDir, outputPath, FinalizeOptions{ContainerName: "disabled", ExitCode: intPtr(0)})
	if err != nil {
		t.Fatal(err)
	}

	if report.Status != "disabled" {
		t.Fatalf("expected status disabled, got %s", report.Status)
	}
	if len(report.Coverage) == 0 {
		t.Fatalf("expected coverage entries")
	}
	byMech := map[string]string{}
	for _, c := range report.Coverage {
		byMech[c.Mechanism] = c.Status
	}
	if byMech["network_procfs"] != "disabled" {
		t.Fatalf("expected network_procfs disabled, got %s", byMech["network_procfs"])
	}
	if byMech["filesystem_strace"] != "disabled" {
		t.Fatalf("expected filesystem_strace disabled, got %s", byMech["filesystem_strace"])
	}
}

func TestFinalizeCoveragePrecedenceErrorWins(t *testing.T) {
	monitorDir := t.TempDir()
	outputPath := filepath.Join(t.TempDir(), "mixed.json")
	monitorReportPath := filepath.Join(monitorDir, "monitor-report.json")

	// network error, fs complete, resources partial => overall error
	collector := []byte(`{
		"schemaVersion": 1,
		"status": "complete",
		"monitor": true,
		"monitorFs": true,
		"network": {"status": "error"},
		"filesystem": {"status": "complete"},
		"resources": {"status": "partial"}
	}`)
	if err := os.WriteFile(monitorReportPath, collector, 0644); err != nil {
		t.Fatal(err)
	}

	report, err := Finalize(monitorDir, outputPath, FinalizeOptions{ContainerName: "mixed", ExitCode: intPtr(0)})
	if err != nil {
		t.Fatal(err)
	}
	if report.Status != "error" {
		t.Fatalf("expected overall error by precedence, got %s", report.Status)
	}
	if len(report.Coverage) == 0 {
		t.Fatalf("expected coverage entries")
	}
}
