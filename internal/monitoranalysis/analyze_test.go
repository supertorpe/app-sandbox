package monitoranalysis

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestAnalyzeCoverageStatusPrecedenceAndNoSafeLabel(t *testing.T) {
	// error > partial > disabled > complete for enabled mechanisms
	raw := RawArtifacts{
		CollectorReport: []byte(`{
			"schemaVersion":1,
			"status":"complete",
			"monitor":true,
			"monitorFs":true,
			"network":{"status":"error"},
			"filesystem":{"status":"complete"},
			"resources":{"status":"partial","available":true},
			"processes":[{"pid":1,"ppid":0,"processKey":"1:1","exe":"/bin/sh","cmdline":"/bin/sh"}],
			"timeline":[],
			"warnings":[]
		}`),
	}
	report, err := Analyze(raw, FinalizeOptions{ContainerName: "c1", ExitCode: intPtr(0)})
	if err != nil {
		t.Fatalf("Analyze returned error: %v", err)
	}
	if report.Status != "error" {
		t.Fatalf("expected overall status error by precedence, got %q", report.Status)
	}
	// no findings observed must not be encoded as safe/clean
	if strings.EqualFold(report.Status, "safe") || strings.EqualFold(report.Status, "clean") {
		t.Fatalf("status must not be safe/clean, got %q", report.Status)
	}
	// also ensure no "safe/clean" markers in serialized report
	b, _ := json.Marshal(report)
	s := strings.ToLower(string(b))
	if strings.Contains(s, "\"safe\"") || strings.Contains(s, "\"clean\"") {
		t.Fatalf("report must not encode safe/clean: %s", s)
	}
	// explicit: findings may be empty but status is still coverage-derived
	if len(report.Findings) != 0 {
		// not required; but if empty, that's fine - the point is status is not "safe"
		_ = report.Findings
	}
}

func TestAnalyzePROC001TempPathExecFinding(t *testing.T) {
	// process event shows exec from /tmp
	raw := RawArtifacts{
		CollectorReport: []byte(`{
			"schemaVersion":1,"status":"complete","monitor":true,"monitorFs":false,
			"network":{"status":"complete"},
			"timeline":[],
			"warnings":[]
		}`),
		Events: []string{
			`{"ts":"2026-12-11T00:00:01Z","type":"process_seen","pid":7,"ppid":1,"processKey":"7:10","startId":"10","exe":"/tmp/evil.bin","cmdline":"/tmp/evil.bin --run","uid":1000,"gid":1000}`,
		},
	}
	report, err := Analyze(raw, FinalizeOptions{ContainerName: "c2", ExitCode: intPtr(0)})
	if err != nil {
		t.Fatalf("Analyze returned error: %v", err)
	}
	var found *Finding
	for i := range report.Findings {
		if report.Findings[i].RuleID == "PROC001" {
			found = &report.Findings[i]
			break
		}
	}
	if found == nil {
		t.Fatalf("expected PROC001 finding, got findings: %+v", report.Findings)
	}
	if found.Severity == "" || found.Confidence == "" {
		t.Fatalf("finding missing severity/confidence: %+v", *found)
	}
	if found.Title == "" || found.Description == "" {
		t.Fatalf("finding missing title/description: %+v", *found)
	}
	if len(found.EvidenceRefs) == 0 && len(found.RelatedEventIDs) == 0 {
		t.Fatalf("finding missing evidence refs: %+v", *found)
	}
	// must not label as malware
	text := strings.ToLower(found.Title + " " + found.Description)
	if strings.Contains(text, "malware") {
		t.Fatalf("finding must not use malware label: %+v", *found)
	}
}

func TestAnalyzeFS001SensitivePathOnlyWhenMonitorFsEnabled(t *testing.T) {
	// when monitorFs disabled, FS001 should NOT be emitted even if fs-like events exist
	rawDisabled := RawArtifacts{
		CollectorReport: []byte(`{
			"schemaVersion":1,"status":"complete","monitor":true,"monitorFs":false,
			"network":{"status":"complete"},
			"filesystem":{"status":"disabled","enabled":false},
			"timeline":[{"ts":"2026-12-11T00:00:02Z","type":"fs_read","path":"/etc/shadow"}],
			"warnings":[]
		}`),
		Events: []string{
			`{"ts":"2026-12-11T00:00:02Z","type":"fs_read","path":"/etc/shadow","pid":7,"processKey":"7:10"}`,
		},
	}
	reportDisabled, err := Analyze(rawDisabled, FinalizeOptions{ContainerName: "c3", ExitCode: intPtr(0)})
	if err != nil {
		t.Fatalf("Analyze returned error: %v", err)
	}
	for _, f := range reportDisabled.Findings {
		if f.RuleID == "FS001" {
			t.Fatalf("FS001 must not be emitted when monitorFs is disabled: %+v", f)
		}
	}

	// when monitorFs enabled and sensitive path access present, FS001 should be emitted
	rawEnabled := RawArtifacts{
		CollectorReport: []byte(`{
			"schemaVersion":1,"status":"complete","monitor":true,"monitorFs":true,
			"network":{"status":"complete"},
			"filesystem":{"status":"complete","enabled":true},
			"timeline":[{"ts":"2026-12-11T00:00:02Z","type":"fs_read","path":"/etc/shadow"}],
			"warnings":[]
		}`),
		Events: []string{
			`{"ts":"2026-12-11T00:00:02Z","type":"fs_read","path":"/etc/shadow","pid":7,"processKey":"7:10"}`,
		},
	}
	reportEnabled, err := Analyze(rawEnabled, FinalizeOptions{ContainerName: "c3b", ExitCode: intPtr(0)})
	if err != nil {
		t.Fatalf("Analyze returned error: %v", err)
	}
	found := false
	for _, f := range reportEnabled.Findings {
		if f.RuleID == "FS001" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected FS001 finding when monitorFs enabled and sensitive path accessed, got: %+v", reportEnabled.Findings)
	}
}

func TestAnalyzeCorruptOrPartialRawInputYieldsWarningNoPanic(t *testing.T) {
	// corrupt collector report + malformed event line
	raw := RawArtifacts{
		CollectorReport: []byte(`{not json`),
		Events:          []string{`{bad json`, `{"ts":"2026-12-11T00:00:01Z","type":"process_seen","pid":1,"processKey":"1:1","exe":"/tmp/x"}`},
		Warnings:        "events.jsonl read error: unexpected EOF; ",
	}
	var report *Report
	var err error
	func() {
		defer func() {
			if r := recover(); r != nil {
				t.Fatalf("Analyze panicked: %v", r)
			}
		}()
		report, err = Analyze(raw, FinalizeOptions{ContainerName: "c4", ExitCode: intPtr(2)})
	}()
	if err != nil {
		t.Fatalf("Analyze should not return hard error for corrupt/partial input: %v", err)
	}
	if report == nil {
		t.Fatalf("expected report")
	}
	if report.Status != "error" && report.Status != "partial" {
		t.Fatalf("expected error/partial status for corrupt input, got %q", report.Status)
	}
	if len(report.Warnings) == 0 {
		t.Fatalf("expected warnings for corrupt/partial input")
	}
	// should still have coverage
	if len(report.Coverage) == 0 {
		t.Fatalf("expected coverage entries")
	}
	// should still have found PROC001 from the valid event (best-effort)
	foundProc := false
	for _, f := range report.Findings {
		if f.RuleID == "PROC001" {
			foundProc = true
		}
	}
	if !foundProc {
		t.Fatalf("expected best-effort PROC001 from valid event despite corrupt report, got %+v", report.Findings)
	}
}

func TestAnalyzeRedactsCmdlineSecretsInEnrichedReport(t *testing.T) {
	raw := RawArtifacts{
		CollectorReport: []byte(`{
			"schemaVersion":1,"status":"complete","monitor":true,"monitorFs":false,
			"network":{"status":"complete"},
			"processes":[{"pid":12,"ppid":1,"processKey":"12:99","startId":"99","exe":"/usr/bin/curl","cmdline":"curl https://api.test/v1?token=abc123 --password=hunter2","uid":0,"gid":0}],
			"timeline":[],
			"warnings":[]
		}`),
		Events: []string{
			`{"ts":"2026-12-11T00:00:01Z","type":"process_seen","pid":12,"ppid":1,"processKey":"12:99","startId":"99","exe":"/usr/bin/curl","cmdline":"curl https://api.test/v1?token=abc123 --password=hunter2"}`,
		},
	}
	report, err := Analyze(raw, FinalizeOptions{ContainerName: "c5", ExitCode: intPtr(0)})
	if err != nil {
		t.Fatalf("Analyze returned error: %v", err)
	}
	b, _ := json.Marshal(report)
	s := string(b)
	if strings.Contains(s, "abc123") || strings.Contains(s, "hunter2") {
		t.Fatalf("secret leaked into enriched report: %s", s)
	}
	if !strings.Contains(s, "[REDACTED]") {
		t.Fatalf("expected redaction marker in report: %s", s)
	}
	// also check process record
	for _, p := range report.Processes {
		if strings.Contains(p.Cmdline, "abc123") || strings.Contains(p.Cmdline, "hunter2") {
			t.Fatalf("secret leaked in process record: %+v", p)
		}
	}
}

func TestAnalyzeDedupesPROC001AcrossRepresentations(t *testing.T) {
	// Same temp-path exec appears in collector report processes, collector timeline,
	// and raw JSONL events. Expect exactly one PROC001 finding.
	raw := RawArtifacts{
		CollectorReport: []byte(`{
			"schemaVersion":1,"status":"complete","monitor":true,"monitorFs":false,
			"network":{"status":"complete"},
			"processes":[{"pid":7,"ppid":1,"processKey":"7:10","startId":"10","exe":"/tmp/evil.bin","cmdline":"/tmp/evil.bin --run","uid":1000,"gid":1000,"firstSeen":"2026-12-11T00:00:01Z","lastSeen":"2026-12-11T00:00:01Z"}],
			"timeline":[{"ts":"2026-12-11T00:00:01Z","type":"process_seen","pid":7,"ppid":1,"processKey":"7:10","startId":"10","exe":"/tmp/evil.bin","cmdline":"/tmp/evil.bin --run"}],
			"warnings":[]
		}`),
		Events: []string{
			`{"ts":"2026-12-11T00:00:01Z","type":"process_seen","pid":7,"ppid":1,"processKey":"7:10","startId":"10","exe":"/tmp/evil.bin","cmdline":"/tmp/evil.bin --run","uid":1000,"gid":1000}`,
		},
	}
	report, err := Analyze(raw, FinalizeOptions{ContainerName: "c-dedupe-proc", ExitCode: intPtr(0)})
	if err != nil {
		t.Fatalf("Analyze returned error: %v", err)
	}
	count := 0
	for _, f := range report.Findings {
		if f.RuleID == "PROC001" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("expected exactly 1 PROC001 finding, got %d: %+v", count, report.Findings)
	}
}

func TestAnalyzeDedupesFS001AcrossRepresentations(t *testing.T) {
	// Same sensitive-path fs event appears in raw JSONL events and collector timeline.
	// Expect exactly one FS001 finding.
	raw := RawArtifacts{
		CollectorReport: []byte(`{
			"schemaVersion":1,"status":"complete","monitor":true,"monitorFs":true,
			"network":{"status":"complete"},
			"filesystem":{"status":"complete","enabled":true},
			"timeline":[{"ts":"2026-12-11T00:00:02Z","type":"fs_read","path":"/etc/shadow","pid":7,"processKey":"7:10"}],
			"warnings":[]
		}`),
		Events: []string{
			`{"ts":"2026-12-11T00:00:02Z","type":"fs_read","path":"/etc/shadow","pid":7,"processKey":"7:10"}`,
		},
	}
	report, err := Analyze(raw, FinalizeOptions{ContainerName: "c-dedupe-fs", ExitCode: intPtr(0)})
	if err != nil {
		t.Fatalf("Analyze returned error: %v", err)
	}
	count := 0
	for _, f := range report.Findings {
		if f.RuleID == "FS001" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("expected exactly 1 FS001 finding, got %d: %+v", count, report.Findings)
	}
}

func TestAnalyzeCorruptReportWithFSEventStillEmitsFS001ButDegraded(t *testing.T) {
	raw := RawArtifacts{
		CollectorReport: []byte(`{not json`),
		Events: []string{
			`{"ts":"2026-12-11T00:00:02Z","type":"fs_read","path":"/etc/shadow","pid":7,"processKey":"7:10"}`,
		},
	}
	report, err := Analyze(raw, FinalizeOptions{ContainerName: "c-corrupt-fs", ExitCode: intPtr(0)})
	if err != nil {
		t.Fatalf("Analyze should not hard-fail on corrupt report: %v", err)
	}
	if report == nil {
		t.Fatalf("expected report")
	}
	// Report must remain degraded.
	if report.Status != "error" && report.Status != "partial" {
		t.Fatalf("expected degraded status (error/partial), got %q", report.Status)
	}
	if len(report.Warnings) == 0 {
		t.Fatalf("expected warnings for corrupt report")
	}
	// Coverage must not be fabricated as complete.
	for _, c := range report.Coverage {
		if strings.EqualFold(c.Status, "complete") {
			t.Fatalf("coverage must not be fabricated as complete on corrupt report: %+v", report.Coverage)
		}
	}
	found := false
	for _, f := range report.Findings {
		if f.RuleID == "FS001" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected FS001 finding when fs evidence exists despite corrupt report, got %+v", report.Findings)
	}
}

func TestAnalyzeCorruptReportWithNetEventStillEmitsNET002ButDegraded(t *testing.T) {
	raw := RawArtifacts{
		CollectorReport: []byte(`{not json`),
		Events: []string{
			`{"ts":"2026-12-11T00:00:03Z","type":"connect_seen","pid":9,"processKey":"9:20","ip":"203.0.113.10","port":4444,"proto":"tcp"}`,
		},
	}
	report, err := Analyze(raw, FinalizeOptions{ContainerName: "c-corrupt-net", ExitCode: intPtr(0)})
	if err != nil {
		t.Fatalf("Analyze should not hard-fail on corrupt report: %v", err)
	}
	if report == nil {
		t.Fatalf("expected report")
	}
	if report.Status != "error" && report.Status != "partial" {
		t.Fatalf("expected degraded status (error/partial), got %q", report.Status)
	}
	if len(report.Warnings) == 0 {
		t.Fatalf("expected warnings for corrupt report")
	}
	for _, c := range report.Coverage {
		if strings.EqualFold(c.Status, "complete") {
			t.Fatalf("coverage must not be fabricated as complete on corrupt report: %+v", report.Coverage)
		}
	}
	found := false
	for _, f := range report.Findings {
		if f.RuleID == "NET002" {
			found = true
			if f.AffectedProcess != "9:20" {
				t.Fatalf("expected affected process to be preserved, got %+v", f)
			}
		}
	}
	if !found {
		t.Fatalf("expected NET002 finding when net evidence exists despite corrupt report, got %+v", report.Findings)
	}
}
