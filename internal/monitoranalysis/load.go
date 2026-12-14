package monitoranalysis

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type RawArtifacts struct {
	CollectorReport []byte
	Events          []string
	Warnings        string
	FsTraceMissing  bool
}

func LoadRaw(monitorDir string) (RawArtifacts, error) {
	artifacts := RawArtifacts{}

	reportPath := filepath.Join(monitorDir, "monitor-report.json")
	report, err := os.ReadFile(reportPath)
	if err == nil {
		artifacts.CollectorReport = report
	} else {
		artifacts.Warnings += "Missing monitor-report.json; "
	}

	eventsPath := filepath.Join(monitorDir, "events.jsonl")
	f, err := os.Open(eventsPath)
	if err == nil {
		defer f.Close()
		scanner := bufio.NewScanner(f)
		// Allow reasonably large JSONL lines while keeping memory bounded.
		scanner.Buffer(make([]byte, 0, 64*1024), 2*1024*1024)
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line == "" {
				continue
			}
			artifacts.Events = append(artifacts.Events, line)
		}
		if err := scanner.Err(); err != nil {
			artifacts.Warnings += fmt.Sprintf("events.jsonl read error: %v; ", err)
		}
	} else if !os.IsNotExist(err) {
		artifacts.Warnings += fmt.Sprintf("events.jsonl open error: %v; ", err)
	}

	tracePath := filepath.Join(monitorDir, "fs.trace")
	if _, err := os.Stat(tracePath); os.IsNotExist(err) {
		artifacts.FsTraceMissing = true
		// Only warn when FS monitoring was enabled; absence is expected for default
		// monitor-on/monitorFs-off runs. If the collector report is missing/corrupt
		// we can't know, so avoid a spurious warning (missing-report is warned above).
		monitorFs := false
		if len(artifacts.CollectorReport) > 0 {
			var meta struct {
				MonitorFS bool `json:"monitorFs"`
			}
			if err := json.Unmarshal(artifacts.CollectorReport, &meta); err == nil {
				monitorFs = meta.MonitorFS
			}
		}
		if monitorFs {
			artifacts.Warnings += "Missing fs.trace; "
		}
	}

	return artifacts, nil
}
