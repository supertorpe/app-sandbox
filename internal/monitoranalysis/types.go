package monitoranalysis

import (
	"encoding/json"
	"time"
)

const (
	SchemaVersionV1       = 1
	SchemaVersionEnriched = 2
)

type Report struct {
	SchemaVersion int                    `json:"schemaVersion"`
	Status        string                 `json:"status"`
	Monitor       bool                   `json:"monitor"`
	MonitorFS     bool                   `json:"monitorFs"`
	StartedAt     time.Time              `json:"startedAt,omitempty"`
	FinishedAt    time.Time              `json:"finishedAt,omitempty"`
	ExitCode      int                    `json:"exitCode,omitempty"`
	Network       json.RawMessage        `json:"network,omitempty"`
	Filesystem    json.RawMessage        `json:"filesystem,omitempty"`
	Resources     json.RawMessage        `json:"resources,omitempty"`
	Timeline      []NormalizedEvent      `json:"timeline,omitempty"`
	Warnings      []string               `json:"warnings,omitempty"`
	Coverage      []CoverageEntry        `json:"coverage,omitempty"`
	Findings      []Finding              `json:"findings,omitempty"`
	Processes     []ProcessRecord        `json:"processes,omitempty"`
	Integrity     map[string]interface{} `json:"integrity,omitempty"`
}

type CoverageEntry struct {
	Mechanism   string   `json:"mechanism"`
	Status      string   `json:"status"`
	Method      string   `json:"method,omitempty"`
	Limitations []string `json:"limitations,omitempty"`
	Warnings    []string `json:"warnings,omitempty"`
}

type Finding struct {
	ID                 string   `json:"id,omitempty"`
	RuleID             string   `json:"ruleID,omitempty"`
	Severity           string   `json:"severity,omitempty"`
	Confidence         string   `json:"confidence,omitempty"`
	Title              string   `json:"title,omitempty"`
	Description        string   `json:"description,omitempty"`
	FirstSeen          string   `json:"firstSeen,omitempty"`
	LastSeen           string   `json:"lastSeen,omitempty"`
	AffectedProcess    string   `json:"affectedProcess,omitempty"`
	EvidenceRefs       []string `json:"evidenceRefs,omitempty"`
	RelatedEventIDs    []string `json:"relatedEventIDs,omitempty"`
	SuggestedNextSteps []string `json:"suggestedNextSteps,omitempty"`
}

type ProcessRecord struct {
	PID        int    `json:"pid"`
	PPID       int    `json:"ppid"`
	StartID    string `json:"startID,omitempty"`
	ProcessKey string `json:"processKey,omitempty"`
	ExePath    string `json:"exePath,omitempty"`
	Cmdline    string `json:"cmdline,omitempty"`
	UID        int    `json:"uid,omitempty"`
	GID        int    `json:"gid,omitempty"`
	Cwd        string `json:"cwd,omitempty"`
	State      string `json:"state,omitempty"`
	ExeDev     string `json:"exeDev,omitempty"`
	ExeInode   string `json:"exeInode,omitempty"`
	SHA256     string `json:"sha256,omitempty"`
	FirstSeen  string `json:"firstSeen,omitempty"`
	LastSeen   string `json:"lastSeen,omitempty"`
}

type NormalizedEvent struct {
	EventID    string          `json:"eventID"`
	Seq        int64           `json:"seq"`
	TS         string          `json:"ts"`
	ElapsedMs  int64           `json:"elapsedMs,omitempty"`
	Source     string          `json:"source"`
	Type       string          `json:"type"`
	ProcessKey string          `json:"processKey,omitempty"`
	PID        int             `json:"pid,omitempty"`
	Payload    json.RawMessage `json:"payload,omitempty"`
}
