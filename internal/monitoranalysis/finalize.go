package monitoranalysis

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

type FinalizeOptions struct {
	ContainerName string
	ExitCode      *int
}

func Finalize(monitorDir string, outputPath string, opts FinalizeOptions) (*Report, error) {
	artifacts, err := LoadRaw(monitorDir)
	if err != nil {
		return nil, err
	}

	report, err := Analyze(artifacts, opts)
	if err != nil {
		return nil, err
	}

	// Atomic write to host-controlled output path (outside monitor dir).
	outputDir := filepath.Dir(outputPath)
	if err := os.MkdirAll(outputDir, 0755); err != nil {
		return nil, err
	}

	tempPath := outputPath + ".tmp"
	reportBytes, err := json.Marshal(report)
	if err != nil {
		return nil, err
	}

	if err := os.WriteFile(tempPath, reportBytes, 0644); err != nil {
		return nil, err
	}

	if err := os.Rename(tempPath, outputPath); err != nil {
		return nil, err
	}

	return report, nil
}

func errorCoverage() []CoverageEntry {
	return []CoverageEntry{
		{Mechanism: "network_procfs", Status: "error"},
		{Mechanism: "filesystem_strace", Status: "error"},
		{Mechanism: "resources_probe", Status: "error"},
		{Mechanism: "process_procfs", Status: "error"},
	}
}

func computeCoverage(collectorReport map[string]interface{}) []CoverageEntry {
	coverage := []CoverageEntry{}

	// Network coverage
	monitorEnabled, _ := collectorReport["monitor"].(bool)
	networkStatus := "disabled"
	if monitorEnabled {
		networkStatus = "complete"
		if network, ok := collectorReport["network"].(map[string]interface{}); ok {
			if s, ok := network["status"].(string); ok && s != "" {
				networkStatus = normalizeCoverageStatus(s)
			}
		} else if s, ok := collectorReport["networkStatus"].(string); ok && s != "" {
			networkStatus = normalizeCoverageStatus(s)
		}
	}
	coverage = append(coverage, CoverageEntry{Mechanism: "network_procfs", Status: networkStatus})

	// Filesystem coverage
	monitorFsEnabled, _ := collectorReport["monitorFs"].(bool)
	fsStatus := "disabled"
	if monitorFsEnabled {
		fsStatus = "complete"
		if filesystem, ok := collectorReport["filesystem"].(map[string]interface{}); ok {
			if s, ok := filesystem["status"].(string); ok && s != "" {
				fsStatus = normalizeCoverageStatus(s)
			} else if unavailable, ok := filesystem["unavailable"].(bool); ok && unavailable {
				fsStatus = "unavailable"
			} else if errVal, ok := filesystem["error"].(string); ok && errVal != "" {
				fsStatus = "error"
			}
		} else if s, ok := collectorReport["fsStatus"].(string); ok && s != "" {
			fsStatus = normalizeCoverageStatus(s)
		}
	}
	coverage = append(coverage, CoverageEntry{Mechanism: "filesystem_strace", Status: fsStatus})

	// Resources coverage (if present)
	if resources, ok := collectorReport["resources"].(map[string]interface{}); ok {
		resStatus := "disabled"
		var resLimitations []string
		if s, ok := resources["status"].(string); ok && strings.TrimSpace(s) != "" {
			resStatus = normalizeCoverageStatus(s)
		} else if available, ok := resources["available"].(bool); ok && available {
			resStatus = "complete"
		} else {
			// Default stub (available=false, sampled=false) means not implemented/not sampled.
			// Treat as disabled so it doesn't force normal runs to partial.
			sampled, _ := resources["sampled"].(bool)
			if sampled {
				resStatus = "unavailable"
				resLimitations = []string{"resource sampling unavailable"}
			} else {
				resStatus = "disabled"
				resLimitations = []string{"resource sampling not implemented"}
			}
		}
		entry := CoverageEntry{Mechanism: "resources_probe", Status: resStatus}
		if len(resLimitations) > 0 {
			entry.Limitations = resLimitations
		}
		coverage = append(coverage, entry)
	} else {
		// If resources not present, mechanism not active.
		coverage = append(coverage, CoverageEntry{Mechanism: "resources_probe", Status: "disabled"})
	}

	// Process inventory coverage
	procStatus := "disabled"
	var procLimitations []string
	if monitorEnabled {
		if s, ok := collectorReport["processStatus"].(string); ok && strings.TrimSpace(s) != "" {
			procStatus = normalizeCoverageStatus(s)
		} else if procs, ok := collectorReport["processes"].([]interface{}); ok {
			// Presence of process list indicates collection happened.
			_ = procs
			procStatus = "complete"
		} else if _, ok := collectorReport["processesTotal"]; ok {
			procStatus = "complete"
		} else if _, ok := collectorReport["processEventsTotal"]; ok {
			procStatus = "complete"
		} else {
			// Legacy collector report without process inventory data.
			procStatus = "partial"
			procLimitations = []string{"process inventory not present in collector report"}
		}
	}
	procEntry := CoverageEntry{Mechanism: "process_procfs", Status: procStatus}
	if len(procLimitations) > 0 {
		procEntry.Limitations = procLimitations
	}
	coverage = append(coverage, procEntry)

	return coverage
}

func normalizeCoverageStatus(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "error", "failed", "failure":
		return "error"
	case "partial", "degraded":
		return "partial"
	case "disabled", "off":
		return "disabled"
	case "unavailable", "missing":
		return "unavailable"
	case "complete", "ok", "active", "success", "done":
		return "complete"
	default:
		// Unknown status - treat as partial to be safe
		return "partial"
	}
}

func deriveOverallStatus(coverage []CoverageEntry) string {
	if len(coverage) == 0 {
		return "error"
	}

	// Determine enabled mechanisms: any status other than "disabled" is considered enabled.
	enabled := []CoverageEntry{}
	for _, c := range coverage {
		if c.Status != "disabled" {
			enabled = append(enabled, c)
		}
	}
	if len(enabled) == 0 {
		return "disabled"
	}

	// Precedence for enabled mechanisms: error > partial > disabled > complete
	// (disabled shouldn't appear in enabled, but handle defensively)
	// Treat "unavailable" as partial for precedence (enabled mechanism that couldn't observe).
	hasError := false
	hasPartial := false
	allComplete := true
	for _, c := range enabled {
		switch c.Status {
		case "error":
			hasError = true
			allComplete = false
		case "partial", "unavailable":
			hasPartial = true
			allComplete = false
		case "complete":
			// ok
		default:
			// unknown status counts as partial
			hasPartial = true
			allComplete = false
		}
	}

	if hasError {
		return "error"
	}
	if hasPartial {
		return "partial"
	}
	if allComplete {
		return "complete"
	}
	return "partial"
}
