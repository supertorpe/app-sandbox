package domain

import (
	"fmt"
	"strings"
)

// ExplicitFlags represents explicit flag settings.
type ExplicitFlags struct {
	ShellMode     bool `json:"shell_mode" toml:"shell_mode"`
	ShmSize       bool `json:"shm_size" toml:"shm_size"`
	TmpSize       bool `json:"tmp_size" toml:"tmp_size"`
	Memory        bool `json:"memory" toml:"memory"`
	PidsLimit     bool `json:"pids_limit" toml:"pids_limit"`
	Keep          bool `json:"keep" toml:"keep"`
	KeepOnFailure bool `json:"keep_on_failure" toml:"keep_on_failure"`
	Audit         bool `json:"audit" toml:"audit"`
	Monitor       bool `json:"monitor" toml:"monitor"`
	MonitorFS     bool `json:"monitor_fs" toml:"monitor_fs"`
}

// RunSpec represents the configuration for running a sandbox.
type RunSpec struct {
	ShellMode     bool          `json:"shell_mode" toml:"shell_mode"`
	Monitor       *bool         `json:"monitor,omitempty" toml:"monitor,omitempty"`
	MonitorFS     *bool         `json:"monitor_fs,omitempty" toml:"monitor_fs,omitempty"`
	Image         *string       `json:"image,omitempty" toml:"image,omitempty"`
	DockerHost    *string       `json:"docker_host,omitempty" toml:"docker_host,omitempty"`
	ShareDir      *string       `json:"share_dir" toml:"share_dir"`
	ShareMode     string        `json:"share_mode" toml:"share_mode"`
	Inputs        []string      `json:"inputs" toml:"inputs"`
	Output        *string       `json:"output" toml:"output"`
	Profile       *string       `json:"profile" toml:"profile"`
	Resolution    string        `json:"resolution" toml:"resolution"`
	DPI           *string       `json:"dpi" toml:"dpi"`
	ShmSize       string        `json:"shm_size" toml:"shm_size"`
	TmpSize       string        `json:"tmp_size" toml:"tmp_size"`
	Memory        *string       `json:"memory" toml:"memory"`
	CPUs          *string       `json:"cpus" toml:"cpus"`
	PidsLimit     int           `json:"pids_limit" toml:"pids_limit"`
	EnvVars       []string      `json:"env_vars" toml:"env_vars"`
	EnvFiles      []string      `json:"env_files" toml:"env_files"`
	Workdir       *string       `json:"workdir" toml:"workdir"`
	Runtime       *string       `json:"runtime" toml:"runtime"`
	InnerSandbox  string        `json:"inner_sandbox" toml:"inner_sandbox"`
	Preset        *string       `json:"preset" toml:"preset"`
	Keep          bool          `json:"keep" toml:"keep"`
	KeepOnFailure bool          `json:"keep_on_failure" toml:"keep_on_failure"`
	Audit         bool          `json:"audit" toml:"audit"`
	AuditReport   *string       `json:"audit_report" toml:"audit_report"`
	Clipboard     string        `json:"clipboard" toml:"clipboard"`
	Audio         string        `json:"audio" toml:"audio"`
	GPU           bool          `json:"gpu" toml:"gpu"`
	Verbose       bool          `json:"verbose" toml:"verbose"`
	Diagnose      bool          `json:"diagnose" toml:"diagnose"`
	Port          *int          `json:"port" toml:"port"`
	Bind          string        `json:"bind" toml:"bind"`
	Name          *string       `json:"name" toml:"name"`
	Build         bool          `json:"build" toml:"build"`
	AppPath       *string       `json:"app_path" toml:"app_path"`
	AppArgs       []string      `json:"app_args" toml:"app_args"`
	Explicit      ExplicitFlags `json:"explicit" toml:"explicit"`
}

// ImageName returns the trimmed image name or empty string.
func (s *RunSpec) ImageName() string {
	if s.Image == nil {
		return ""
	}
	return strings.TrimSpace(*s.Image)
}

// NormalizeImageName returns nil for nil or trimmed-empty strings, else pointer to trimmed value.
func NormalizeImageName(v *string) *string {
	if v == nil {
		return nil
	}
	trimmed := strings.TrimSpace(*v)
	if trimmed == "" {
		return nil
	}
	return &trimmed
}

// NormalizeDockerHost returns nil for nil or trimmed-empty strings, else pointer to trimmed value.
func NormalizeDockerHost(v *string) *string {
	if v == nil {
		return nil
	}
	trimmed := strings.TrimSpace(*v)
	if trimmed == "" {
		return nil
	}
	return &trimmed
}

// BoolPtr returns a pointer to the given boolean value.
func BoolPtr(v bool) *bool { return &v }

// MonitorEnabled returns true if network monitoring is enabled (nil or true).
func (s *RunSpec) MonitorEnabled() bool { return s.Monitor == nil || *s.Monitor }

// MonitorFSEnabled returns true if filesystem monitoring is enabled (true).
func (s *RunSpec) MonitorFSEnabled() bool { return s.MonitorFS != nil && *s.MonitorFS }

// Normalize normalizes the RunSpec fields.
func (s *RunSpec) Normalize() {
	s.Image = NormalizeImageName(s.Image)
	s.DockerHost = NormalizeDockerHost(s.DockerHost)
	if s.Monitor == nil {
		s.Monitor = BoolPtr(true)
	}
	if s.MonitorFS == nil {
		s.MonitorFS = BoolPtr(false)
	}
	if strings.TrimSpace(s.TmpSize) == "" {
		s.TmpSize = "1g"
	}
}

// DefaultRunSpec returns a default RunSpec.
func DefaultRunSpec() RunSpec {
	return RunSpec{
		ShellMode:     false,
		Monitor:       BoolPtr(true),
		MonitorFS:     BoolPtr(false),
		ShareDir:      nil,
		ShareMode:     "rw",
		Inputs:        []string{},
		Output:        nil,
		Profile:       nil,
		Resolution:    "1280x800x24",
		DPI:           nil,
		ShmSize:       "512m",
		TmpSize:       "1g",
		Memory:        nil,
		CPUs:          nil,
		PidsLimit:     512,
		EnvVars:       []string{},
		EnvFiles:      []string{},
		Workdir:       nil,
		Runtime:       nil,
		InnerSandbox:  "none",
		Preset:        nil,
		Keep:          false,
		KeepOnFailure: true,
		Audit:         true,
		AuditReport:   nil,
		Clipboard:     "on",
		Audio:         "none",
		GPU:           false,
		Verbose:       false,
		Diagnose:      false,
		Port:          nil,
		Bind:          "127.0.0.1",
		Name:          nil,
		Build:         false,
		AppPath:       nil,
		AppArgs:       []string{},
		Explicit:      ExplicitFlags{},
	}
}

// ApplyPreset applies the preset configuration to the RunSpec.
func (s *RunSpec) ApplyPreset() {
	if s.Preset == nil {
		return
	}
	switch *s.Preset {
	case "inspect":
		if !s.Explicit.KeepOnFailure {
			s.KeepOnFailure = true
		}
		if !s.Explicit.PidsLimit {
			s.PidsLimit = 256
		}
		if !s.Explicit.Memory {
			s.Memory = new(string)
			*s.Memory = "2g"
		}
		if !s.Explicit.ShmSize {
			s.ShmSize = "512m"
		}
		if !s.Explicit.Audit {
			s.Audit = true
		}
	case "shell":
		if !s.Explicit.ShellMode {
			s.ShellMode = true
		}
		if !s.Explicit.KeepOnFailure {
			s.KeepOnFailure = true
		}
		if !s.Explicit.ShmSize {
			s.ShmSize = "512m"
		}
	case "trusted":
		if !s.Explicit.ShmSize {
			s.ShmSize = "1g"
		}
	}
}

// ValidatedRunSpec represents a validated RunSpec.
type ValidatedRunSpec struct {
	Spec RunSpec `json:"spec" toml:"spec"`
}

// DangerousWarnings returns a list of dangerous warnings for the RunSpec.
func DangerousWarnings(s *RunSpec) []string {
	var w []string
	if s.Bind == "0.0.0.0" || s.Bind == "::" {
		w = append(w, "Bind address exposes noVNC beyond localhost (0.0.0.0/::).")
	}
	if s.GPU {
		w = append(w, "GPU passthrough (--gpu) exposes /dev/dri and increases host attack surface.")
	}
	if s.Audio == "pulse" || s.Audio == "pipewire" {
		w = append(w, fmt.Sprintf("Audio passthrough (%s) exposes host audio sockets.", s.Audio))
	}
	if s.ShareDir != nil && s.ShareMode == "rw" {
		w = append(w, "Read-write share directory increases host filesystem exposure.")
	}
	if s.Profile != nil {
		w = append(w, "Persistent profile directory stores data outside ephemeral container.")
	}
	if len(s.EnvVars) > 0 {
		w = append(w, "Config stores environment variables that may contain secrets; file is 0600 and values are redacted in show.")
	}
	return w
}
