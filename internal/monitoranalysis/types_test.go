package monitoranalysis

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestReportV2JSONShape(t *testing.T) {
	r := Report{
		SchemaVersion: SchemaVersionEnriched,
		Status:        "complete",
		Monitor:       true,
		MonitorFS:     false,
		Coverage:      []CoverageEntry{{Mechanism: "network_procfs", Status: "complete"}},
		Findings: []Finding{{
			ID:    "1",
			Title: "Test Finding",
		}},
		Processes: []ProcessRecord{{
			PID: 1234,
		}},
		Timeline: []NormalizedEvent{},
	}
	b, err := json.Marshal(r)
	if err != nil {
		t.Fatalf("failed to marshal report: %v", err)
	}

	jsonStr := string(b)
	expectedFields := []string{
		"\"schemaVersion\":2",
		"\"coverage\"",
		"\"findings\"",
		"\"processes\"",
	}

	for _, field := range expectedFields {
		if !strings.Contains(jsonStr, field) {
			t.Errorf("expected JSON to contain %s, but got %s", field, jsonStr)
		}
	}
}

func TestReportReadsV1MissingV2Fields(t *testing.T) {
	b := []byte(`{"schemaVersion":1,"status":"running","monitor":true,"monitorFs":false,"network":{},"filesystem":{},"timeline":[],"warnings":[]}`)
	var r Report
	err := json.Unmarshal(b, &r)
	if err != nil {
		t.Fatalf("failed to unmarshal V1 report: %v", err)
	}

	if r.SchemaVersion != 1 {
		t.Errorf("expected SchemaVersion 1, got %d", r.SchemaVersion)
	}

	if len(r.Coverage) != 0 {
		t.Errorf("expected Coverage to be empty, got %v", r.Coverage)
	}

	if len(r.Findings) != 0 {
		t.Errorf("expected Findings to be empty, got %v", r.Findings)
	}
}
