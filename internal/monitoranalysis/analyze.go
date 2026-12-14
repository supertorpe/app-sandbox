package monitoranalysis

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"
)

// Analyze consumes raw collector artifacts and produces a host-owned enriched
// monitor report. It is best-effort: corrupt/partial inputs yield partial/error
// coverage and warnings, never a panic.
func Analyze(raw RawArtifacts, opts FinalizeOptions) (*Report, error) {
	report := &Report{
		SchemaVersion: SchemaVersionEnriched,
		Status:        "error",
		Findings:      []Finding{},
		Processes:     []ProcessRecord{},
		Timeline:      []NormalizedEvent{},
		Warnings:      []string{},
	}

	// Carry over loader warnings.
	if strings.TrimSpace(raw.Warnings) != "" {
		// raw.Warnings may be a concatenated string; split into readable pieces.
		for _, part := range strings.Split(raw.Warnings, ";") {
			part = strings.TrimSpace(part)
			if part != "" {
				report.Warnings = append(report.Warnings, part)
			}
		}
	}

	var collectorReport map[string]interface{}
	collectorCorrupt := false
	if len(raw.CollectorReport) > 0 {
		if err := json.Unmarshal(raw.CollectorReport, &collectorReport); err != nil {
			collectorCorrupt = true
			report.Warnings = append(report.Warnings, "Corrupt collector report")
		}
	} else {
		// missing collector report
		report.Warnings = append(report.Warnings, "No collector report found")
	}

	// Parse JSONL events (best-effort).
	parsedEvents, eventWarnings := parseJSONLEvents(raw.Events)
	report.Warnings = append(report.Warnings, eventWarnings...)

	// Copy base fields from collector report when available.
	if collectorReport != nil {
		copyBaseFields(report, collectorReport)
	}
	// Host-side finalizer is authoritative for exit code when provided.
	if opts.ExitCode != nil {
		report.ExitCode = *opts.ExitCode
	}

	// Normalize timeline: JSONL events first, then collector timeline entries.
	normalized := normalizeEvents(parsedEvents)
	collectorTimeline := normalizeCollectorTimeline(collectorReport, int64(len(normalized)))
	report.Timeline = append(normalized, collectorTimeline...)

	// Build deduped processes list from collector report and observed events.
	report.Processes = buildProcesses(collectorReport, parsedEvents)

	// Compute coverage.
	if collectorCorrupt || collectorReport == nil {
		// If we have a corrupt/missing collector report but do have evidence of monitoring
		// (events), mark as partial/error conservatively.
		if collectorCorrupt {
			report.Coverage = errorCoverage()
		} else {
			// missing collector report
			report.Coverage = errorCoverage()
		}
	} else {
		report.Coverage = computeCoverage(collectorReport)
	}

	// If collector report was corrupt but we have valid events, keep coverage as error
	// (we cannot trust mechanism status) but still allow findings from events. The
	// overall status will be error/partial via coverage precedence.
	// For missing collector report with no info, error coverage is appropriate.

	collectorStatus := ""
	if collectorReport != nil {
		if s, ok := collectorReport["status"].(string); ok {
			collectorStatus = strings.ToLower(strings.TrimSpace(s))
		}
	}

	// Derive overall status from coverage.
	report.Status = deriveOverallStatus(report.Coverage)
	// If collector report was corrupt, ensure status reflects error.
	if collectorCorrupt {
		report.Status = "error"
		// ensure coverage is error
		if len(report.Coverage) == 0 {
			report.Coverage = errorCoverage()
		}
	} else if collectorStatus == "running" || collectorStatus == "active" {
		// Preserve in-progress lifecycle state; coverage still reports mechanism completeness.
		if report.Status != "error" {
			report.Status = "running"
		}
	}

	// Evaluate deterministic rules.
	findings := evaluateRules(report, collectorReport, parsedEvents, report.Timeline)
	report.Findings = findings

	// Apply redaction defense-in-depth to all text fields before returning.
	redactReport(report)

	// Ensure required non-nil slices.
	if report.Findings == nil {
		report.Findings = []Finding{}
	}
	if report.Processes == nil {
		report.Processes = []ProcessRecord{}
	}
	if report.Timeline == nil {
		report.Timeline = []NormalizedEvent{}
	}
	if report.Warnings == nil {
		report.Warnings = []string{}
	}

	// Keep the collector-provided status only when we couldn't derive (shouldn't happen),
	// but never emit "safe"/"clean".
	report.Status = sanitizeOverallStatus(report.Status, report.Coverage)

	_ = opts // reserved (container name / exit code) for future use
	return report, nil
}

func sanitizeOverallStatus(status string, coverage []CoverageEntry) string {
	lower := strings.ToLower(strings.TrimSpace(status))
	if lower == "safe" || lower == "clean" {
		return deriveOverallStatus(coverage)
	}
	if lower == "" {
		return deriveOverallStatus(coverage)
	}
	// normalize known values
	switch lower {
	case "error", "partial", "disabled", "complete":
		return lower
	default:
		// unknown status; derive from coverage
		return deriveOverallStatus(coverage)
	}
}

type parsedEvent struct {
	Seq int64
	Raw string
	Obj map[string]interface{}
	Bad bool
}

func parseJSONLEvents(lines []string) ([]parsedEvent, []string) {
	out := make([]parsedEvent, 0, len(lines))
	warnings := []string{}
	for i, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		seq := int64(i + 1)
		var obj map[string]interface{}
		if err := json.Unmarshal([]byte(line), &obj); err != nil {
			warnings = append(warnings, fmt.Sprintf("malformed event line %d", seq))
			out = append(out, parsedEvent{Seq: seq, Raw: line, Bad: true})
			continue
		}
		out = append(out, parsedEvent{Seq: seq, Raw: line, Obj: obj})
	}
	return out, warnings
}

func normalizeEvents(events []parsedEvent) []NormalizedEvent {
	result := make([]NormalizedEvent, 0, len(events))
	for _, ev := range events {
		if ev.Bad {
			continue
		}
		ne := NormalizedEvent{
			Seq: ev.Seq,
		}
		ne.EventID = stableEventID(ev.Seq, ev.Raw, ev.Obj)
		ne.TS = stringField(ev.Obj, "ts")
		ne.Type = stringField(ev.Obj, "type")
		ne.Source = inferSource(ne.Type, ev.Obj)
		ne.ProcessKey = stringField(ev.Obj, "processKey")
		ne.PID = intField(ev.Obj, "pid")
		ne.ElapsedMs = int64Field(ev.Obj, "elapsedMs")
		// Payload: keep the original object as payload (will be redacted later)
		if payload, err := json.Marshal(ev.Obj); err == nil {
			ne.Payload = json.RawMessage(payload)
		}
		// Ensure ts fallback
		if ne.TS == "" {
			ne.TS = stringField(ev.Obj, "time")
		}
		result = append(result, ne)
	}
	return result
}

func normalizeCollectorTimeline(collectorReport map[string]interface{}, seqOffset int64) []NormalizedEvent {
	if collectorReport == nil {
		return nil
	}
	tl, ok := collectorReport["timeline"].([]interface{})
	if !ok || len(tl) == 0 {
		return nil
	}
	out := make([]NormalizedEvent, 0, len(tl))
	for i, item := range tl {
		obj, ok := item.(map[string]interface{})
		if !ok {
			continue
		}
		seq := seqOffset + int64(i) + 1
		rawBytes, _ := json.Marshal(obj)
		ne := NormalizedEvent{
			Seq:        seq,
			EventID:    stableEventID(seq, string(rawBytes), obj),
			TS:         stringField(obj, "ts"),
			Type:       stringField(obj, "type"),
			Source:     inferSource(stringField(obj, "type"), obj),
			ProcessKey: stringField(obj, "processKey"),
			PID:        intField(obj, "pid"),
			ElapsedMs:  int64Field(obj, "elapsedMs"),
		}
		if len(rawBytes) > 0 {
			ne.Payload = json.RawMessage(rawBytes)
		}
		out = append(out, ne)
	}
	return out
}

func stableEventID(seq int64, raw string, obj map[string]interface{}) string {
	// Prefer explicit id from object
	if obj != nil {
		if id := stringField(obj, "eventID"); id != "" {
			return id
		}
		if id := stringField(obj, "id"); id != "" {
			return id
		}
	}
	if seq > 0 && strings.TrimSpace(raw) != "" {
		h := sha256.Sum256([]byte(fmt.Sprintf("%d|%s", seq, raw)))
		return fmt.Sprintf("ev-%d-%s", seq, hex.EncodeToString(h[:6]))
	}
	if strings.TrimSpace(raw) != "" {
		h := sha256.Sum256([]byte(raw))
		return "ev-" + hex.EncodeToString(h[:8])
	}
	return fmt.Sprintf("ev-%d", seq)
}

func inferSource(eventType string, obj map[string]interface{}) string {
	if s := stringField(obj, "source"); s != "" {
		return s
	}
	switch strings.ToLower(eventType) {
	case "process_seen", "process_gone":
		return "procfs"
	case "connect_seen", "net_connect", "net_connect_seen":
		return "net_sample"
	case "exec", "fs_read", "fs_write", "fs_denied", "fs_open", "fs_access":
		return "strace_fs"
	case "resource_sample":
		return "resource"
	default:
		if strings.HasPrefix(strings.ToLower(eventType), "net_") {
			return "net_sample"
		}
		if strings.HasPrefix(strings.ToLower(eventType), "fs_") {
			return "strace_fs"
		}
		if strings.HasPrefix(strings.ToLower(eventType), "process_") {
			return "procfs"
		}
		return "system"
	}
}
func copyBaseFields(report *Report, collectorReport map[string]interface{}) {
	if status, ok := collectorReport["status"].(string); ok {
		report.Status = status
	}
	if monitor, ok := collectorReport["monitor"].(bool); ok {
		report.Monitor = monitor
	}
	if monitorFs, ok := collectorReport["monitorFs"].(bool); ok {
		report.MonitorFS = monitorFs
	}
	if startedAt, ok := collectorReport["startedAt"].(string); ok {
		if t, err := time.Parse(time.RFC3339, startedAt); err == nil {
			report.StartedAt = t
		}
	}
	if finishedAt, ok := collectorReport["finishedAt"].(string); ok {
		if t, err := time.Parse(time.RFC3339, finishedAt); err == nil {
			report.FinishedAt = t
		}
	}
	if exitCode, ok := collectorReport["exitCode"].(float64); ok {
		report.ExitCode = int(exitCode)
	}
	if network, ok := collectorReport["network"].(map[string]interface{}); ok {
		if b, err := json.Marshal(network); err == nil {
			report.Network = b
		}
	}
	if filesystem, ok := collectorReport["filesystem"].(map[string]interface{}); ok {
		if b, err := json.Marshal(filesystem); err == nil {
			report.Filesystem = b
		}
	}
	if resources, ok := collectorReport["resources"].(map[string]interface{}); ok {
		if b, err := json.Marshal(resources); err == nil {
			report.Resources = b
		}
	}
	if warnings, ok := collectorReport["warnings"].([]interface{}); ok {
		for _, w := range warnings {
			if warning, ok := w.(string); ok {
				report.Warnings = append(report.Warnings, warning)
			}
		}
	}
}

func buildProcesses(collectorReport map[string]interface{}, events []parsedEvent) []ProcessRecord {
	byKey := map[string]ProcessRecord{}
	order := []string{}

	add := func(rec ProcessRecord) {
		if rec.ProcessKey == "" {
			// fallback key
			if rec.PID > 0 && rec.StartID != "" {
				rec.ProcessKey = fmt.Sprintf("%d:%s", rec.PID, rec.StartID)
			} else if rec.PID > 0 {
				rec.ProcessKey = fmt.Sprintf("pid:%d", rec.PID)
			} else if rec.ExePath != "" {
				rec.ProcessKey = "exe:" + rec.ExePath
			} else {
				rec.ProcessKey = fmt.Sprintf("unknown:%d", len(order))
			}
		}
		existing, ok := byKey[rec.ProcessKey]
		if !ok {
			byKey[rec.ProcessKey] = rec
			order = append(order, rec.ProcessKey)
			return
		}
		// merge: prefer non-empty fields, keep earliest firstSeen, latest lastSeen
		if existing.ExePath == "" {
			existing.ExePath = rec.ExePath
		}
		if existing.Cmdline == "" {
			existing.Cmdline = rec.Cmdline
		}
		if existing.Cwd == "" {
			existing.Cwd = rec.Cwd
		}
		if existing.State == "" {
			existing.State = rec.State
		}
		if existing.PPID == 0 {
			existing.PPID = rec.PPID
		}
		if existing.UID == 0 {
			existing.UID = rec.UID
		}
		if existing.GID == 0 {
			existing.GID = rec.GID
		}
		if existing.StartID == "" {
			existing.StartID = rec.StartID
		}
		if existing.FirstSeen == "" || (rec.FirstSeen != "" && rec.FirstSeen < existing.FirstSeen) {
			existing.FirstSeen = rec.FirstSeen
		}
		if rec.LastSeen > existing.LastSeen {
			existing.LastSeen = rec.LastSeen
		}
		byKey[rec.ProcessKey] = existing
	}

	// From collector report
	if collectorReport != nil {
		if processes, ok := collectorReport["processes"].([]interface{}); ok {
			for _, p := range processes {
				pm, ok := p.(map[string]interface{})
				if !ok {
					continue
				}
				rec := processRecordFromMap(pm)
				add(rec)
			}
		}
	}

	// From events (process_seen gives us process context)
	for _, ev := range events {
		if ev.Bad || ev.Obj == nil {
			continue
		}
		typ := stringField(ev.Obj, "type")
		if typ != "process_seen" && typ != "process_gone" && typ != "exec" {
			continue
		}
		rec := ProcessRecord{
			PID:        intField(ev.Obj, "pid"),
			PPID:       intField(ev.Obj, "ppid"),
			StartID:    stringField(ev.Obj, "startId"),
			ProcessKey: stringField(ev.Obj, "processKey"),
			ExePath:    firstNonEmpty(stringField(ev.Obj, "exe"), stringField(ev.Obj, "exePath"), stringField(ev.Obj, "path")),
			Cmdline:    stringField(ev.Obj, "cmdline"),
			UID:        intField(ev.Obj, "uid"),
			GID:        intField(ev.Obj, "gid"),
			Cwd:        stringField(ev.Obj, "cwd"),
			State:      stringField(ev.Obj, "state"),
		}
		ts := stringField(ev.Obj, "ts")
		if ts != "" {
			rec.FirstSeen = ts
			rec.LastSeen = ts
		}
		// Only add if we have meaningful identity
		if rec.ProcessKey != "" || rec.PID > 0 || rec.ExePath != "" {
			add(rec)
		}
	}

	out := make([]ProcessRecord, 0, len(order))
	for _, k := range order {
		out = append(out, byKey[k])
	}
	return out
}

func processRecordFromMap(pm map[string]interface{}) ProcessRecord {
	rec := ProcessRecord{
		PID:        intField(pm, "pid"),
		PPID:       intField(pm, "ppid"),
		StartID:    stringField(pm, "startId"),
		ProcessKey: stringField(pm, "processKey"),
		ExePath:    firstNonEmpty(stringField(pm, "exe"), stringField(pm, "exePath")),
		UID:        intField(pm, "uid"),
		GID:        intField(pm, "gid"),
		Cwd:        stringField(pm, "cwd"),
		State:      stringField(pm, "state"),
		ExeDev:     stringField(pm, "exeDev"),
		ExeInode:   stringField(pm, "exeInode"),
		SHA256:     stringField(pm, "sha256"),
		FirstSeen:  stringField(pm, "firstSeen"),
		LastSeen:   stringField(pm, "lastSeen"),
	}
	// cmdline can be string or array
	if cmd, ok := pm["cmdline"].(string); ok {
		rec.Cmdline = cmd
	} else if arr, ok := pm["cmdline"].([]interface{}); ok {
		parts := make([]string, 0, len(arr))
		for _, a := range arr {
			if s, ok := a.(string); ok {
				parts = append(parts, s)
			}
		}
		rec.Cmdline = strings.Join(parts, " ")
	}
	return rec
}
func evaluateRules(report *Report, collectorReport map[string]interface{}, events []parsedEvent, timeline []NormalizedEvent) []Finding {
	findings := []Finding{}
	seen := map[string]bool{} // semantic dedupe

	addFinding := func(f Finding) {
		key := findingDedupeKey(f)
		if key == "" {
			key = f.RuleID + "|" + f.AffectedProcess + "|" + f.Title + "|" + strings.Join(f.EvidenceRefs, ",")
		}
		if seen[key] {
			return
		}
		seen[key] = true
		if f.ID == "" {
			f.ID = fmt.Sprintf("finding-%d", len(findings)+1)
		}
		findings = append(findings, f)
	}

	monitorEnabled := report.Monitor
	monitorFS := report.MonitorFS
	if collectorReport != nil {
		if v, ok := collectorReport["monitor"].(bool); ok {
			monitorEnabled = v
		}
		if v, ok := collectorReport["monitorFs"].(bool); ok {
			monitorFS = v
		}
	}
	// When collector report is missing/corrupt, conservatively infer enablement
	// from observed evidence so rules can still emit. Do NOT fabricate coverage/status.
	if collectorReport == nil {
		if hasNetworkEvidence(events, timeline, collectorReport) {
			monitorEnabled = true
		}
		if hasFSEvidence(events, timeline) {
			monitorFS = true
		}
	}

	// PROC001: exec from temp-like paths (/tmp, /var/tmp, /dev/shm)
	// Canonical source: deduped process records; fall back to raw events.
	for _, p := range report.Processes {
		if isTempExecPath(p.ExePath) {
			evRefs, related := refsForProcess(timeline, p.ProcessKey, p.PID)
			addFinding(Finding{
				RuleID:          "PROC001",
				Severity:        "medium",
				Confidence:      "medium",
				Title:           "Process executed from temporary directory",
				Description:     fmt.Sprintf("Process (pid=%d, key=%s) executed from a temporary path %q. Execution from temporary directories can be benign (installers/tests) but is also a common tactic for transient payloads; confidence is based on observed path only.", p.PID, p.ProcessKey, p.ExePath),
				FirstSeen:       p.FirstSeen,
				LastSeen:        p.LastSeen,
				AffectedProcess: p.ProcessKey,
				EvidenceRefs:    append([]string{fmt.Sprintf("process:%s", p.ProcessKey)}, evRefs...),
				RelatedEventIDs: related,
				SuggestedNextSteps: []string{
					"Inspect the executable and its origin.",
					"Correlate with network and file-write activity for this process.",
					"Determine whether the temp-path execution was expected for this workload.",
				},
			})
		}
	}
	// Also look at raw events for exec/process_seen with temp paths (in case not in processes list)
	for _, ev := range events {
		if ev.Bad || ev.Obj == nil {
			continue
		}
		typ := stringField(ev.Obj, "type")
		if typ != "process_seen" && typ != "exec" && typ != "process_exec" {
			continue
		}
		exe := firstNonEmpty(stringField(ev.Obj, "exe"), stringField(ev.Obj, "exePath"), stringField(ev.Obj, "path"))
		if !isTempExecPath(exe) {
			continue
		}
		pkey := stringField(ev.Obj, "processKey")
		pid := intField(ev.Obj, "pid")
		ts := stringField(ev.Obj, "ts")
		evID := stableEventID(ev.Seq, ev.Raw, ev.Obj)
		addFinding(Finding{
			RuleID:          "PROC001",
			Severity:        "medium",
			Confidence:      "medium",
			Title:           "Process executed from temporary directory",
			Description:     fmt.Sprintf("Observed execution from temporary path %q (pid=%d). Execution from temporary directories can be benign (installers/tests) but is also a common tactic for transient payloads; confidence is based on observed path only.", exe, pid),
			FirstSeen:       ts,
			LastSeen:        ts,
			AffectedProcess: pkey,
			EvidenceRefs:    []string{fmt.Sprintf("event:%s", evID), fmt.Sprintf("exe:%s", exe)},
			RelatedEventIDs: []string{evID},
			SuggestedNextSteps: []string{
				"Inspect the executable and its origin.",
				"Correlate with network and file-write activity for this process.",
				"Determine whether the temp-path execution was expected for this workload.",
			},
		})
	}

	// FS001: sensitive/credential-like path access (when FS evidence/monitoring on)
	// Canonical source: normalized timeline (includes JSONL + collector timeline).
	if monitorFS {
		for _, te := range timeline {
			if !isFSEventType(te.Type) {
				continue
			}
			path := extractPathFromTimelineEvent(te)
			if !isSensitivePath(path) {
				continue
			}
			addFinding(Finding{
				RuleID:          "FS001",
				Severity:        "high",
				Confidence:      "medium",
				Title:           "Sensitive path accessed",
				Description:     fmt.Sprintf("Observed filesystem activity (%s) touching sensitive path %q. Access to credential or sensitive system paths may be expected for some workloads; review the accessing process and intent.", te.Type, path),
				FirstSeen:       te.TS,
				LastSeen:        te.TS,
				AffectedProcess: te.ProcessKey,
				EvidenceRefs:    []string{fmt.Sprintf("event:%s", te.EventID), fmt.Sprintf("path:%s", path)},
				RelatedEventIDs: []string{te.EventID},
				SuggestedNextSteps: []string{
					"Confirm whether this process should access this path.",
					"Check if the access was read, write, or execution.",
					"Review related process ancestry and network activity.",
				},
			})
		}
	}

	// FS002: shell startup/rc writes (when FS evidence/monitoring on)
	if monitorFS {
		for _, te := range timeline {
			if !isFSWriteEventType(te.Type) {
				continue
			}
			path := extractPathFromTimelineEvent(te)
			if !isShellRCPath(path) {
				continue
			}
			addFinding(Finding{
				RuleID:          "FS002",
				Severity:        "high",
				Confidence:      "medium",
				Title:           "Shell startup/rc file write observed",
				Description:     fmt.Sprintf("Observed write-like filesystem activity (%s) to shell startup/rc path %q. Modifying shell startup files can establish persistence but may also be legitimate configuration; review intent.", te.Type, path),
				FirstSeen:       te.TS,
				LastSeen:        te.TS,
				AffectedProcess: te.ProcessKey,
				EvidenceRefs:    []string{fmt.Sprintf("event:%s", te.EventID), fmt.Sprintf("path:%s", path)},
				RelatedEventIDs: []string{te.EventID},
				SuggestedNextSteps: []string{
					"Inspect the written content if available.",
					"Determine which process performed the write and why.",
					"Check for related persistence or execution behavior.",
				},
			})
		}
	}

	// NET002: unusual ports (baseline: flag non-80/443/53/123/22/8080/8443)
	// Canonical source: normalized timeline connect events + collector report connections (deduped semantically).
	if monitorEnabled {
		for _, te := range timeline {
			typ := strings.ToLower(strings.TrimSpace(te.Type))
			if typ != "connect_seen" && typ != "net_connect" && typ != "net_connect_seen" {
				continue
			}
			port := 0
			ip := ""
			proto := ""
			pid := te.PID
			pkey := te.ProcessKey
			if len(te.Payload) > 0 {
				var obj map[string]interface{}
				if err := json.Unmarshal(te.Payload, &obj); err == nil {
					port = intField(obj, "port")
					ip = stringField(obj, "ip")
					proto = stringField(obj, "proto")
					if pid == 0 {
						pid = intField(obj, "pid")
					}
					if pkey == "" {
						pkey = stringField(obj, "processKey")
					}
				}
			}
			if port == 0 || isCommonPort(port) {
				continue
			}
			confidence := "low"
			if pkey != "" || pid > 0 {
				confidence = "medium"
			}
			addFinding(Finding{
				RuleID:          "NET002",
				Severity:        "low",
				Confidence:      confidence,
				Title:           "Connection to uncommon port",
				Description:     fmt.Sprintf("Observed %s connection to %s:%d (port outside common baseline 22/53/80/123/443/8080/8443). This can be normal for application-specific services; confidence is %s because port-based heuristics are coarse and context is limited.", proto, ip, port, confidence),
				FirstSeen:       te.TS,
				LastSeen:        te.TS,
				AffectedProcess: pkey,
				EvidenceRefs:    []string{fmt.Sprintf("event:%s", te.EventID), fmt.Sprintf("dst:%s:%s:%d", proto, ip, port)},
				RelatedEventIDs: []string{te.EventID},
				SuggestedNextSteps: []string{
					"Identify the process that initiated the connection (if known).",
					"Validate whether the destination and port are expected for this workload.",
					"Review related DNS/connectivity evidence.",
				},
			})
		}
		// also check network.connections in collector report (deduped semantically)
		if collectorReport != nil {
			network, _ := collectorReport["network"].(map[string]interface{})
			if network != nil {
				conns, _ := network["connections"].([]interface{})
				for _, c := range conns {
					cm, ok := c.(map[string]interface{})
					if !ok {
						continue
					}
					port := intField(cm, "port")
					if port == 0 || isCommonPort(port) {
						continue
					}
					ip := stringField(cm, "ip")
					proto := stringField(cm, "proto")
					pkey := stringField(cm, "processKey")
					pid := intField(cm, "pid")
					ts := firstNonEmpty(stringField(cm, "firstSeen"), stringField(cm, "ts"))
					last := firstNonEmpty(stringField(cm, "lastSeen"), ts)
					confidence := "low"
					if pkey != "" || pid > 0 {
						confidence = "medium"
					}
					addFinding(Finding{
						RuleID:          "NET002",
						Severity:        "low",
						Confidence:      confidence,
						Title:           "Connection to uncommon port",
						Description:     fmt.Sprintf("Observed %s connection to %s:%d (port outside common baseline 22/53/80/123/443/8080/8443). This can be normal for application-specific services; confidence is %s because port-based heuristics are coarse and context is limited.", proto, ip, port, confidence),
						FirstSeen:       ts,
						LastSeen:        last,
						AffectedProcess: pkey,
						EvidenceRefs:    []string{fmt.Sprintf("connection:%s:%s:%d", proto, ip, port)},
						RelatedEventIDs: nil,
						SuggestedNextSteps: []string{
							"Identify the process that initiated the connection (if known).",
							"Validate whether the destination and port are expected for this workload.",
							"Review related DNS/connectivity evidence.",
						},
					})
				}
			}
		}
	}

	// BEH002: file created then executed (correlate FS + exec when evidence available)
	if monitorFS {
		writtenPaths := map[string]parsedEvent{}
		execPaths := map[string]parsedEvent{}
		for _, ev := range events {
			if ev.Bad || ev.Obj == nil {
				continue
			}
			typ := stringField(ev.Obj, "type")
			path := firstNonEmpty(stringField(ev.Obj, "path"), stringField(ev.Obj, "file"), stringField(ev.Obj, "name"), stringField(ev.Obj, "exe"))
			if path == "" {
				continue
			}
			if isFSWriteEventType(typ) || typ == "fs_create" {
				writtenPaths[path] = ev
			}
			if typ == "exec" || typ == "process_exec" {
				execPaths[path] = ev
			}
		}
		// also consider process_seen exec paths
		for _, p := range report.Processes {
			if p.ExePath != "" {
				// create a synthetic marker; only correlate if we also saw a write
				if _, ok := writtenPaths[p.ExePath]; ok {
					// build finding
					wev := writtenPaths[p.ExePath]
					wID := stableEventID(wev.Seq, wev.Raw, wev.Obj)
					ts := p.FirstSeen
					if ts == "" {
						ts = stringField(wev.Obj, "ts")
					}
					addFinding(Finding{
						RuleID:          "BEH002",
						Severity:        "high",
						Confidence:      "medium",
						Title:           "File written then executed",
						Description:     fmt.Sprintf("Observed a file at %q that was written/created and later executed. This correlation is based on matching paths in available FS and process evidence and may be benign (e.g. build artifacts); review the file origin and execution context.", p.ExePath),
						FirstSeen:       firstNonEmpty(stringField(wev.Obj, "ts"), ts),
						LastSeen:        firstNonEmpty(p.LastSeen, ts),
						AffectedProcess: p.ProcessKey,
						EvidenceRefs:    []string{fmt.Sprintf("write_event:%s", wID), fmt.Sprintf("process:%s", p.ProcessKey), fmt.Sprintf("path:%s", p.ExePath)},
						RelatedEventIDs: []string{wID},
						SuggestedNextSteps: []string{
							"Inspect the file contents and provenance.",
							"Determine which process created the file and which executed it.",
							"Check whether this create-then-exec pattern was expected for the workload.",
						},
					})
				}
			}
		}
		for path, wev := range writtenPaths {
			if eev, ok := execPaths[path]; ok {
				wID := stableEventID(wev.Seq, wev.Raw, wev.Obj)
				eID := stableEventID(eev.Seq, eev.Raw, eev.Obj)
				ts := firstNonEmpty(stringField(wev.Obj, "ts"), stringField(eev.Obj, "ts"))
				last := firstNonEmpty(stringField(eev.Obj, "ts"), ts)
				pkey := firstNonEmpty(stringField(eev.Obj, "processKey"), stringField(wev.Obj, "processKey"))
				addFinding(Finding{
					RuleID:          "BEH002",
					Severity:        "high",
					Confidence:      "medium",
					Title:           "File written then executed",
					Description:     fmt.Sprintf("Observed a file at %q that was written/created and later executed. This correlation is based on matching paths in available FS/exec evidence and may be benign (e.g. build artifacts); review the file origin and execution context.", path),
					FirstSeen:       ts,
					LastSeen:        last,
					AffectedProcess: pkey,
					EvidenceRefs:    []string{fmt.Sprintf("write_event:%s", wID), fmt.Sprintf("exec_event:%s", eID), fmt.Sprintf("path:%s", path)},
					RelatedEventIDs: []string{wID, eID},
					SuggestedNextSteps: []string{
						"Inspect the file contents and provenance.",
						"Determine which process created the file and which executed it.",
						"Check whether this create-then-exec pattern was expected for the workload.",
					},
				})
			}
		}
	}

	// Keep deterministic order: by RuleID then FirstSeen then Title
	sort.Slice(findings, func(i, j int) bool {
		if findings[i].RuleID != findings[j].RuleID {
			return findings[i].RuleID < findings[j].RuleID
		}
		if findings[i].FirstSeen != findings[j].FirstSeen {
			return findings[i].FirstSeen < findings[j].FirstSeen
		}
		if findings[i].Title != findings[j].Title {
			return findings[i].Title < findings[j].Title
		}
		return findings[i].AffectedProcess < findings[j].AffectedProcess
	})
	// reassign stable IDs after sort
	for i := range findings {
		findings[i].ID = fmt.Sprintf("finding-%d", i+1)
	}

	_ = monitorEnabled
	return findings
}
func isTempExecPath(path string) bool {
	if path == "" {
		return false
	}
	path = strings.TrimSpace(path)
	for _, prefix := range []string{"/tmp/", "/var/tmp/", "/dev/shm/"} {
		if strings.HasPrefix(path, prefix) {
			return true
		}
	}
	// also exact dirs (unlikely as exe but safe)
	for _, exact := range []string{"/tmp", "/var/tmp", "/dev/shm"} {
		if path == exact {
			return true
		}
	}
	return false
}

func isSensitivePath(path string) bool {
	if path == "" {
		return false
	}
	p := strings.TrimSpace(path)
	lower := strings.ToLower(p)
	// exact/dir sensitive
	sensitivePrefixes := []string{
		"/etc/shadow", "/etc/gshadow", "/etc/sudoers", "/etc/ssh/", "/root/.ssh/",
		"/proc/", // /proc/*/environ etc - sensitive-ish; keep conservative in description
		"/run/secrets", "/var/run/secrets",
	}
	for _, pref := range sensitivePrefixes {
		if lower == strings.TrimSuffix(pref, "/") || strings.HasPrefix(lower, pref) {
			// /proc is noisy; only flag environ/cmdline-like sensitive subpaths
			if pref == "/proc/" {
				if strings.Contains(lower, "/environ") || strings.Contains(lower, "/cmdline") || strings.Contains(lower, "/mem") {
					return true
				}
				continue
			}
			return true
		}
	}
	// name-based sensitive patterns
	base := lower
	if idx := strings.LastIndex(lower, "/"); idx >= 0 {
		base = lower[idx+1:]
	}
	sensitiveNames := []string{
		"id_rsa", "id_ed25519", "id_ecdsa", "id_dsa",
		".env", ".npmrc", ".pypirc", ".netrc", ".pgpass",
		"credentials", "credentials.json", "service-account.json",
		"authorized_keys", "known_hosts", "kubeconfig",
	}
	for _, name := range sensitiveNames {
		if base == name || strings.HasPrefix(base, name+".") {
			return true
		}
	}
	// dotdirs/files
	sensitiveContains := []string{
		"/.ssh/", "/.aws/credentials", "/.kube/config", "/.docker/config.json",
		"/.gnupg/", "/secrets/", "/private/",
	}
	for _, c := range sensitiveContains {
		if strings.Contains(lower, c) {
			return true
		}
	}
	// .pem/.key files can be sensitive; be conservative but flag
	if strings.HasSuffix(base, ".pem") || strings.HasSuffix(base, ".key") {
		return true
	}
	return false
}

func isShellRCPath(path string) bool {
	if path == "" {
		return false
	}
	p := strings.TrimSpace(path)
	lower := strings.ToLower(p)
	base := lower
	if idx := strings.LastIndex(lower, "/"); idx >= 0 {
		base = lower[idx+1:]
	}
	// shell startup/rc names
	rcNames := map[string]bool{
		".bashrc": true, ".bash_profile": true, ".profile": true,
		".zshrc": true, ".zprofile": true, ".zlogin": true, ".zlogout": true,
		".bash_login": true, ".bash_logout": true,
		".cshrc": true, ".tcshrc": true, ".kshrc": true,
	}
	if rcNames[base] {
		return true
	}
	// system-level
	systemPrefixes := []string{
		"/etc/profile", "/etc/profile.d/", "/etc/bash.bashrc", "/etc/zsh/",
		"/etc/rc.local", "/etc/cron", "/etc/cron.d/", "/etc/cron.daily/",
		"/etc/cron.hourly/", "/etc/cron.weekly/", "/etc/cron.monthly/",
	}
	for _, pref := range systemPrefixes {
		if lower == strings.TrimSuffix(pref, "/") || strings.HasPrefix(lower, pref) {
			return true
		}
	}
	// systemd user units / autostart
	if strings.Contains(lower, "/.config/systemd/user/") || strings.Contains(lower, "/.config/autostart/") {
		return true
	}
	return false
}

func isFSEventType(typ string) bool {
	switch strings.ToLower(strings.TrimSpace(typ)) {
	case "fs_read", "fs_write", "fs_open", "fs_access", "fs_denied", "fs_create", "exec", "open", "openat", "read", "write", "rename", "unlink":
		return true
	default:
		return strings.HasPrefix(strings.ToLower(typ), "fs_")
	}
}

func isFSWriteEventType(typ string) bool {
	switch strings.ToLower(strings.TrimSpace(typ)) {
	case "fs_write", "fs_create", "write", "rename", "unlink", "creat", "truncate":
		return true
	default:
		// be conservative: only explicit write/create
		return false
	}
}

func isCommonPort(port int) bool {
	switch port {
	case 80, 443, 53, 123, 22, 8080, 8443:
		return true
	default:
		return false
	}
}

func refsForProcess(timeline []NormalizedEvent, processKey string, pid int) ([]string, []string) {
	refs := []string{}
	ids := []string{}
	for _, ev := range timeline {
		if processKey != "" && ev.ProcessKey == processKey {
			ids = append(ids, ev.EventID)
			refs = append(refs, fmt.Sprintf("event:%s", ev.EventID))
		} else if pid > 0 && ev.PID == pid {
			ids = append(ids, ev.EventID)
			refs = append(refs, fmt.Sprintf("event:%s", ev.EventID))
		}
	}
	// limit noise
	if len(refs) > 10 {
		refs = refs[:10]
		ids = ids[:10]
	}
	return refs, ids
}

func extractPathFromTimelineEvent(ev NormalizedEvent) string {
	if len(ev.Payload) > 0 {
		var obj map[string]interface{}
		if err := json.Unmarshal(ev.Payload, &obj); err == nil {
			if p := firstNonEmpty(stringField(obj, "path"), stringField(obj, "file"), stringField(obj, "name")); p != "" {
				return p
			}
		}
	}
	return ""
}

func findingDedupeKey(f Finding) string {
	rule := strings.TrimSpace(f.RuleID)
	proc := strings.TrimSpace(f.AffectedProcess)
	// normalize process identity fallback
	if proc == "" {
		proc = "-"
	}
	switch rule {
	case "PROC001":
		exe := extractEvidenceValue(f.EvidenceRefs, "exe:")
		if exe == "" {
			exe = extractPathLikeFromDescription(f.Description)
		}
		return fmt.Sprintf("%s|proc=%s|exe=%s", rule, proc, normalizePathKey(exe))
	case "FS001", "FS002":
		path := extractEvidenceValue(f.EvidenceRefs, "path:")
		if path == "" {
			path = extractPathLikeFromDescription(f.Description)
		}
		return fmt.Sprintf("%s|proc=%s|path=%s", rule, proc, normalizePathKey(path))
	case "NET002":
		// prefer structured dst from evidence
		dst := extractEvidenceValue(f.EvidenceRefs, "dst:")
		if dst == "" {
			dst = extractEvidenceValue(f.EvidenceRefs, "connection:")
		}
		return fmt.Sprintf("%s|proc=%s|dst=%s", rule, proc, normalizeDstKey(dst))
	case "BEH002":
		path := extractEvidenceValue(f.EvidenceRefs, "path:")
		if path == "" {
			path = extractPathLikeFromDescription(f.Description)
		}
		return fmt.Sprintf("%s|proc=%s|path=%s", rule, proc, normalizePathKey(path))
	default:
		return ""
	}
}

func extractEvidenceValue(refs []string, prefix string) string {
	for _, r := range refs {
		if strings.HasPrefix(r, prefix) {
			return strings.TrimPrefix(r, prefix)
		}
	}
	return ""
}

func normalizePathKey(p string) string {
	p = strings.TrimSpace(p)
	p = strings.Trim(p, "\"'")
	if p == "" {
		return ""
	}
	// collapse repeated slashes
	for strings.Contains(p, "//") {
		p = strings.ReplaceAll(p, "//", "/")
	}
	return p
}

func normalizeDstKey(dst string) string {
	dst = strings.TrimSpace(dst)
	dst = strings.Trim(dst, "\"'")
	// connection:proto:ip:port or dst:proto:ip:port or dst:ip:port
	parts := strings.Split(dst, ":")
	// keep as-is but normalized
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		out = append(out, p)
	}
	return strings.ToLower(strings.Join(out, ":"))
}

func extractPathLikeFromDescription(desc string) string {
	// best-effort: extract first quoted path-looking token
	idx := strings.Index(desc, "\"")
	if idx >= 0 {
		rest := desc[idx+1:]
		end := strings.Index(rest, "\"")
		if end > 0 {
			return rest[:end]
		}
	}
	return ""
}

func hasFSEvidence(events []parsedEvent, timeline []NormalizedEvent) bool {
	for _, ev := range events {
		if ev.Bad || ev.Obj == nil {
			continue
		}
		if isFSEventType(stringField(ev.Obj, "type")) {
			return true
		}
	}
	for _, te := range timeline {
		if isFSEventType(te.Type) {
			return true
		}
	}
	return false
}

func hasNetworkEvidence(events []parsedEvent, timeline []NormalizedEvent, collectorReport map[string]interface{}) bool {
	for _, ev := range events {
		if ev.Bad || ev.Obj == nil {
			continue
		}
		typ := strings.ToLower(strings.TrimSpace(stringField(ev.Obj, "type")))
		if typ == "connect_seen" || typ == "net_connect" || typ == "net_connect_seen" || strings.HasPrefix(typ, "net_") {
			return true
		}
	}
	for _, te := range timeline {
		typ := strings.ToLower(strings.TrimSpace(te.Type))
		if typ == "connect_seen" || typ == "net_connect" || typ == "net_connect_seen" || strings.HasPrefix(typ, "net_") {
			return true
		}
	}
	if collectorReport != nil {
		if network, ok := collectorReport["network"].(map[string]interface{}); ok {
			if conns, ok := network["connections"].([]interface{}); ok && len(conns) > 0 {
				return true
			}
		}
	}
	return false
}

func stringField(obj map[string]interface{}, key string) string {
	if obj == nil {
		return ""
	}
	v, ok := obj[key]
	if !ok || v == nil {
		return ""
	}
	switch t := v.(type) {
	case string:
		return t
	case json.Number:
		return t.String()
	case float64:
		// avoid scientific notation for ints
		if t == float64(int64(t)) {
			return fmt.Sprintf("%d", int64(t))
		}
		return fmt.Sprintf("%v", t)
	default:
		return fmt.Sprintf("%v", t)
	}
}

func intField(obj map[string]interface{}, key string) int {
	if obj == nil {
		return 0
	}
	v, ok := obj[key]
	if !ok || v == nil {
		return 0
	}
	switch t := v.(type) {
	case float64:
		return int(t)
	case int:
		return t
	case int64:
		return int(t)
	case json.Number:
		n, _ := t.Int64()
		return int(n)
	case string:
		// best-effort
		var n int
		_, _ = fmt.Sscanf(strings.TrimSpace(t), "%d", &n)
		return n
	default:
		return 0
	}
}

func int64Field(obj map[string]interface{}, key string) int64 {
	if obj == nil {
		return 0
	}
	v, ok := obj[key]
	if !ok || v == nil {
		return 0
	}
	switch t := v.(type) {
	case float64:
		return int64(t)
	case int64:
		return t
	case int:
		return int64(t)
	case json.Number:
		n, _ := t.Int64()
		return n
	default:
		return 0
	}
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
func redactReport(report *Report) {
	// Processes
	for i := range report.Processes {
		report.Processes[i].Cmdline = redactCmdlineString(report.Processes[i].Cmdline)
		report.Processes[i].ExePath = redactText(report.Processes[i].ExePath)
		report.Processes[i].Cwd = redactText(report.Processes[i].Cwd)
	}

	// Timeline payloads
	for i := range report.Timeline {
		report.Timeline[i] = redactNormalizedEvent(report.Timeline[i])
	}

	// Findings
	for i := range report.Findings {
		report.Findings[i].Title = redactText(report.Findings[i].Title)
		report.Findings[i].Description = redactText(report.Findings[i].Description)
		report.Findings[i].AffectedProcess = redactText(report.Findings[i].AffectedProcess)
		for j := range report.Findings[i].EvidenceRefs {
			report.Findings[i].EvidenceRefs[j] = redactText(report.Findings[i].EvidenceRefs[j])
		}
		for j := range report.Findings[i].SuggestedNextSteps {
			report.Findings[i].SuggestedNextSteps[j] = redactText(report.Findings[i].SuggestedNextSteps[j])
		}
		for j := range report.Findings[i].RelatedEventIDs {
			report.Findings[i].RelatedEventIDs[j] = redactText(report.Findings[i].RelatedEventIDs[j])
		}
	}

	// Warnings - may contain paths but unlikely to contain secrets; leave as-is.
	// Network/Filesystem/Resources are raw JSON from collector; apply best-effort redaction.
	report.Network = redactJSONRaw(report.Network)
	report.Filesystem = redactJSONRaw(report.Filesystem)
	report.Resources = redactJSONRaw(report.Resources)
}

func redactNormalizedEvent(ev NormalizedEvent) NormalizedEvent {
	// Redact known fields
	ev.ProcessKey = redactText(ev.ProcessKey)
	if len(ev.Payload) == 0 {
		return ev
	}
	var obj map[string]interface{}
	if err := json.Unmarshal(ev.Payload, &obj); err != nil {
		// Can't parse; apply text redaction to raw string
		redacted := redactText(string(ev.Payload))
		ev.Payload = json.RawMessage(redacted)
		return ev
	}
	obj = redactMapStrings(obj)
	b, err := json.Marshal(obj)
	if err == nil {
		ev.Payload = json.RawMessage(b)
	}
	// also update top-level fields if payload carried them
	if v, ok := obj["processKey"].(string); ok {
		ev.ProcessKey = v
	}
	return ev
}

func redactMapStrings(m map[string]interface{}) map[string]interface{} {
	for k, v := range m {
		switch tv := v.(type) {
		case string:
			if isSensitiveFieldName(k) || looksLikeCmdlineField(k) {
				if looksLikeCmdlineField(k) {
					m[k] = redactCmdlineString(tv)
				} else {
					m[k] = redactText(tv)
				}
			} else {
				m[k] = redactText(tv)
			}
		case map[string]interface{}:
			m[k] = redactMapStrings(tv)
		case []interface{}:
			for i, item := range tv {
				switch ti := item.(type) {
				case string:
					tv[i] = redactText(ti)
				case map[string]interface{}:
					tv[i] = redactMapStrings(ti)
				}
			}
			m[k] = tv
		}
	}
	return m
}

func redactJSONRaw(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return raw
	}
	var obj interface{}
	if err := json.Unmarshal(raw, &obj); err != nil {
		return json.RawMessage(redactText(string(raw)))
	}
	obj = redactInterfaceStrings(obj)
	b, err := json.Marshal(obj)
	if err != nil {
		return raw
	}
	return json.RawMessage(b)
}

func redactInterfaceStrings(v interface{}) interface{} {
	switch tv := v.(type) {
	case map[string]interface{}:
		return redactMapStrings(tv)
	case []interface{}:
		for i, item := range tv {
			tv[i] = redactInterfaceStrings(item)
		}
		return tv
	case string:
		return redactText(tv)
	default:
		return v
	}
}

func isSensitiveFieldName(key string) bool {
	lower := strings.ToLower(key)
	if strings.Contains(lower, "cmdline") || strings.Contains(lower, "command") {
		return true
	}
	if strings.Contains(lower, "env") {
		return true
	}
	return false
}

func looksLikeCmdlineField(key string) bool {
	lower := strings.ToLower(key)
	return lower == "cmdline" || lower == "command" || lower == "cmd"
}

func redactCmdlineString(s string) string {
	if strings.TrimSpace(s) == "" {
		return s
	}
	// If it looks already redacted, still run through for safety.
	redacted, _ := RedactCmdline(splitCmdline(s), MAX_CMDLINE_LEN)
	return redacted
}

func splitCmdline(s string) []string {
	// Simple split; preserves quoted segments poorly but matches existing finalize behavior.
	// Use strings.Fields as baseline.
	return strings.Fields(s)
}

func redactText(s string) string {
	if s == "" {
		return s
	}
	// Quick check: if no suspicious markers, return as-is.
	lower := strings.ToLower(s)
	if !strings.Contains(lower, "token") && !strings.Contains(lower, "password") && !strings.Contains(lower, "secret") && !strings.Contains(lower, "key") && !strings.Contains(lower, "://") && !strings.Contains(lower, "authorization") && !strings.Contains(lower, "bearer") && !strings.Contains(lower, "credential") {
		return s
	}
	// Apply redaction on tokens/URL-like segments while preserving overall structure.
	// Split by whitespace, redact each token, rejoin with single spaces.
	parts := strings.Fields(s)
	if len(parts) == 0 {
		return s
	}
	changed := false
	out := make([]string, 0, len(parts))
	// Handle --flag value pairs
	skipNext := false
	for i, p := range parts {
		if skipNext {
			skipNext = false
			out = append(out, "[REDACTED]")
			changed = true
			continue
		}
		lp := strings.ToLower(p)
		// bare sensitive flag followed by value
		bare := false
		for _, pref := range []string{"--password", "--token", "--secret", "--api-key"} {
			if lp == pref || (strings.HasPrefix(lp, pref) && !strings.Contains(p, "=")) {
				bare = true
				break
			}
		}
		if bare {
			out = append(out, p)
			if i+1 < len(parts) {
				skipNext = true
			}
			changed = true
			continue
		}
		rp, ch := redactArg(p)
		if ch {
			changed = true
		}
		out = append(out, rp)
	}
	if !changed {
		return s
	}
	return strings.Join(out, " ")
}
