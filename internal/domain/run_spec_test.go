package domain

import (
	"encoding/json"
	"testing"
)

// strPtr is a small helper for building *string fields in tests.
func strPtr(s string) *string { return &s }

func TestDefaultRunSpec(t *testing.T) {
	spec := DefaultRunSpec()
	if spec.Resolution != "1280x800x24" {
		t.Errorf("Expected Resolution to be 1280x800x24, got %s", spec.Resolution)
	}
	if spec.ShmSize != "512m" {
		t.Errorf("Expected ShmSize to be 512m, got %s", spec.ShmSize)
	}
	if spec.TmpSize != "1g" {
		t.Errorf("Expected TmpSize to be 1g, got %s", spec.TmpSize)
	}
	if spec.PidsLimit != 512 {
		t.Errorf("Expected PidsLimit to be 512, got %d", spec.PidsLimit)
	}
	if spec.ShareMode != "rw" {
		t.Errorf("Expected ShareMode to be rw, got %s", spec.ShareMode)
	}
	if spec.Bind != "127.0.0.1" {
		t.Errorf("Expected Bind to be 127.0.0.1, got %s", spec.Bind)
	}
	if spec.InnerSandbox != "none" {
		t.Errorf("Expected InnerSandbox to be none, got %s", spec.InnerSandbox)
	}
	if spec.Clipboard != "on" {
		t.Errorf("Expected Clipboard to be on, got %s", spec.Clipboard)
	}
	if spec.Audio != "none" {
		t.Errorf("Expected Audio to be none, got %s", spec.Audio)
	}
}

func TestApplyPresets(t *testing.T) {
	// Test inspect preset
	spec := DefaultRunSpec()
	spec.Preset = new(string)
	*spec.Preset = "inspect"
	spec.ApplyPreset()
	if !spec.KeepOnFailure {
		t.Errorf("Expected KeepOnFailure to be true for inspect preset")
	}
	if spec.PidsLimit != 256 {
		t.Errorf("Expected PidsLimit to be 256 for inspect preset, got %d", spec.PidsLimit)
	}
	if spec.Memory == nil || *spec.Memory != "2g" {
		t.Errorf("Expected Memory to be 2g for inspect preset, got %v", spec.Memory)
	}
	if spec.ShmSize != "512m" {
		t.Errorf("Expected ShmSize to be 512m for inspect preset, got %s", spec.ShmSize)
	}
	if !spec.Audit {
		t.Errorf("Expected Audit to be true for inspect preset")
	}

	// Test shell preset
	spec = DefaultRunSpec()
	spec.Preset = new(string)
	*spec.Preset = "shell"
	spec.ApplyPreset()
	if !spec.ShellMode {
		t.Errorf("Expected ShellMode to be true for shell preset")
	}
	if !spec.KeepOnFailure {
		t.Errorf("Expected KeepOnFailure to be true for shell preset")
	}
	if spec.ShmSize != "512m" {
		t.Errorf("Expected ShmSize to be 512m for shell preset, got %s", spec.ShmSize)
	}

	// Test trusted preset
	spec = DefaultRunSpec()
	spec.Preset = new(string)
	*spec.Preset = "trusted"
	spec.ApplyPreset()
	if spec.ShmSize != "1g" {
		t.Errorf("Expected ShmSize to be 1g for trusted preset, got %s", spec.ShmSize)
	}

	// Explicit-flag precedence: values flagged explicit must NOT be
	// overwritten by the preset (e.g. explicit Memory wins over preset's 2g).
	spec = DefaultRunSpec()
	spec.Preset = strPtr("inspect")
	spec.Memory = strPtr("4g")
	spec.Explicit.Memory = true
	spec.PidsLimit = 1024
	spec.Explicit.PidsLimit = true
	spec.ShmSize = "2g"
	spec.Explicit.ShmSize = true
	spec.ApplyPreset()
	if spec.Memory == nil || *spec.Memory != "4g" {
		t.Errorf("Expected explicit Memory 4g to win over preset's 2g, got %v", spec.Memory)
	}
	if spec.PidsLimit != 1024 {
		t.Errorf("Expected explicit PidsLimit 1024 to win over preset's 256, got %d", spec.PidsLimit)
	}
	if spec.ShmSize != "2g" {
		t.Errorf("Expected explicit ShmSize 2g to win over preset's 512m, got %s", spec.ShmSize)
	}
	// Non-explicit fields still take the preset.
	if !spec.KeepOnFailure {
		t.Error("Expected KeepOnFailure to be set by inspect preset (not explicit)")
	}
	if !spec.Audit {
		t.Error("Expected Audit to be set by inspect preset (not explicit)")
	}

	// trusted preset with explicit shm_size keeps the explicit value.
	spec = DefaultRunSpec()
	spec.Preset = strPtr("trusted")
	spec.ShmSize = "9g"
	spec.Explicit.ShmSize = true
	spec.ApplyPreset()
	if spec.ShmSize != "9g" {
		t.Errorf("Expected explicit ShmSize 9g to win over trusted preset's 1g, got %s", spec.ShmSize)
	}

	// Unknown preset is a no-op.
	spec = DefaultRunSpec()
	spec.Preset = strPtr("unknown-preset")
	spec.ApplyPreset()
	if spec.ShmSize != "512m" || !spec.KeepOnFailure || !spec.Audit {
		t.Errorf("Expected unknown preset to be a no-op, got %+v", spec)
	}
}

func TestDangerousWarnings(t *testing.T) {
	spec := DefaultRunSpec()
	warnings := DangerousWarnings(&spec)
	if len(warnings) != 0 {
		t.Errorf("Expected no warnings for default spec, got %v", warnings)
	}

	// Test Bind warning
	spec.Bind = "0.0.0.0"
	warnings = DangerousWarnings(&spec)
	if len(warnings) != 1 || warnings[0] != "Bind address exposes noVNC beyond localhost (0.0.0.0/::)." {
		t.Errorf("Expected Bind warning, got %v", warnings)
	}

	// Test GPU warning
	spec = DefaultRunSpec()
	spec.GPU = true
	warnings = DangerousWarnings(&spec)
	if len(warnings) != 1 || warnings[0] != "GPU passthrough (--gpu) exposes /dev/dri and increases host attack surface." {
		t.Errorf("Expected GPU warning, got %v", warnings)
	}

	// Test Audio warning
	spec = DefaultRunSpec()
	spec.Audio = "pulse"
	warnings = DangerousWarnings(&spec)
	if len(warnings) != 1 || warnings[0] != "Audio passthrough (pulse) exposes host audio sockets." {
		t.Errorf("Expected Audio warning, got %v", warnings)
	}

	// Test ShareDir warning
	spec = DefaultRunSpec()
	shareDir := "some/dir"
	spec.ShareDir = &shareDir
	spec.ShareMode = "rw"
	warnings = DangerousWarnings(&spec)
	if len(warnings) != 1 || warnings[0] != "Read-write share directory increases host filesystem exposure." {
		t.Errorf("Expected ShareDir warning, got %v", warnings)
	}

	// Test Profile warning
	spec = DefaultRunSpec()
	profile := "some/profile"
	spec.Profile = &profile
	warnings = DangerousWarnings(&spec)
	if len(warnings) != 1 || warnings[0] != "Persistent profile directory stores data outside ephemeral container." {
		t.Errorf("Expected Profile warning, got %v", warnings)
	}

	// Test EnvVars warning
	spec = DefaultRunSpec()
	spec.EnvVars = []string{"KEY=VALUE"}
	warnings = DangerousWarnings(&spec)
	if len(warnings) != 1 || warnings[0] != "Config stores environment variables that may contain secrets; file is 0600 and values are redacted in show." {
		t.Errorf("Expected EnvVars warning, got %v", warnings)
	}

	// "::" is the other exposed bind address.
	spec = DefaultRunSpec()
	spec.Bind = "::"
	warnings = DangerousWarnings(&spec)
	if len(warnings) != 1 || warnings[0] != "Bind address exposes noVNC beyond localhost (0.0.0.0/::)." {
		t.Errorf("Expected Bind warning for ::, got %v", warnings)
	}

	// pipewire is the other triggering audio mode.
	spec = DefaultRunSpec()
	spec.Audio = "pipewire"
	warnings = DangerousWarnings(&spec)
	if len(warnings) != 1 || warnings[0] != "Audio passthrough (pipewire) exposes host audio sockets." {
		t.Errorf("Expected Audio warning for pipewire, got %v", warnings)
	}

	// ShareMode "ro" with ShareDir set does NOT warn.
	spec = DefaultRunSpec()
	roDir := "some/dir"
	spec.ShareDir = &roDir
	spec.ShareMode = "ro"
	warnings = DangerousWarnings(&spec)
	if len(warnings) != 0 {
		t.Errorf("Expected no warnings for read-only share, got %v", warnings)
	}

	// Bare default ShareMode "rw" with no ShareDir does NOT warn
	// (ShareDir must be set for the rw-share trigger).
	spec = DefaultRunSpec() // ShareDir == nil, ShareMode == "rw"
	warnings = DangerousWarnings(&spec)
	if len(warnings) != 0 {
		t.Errorf("Expected no warnings for default spec with ShareMode rw and no ShareDir, got %v", warnings)
	}

	// All triggers at once: deterministic order (bind, gpu, audio, share,
	// profile, env) matching src/gui/launcher.rs dangerous_warnings.
	spec = DefaultRunSpec()
	spec.Bind = "0.0.0.0"
	spec.GPU = true
	spec.Audio = "pulse"
	spec.ShareDir = &roDir
	spec.ShareMode = "rw"
	spec.Profile = strPtr("some/profile")
	spec.EnvVars = []string{"KEY=VALUE"}
	warnings = DangerousWarnings(&spec)
	want := []string{
		"Bind address exposes noVNC beyond localhost (0.0.0.0/::).",
		"GPU passthrough (--gpu) exposes /dev/dri and increases host attack surface.",
		"Audio passthrough (pulse) exposes host audio sockets.",
		"Read-write share directory increases host filesystem exposure.",
		"Persistent profile directory stores data outside ephemeral container.",
		"Config stores environment variables that may contain secrets; file is 0600 and values are redacted in show.",
	}
	if len(warnings) != len(want) {
		t.Fatalf("Expected %d warnings in order, got %d: %v", len(want), len(warnings), warnings)
	}
	for i := range want {
		if warnings[i] != want[i] {
			t.Errorf("warning[%d] mismatch:\n want: %q\n  got: %q", i, want[i], warnings[i])
		}
	}
}

// TestDefaultRunSpecImage ensures the default spec has nil Image field.
func TestDefaultRunSpecImage(t *testing.T) {
	spec := DefaultRunSpec()
	if spec.Image != nil {
		t.Errorf("Expected Image to be nil in DefaultRunSpec, got %v", spec.Image)
	}
}

// TestRunSpecImageName tests the ImageName() method.
func TestRunSpecImageName(t *testing.T) {
	// nil Image returns empty string
	spec := RunSpec{Image: nil}
	if spec.ImageName() != "" {
		t.Errorf("Expected ImageName() to return '' for nil Image, got '%s'", spec.ImageName())
	}

	// empty string returns empty string
	spec.Image = new(string)
	if spec.ImageName() != "" {
		t.Errorf("Expected ImageName() to return '' for empty string, got '%s'", spec.ImageName())
	}

	// whitespace-only returns empty string
	*(spec.Image) = "   "
	if spec.ImageName() != "" {
		t.Errorf("Expected ImageName() to return '' for whitespace-only image, got '%s'", spec.ImageName())
	}

	// valid trimmed image returns trimmed value
	*(spec.Image) = "  my-img-profile  "
	if spec.ImageName() != "my-img-profile" {
		t.Errorf("Expected ImageName() to return 'my-img-profile', got '%s'", spec.ImageName())
	}
}

// TestRunSpecImageJSON tests JSON serialization/deserialization for the Image field.
func TestRunSpecImageJSON(t *testing.T) {
	spec := DefaultRunSpec()
	spec.Image = new(string)
	*spec.Image = "my-custom-image"

	data, err := json.Marshal(spec)
	if err != nil {
		t.Fatalf("JSON marshal failed: %v", err)
	}

	var decoded RunSpec
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("JSON unmarshal failed: %v", err)
	}

	if decoded.Image == nil {
		t.Fatal("Expected Image to be set after JSON round-trip, got nil")
	}
	if *decoded.Image != "my-custom-image" {
		t.Errorf("Expected Image to be 'my-custom-image', got '%s'", *decoded.Image)
	}
}

// TestDefaultRunSpecMonitorDefaults ensures defaults for monitor and monitor_fs.
func TestDefaultRunSpecMonitorDefaults(t *testing.T) {
	s := DefaultRunSpec()
	if s.Monitor == nil || !*s.Monitor {
		t.Fatalf("monitor default = %v, want true", s.Monitor)
	}
	if s.MonitorFS == nil || *s.MonitorFS {
		t.Fatalf("monitor_fs default = %v, want false", s.MonitorFS)
	}
}

// TestNormalizeMonitorUnsetMeansTrue ensures unset monitor defaults to true.
func TestNormalizeMonitorUnsetMeansTrue(t *testing.T) {
	s := RunSpec{} // unset
	s.Normalize()
	if s.Monitor == nil || !*s.Monitor {
		t.Fatalf("unset monitor => %v, want true", s.Monitor)
	}
	if s.MonitorFS == nil || *s.MonitorFS {
		t.Fatalf("unset monitor_fs => %v, want false", s.MonitorFS)
	}
}

// TestNormalizeMonitorExplicitFalsePreserved ensures explicit false is preserved.
func TestNormalizeMonitorExplicitFalsePreserved(t *testing.T) {
	f := false
	s := RunSpec{Monitor: &f}
	s.Normalize()
	if s.Monitor == nil || *s.Monitor {
		t.Fatalf("explicit false => %v, want false", s.Monitor)
	}
}

// TestRunSpecJSONUnmarshalMonitorDefault ensures JSON unmarshal sets Monitor to nil and Normalize enables it.
func TestRunSpecJSONUnmarshalMonitorDefault(t *testing.T) {
	jsonData := []byte(`{}`)
	var s RunSpec
	if err := json.Unmarshal(jsonData, &s); err != nil {
		t.Fatalf("Unmarshal failed: %v", err)
	}

	// Before Normalize: Monitor should be nil
	if s.Monitor != nil {
		t.Errorf("Monitor should be nil before Normalize, got %v", s.Monitor)
	}

	s.Normalize()

	// After Normalize: Monitor should be true
	if s.Monitor == nil || !*s.Monitor {
		t.Errorf("Monitor should be true after Normalize, got %v", s.Monitor)
	}

	// MonitorFS should remain false (default)
	if s.MonitorFS == nil || *s.MonitorFS {
		t.Errorf("MonitorFS should be false after Normalize, got %v", s.MonitorFS)
	}
}

// TestRunSpecMonitorEnabled returns true when monitor is nil or explicitly true.
func TestRunSpecMonitorEnabled(t *testing.T) {
	t.Run("nil is enabled", func(t *testing.T) {
		s := RunSpec{Monitor: nil}
		if !s.MonitorEnabled() {
			t.Errorf("nil monitor should be enabled")
		}
	})

	t.Run("explicit true is enabled", func(t *testing.T) {
		var tTrue bool = true
		s := RunSpec{Monitor: &tTrue}
		if !s.MonitorEnabled() {
			t.Errorf("explicit true monitor should be enabled")
		}
	})

	t.Run("explicit false is disabled", func(t *testing.T) {
		var fFalse bool = false
		s := RunSpec{Monitor: &fFalse}
		if s.MonitorEnabled() {
			t.Errorf("explicit false monitor should be disabled")
		}
	})
}

// TestRunSpecMonitorFSEnabled returns true only when explicitly set to true.
func TestRunSpecMonitorFSEnabled(t *testing.T) {
	t.Run("nil is disabled", func(t *testing.T) {
		s := RunSpec{MonitorFS: nil}
		if s.MonitorFSEnabled() {
			t.Errorf("nil monitor_fs should be disabled")
		}
	})

	t.Run("explicit false is disabled", func(t *testing.T) {
		var fFalse bool = false
		s := RunSpec{MonitorFS: &fFalse}
		if s.MonitorFSEnabled() {
			t.Errorf("explicit false monitor_fs should be disabled")
		}
	})

	t.Run("explicit true is enabled", func(t *testing.T) {
		var tTrue bool = true
		s := RunSpec{MonitorFS: &tTrue}
		if !s.MonitorFSEnabled() {
			t.Errorf("explicit true monitor_fs should be enabled")
		}
	})
}
