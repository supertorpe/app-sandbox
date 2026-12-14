package domain

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestValidate covers one case per rule in src/domain/validation.rs, pinning
// the exact error message Rust emits for each.
func TestValidate(t *testing.T) {
	dir := t.TempDir()

	validApp := filepath.Join(dir, "valid_app")
	if err := os.WriteFile(validApp, []byte("#!/bin/sh\n"), 0o644); err != nil {
		t.Fatalf("write valid app: %v", err)
	}
	appDir := filepath.Join(dir, "appdir")
	if err := os.Mkdir(appDir, 0o755); err != nil {
		t.Fatalf("mkdir appdir: %v", err)
	}
	outputFile := filepath.Join(dir, "output.txt")
	if err := os.WriteFile(outputFile, []byte("x"), 0o644); err != nil {
		t.Fatalf("write output file: %v", err)
	}
	missing := filepath.Join(dir, "does-not-exist")

	resInvalid := func(res string) string {
		return fmt.Sprintf("Invalid --resolution: %s (expected WxHxD, depth 8|16|24|32)", res)
	}

	tests := []struct {
		name    string
		setup   func(*RunSpec)
		wantErr string // empty means the spec must validate
	}{
		// app / shell
		{
			name:    "missing app",
			setup:   func(s *RunSpec) { s.AppPath = nil },
			wantErr: "Missing <app> argument",
		},
		{
			name: "shell + app conflict",
			setup: func(s *RunSpec) {
				s.ShellMode = true // AppPath stays set
			},
			wantErr: "--shell cannot be combined with <app>",
		},
		{
			name: "app is a directory (not a file)",
			setup: func(s *RunSpec) {
				s.AppPath = &appDir
			},
			wantErr: fmt.Sprintf("App not found or not a regular file: %s", appDir),
		},
		{
			name: "app does not exist",
			setup: func(s *RunSpec) {
				s.AppPath = &missing
			},
			wantErr: fmt.Sprintf("App not found or not a regular file: %s", missing),
		},

		// inner sandbox: none|nono accepted, anything else rejected
		{
			name: "inner sandbox nono accepted",
			setup: func(s *RunSpec) {
				s.InnerSandbox = "nono"
			},
			wantErr: "",
		},
		{
			name: "inner sandbox invalid",
			setup: func(s *RunSpec) {
				s.InnerSandbox = "invalid"
			},
			wantErr: "Invalid --inner-sandbox value: invalid (expected none|nono)",
		},

		// share
		{
			name: "share dir missing",
			setup: func(s *RunSpec) {
				s.ShareDir = &missing
			},
			wantErr: fmt.Sprintf("--share directory not found: %s", missing),
		},
		{
			name: "share dir is a file (not a directory)",
			setup: func(s *RunSpec) {
				s.ShareDir = &validApp
			},
			wantErr: fmt.Sprintf("--share directory not found: %s", validApp),
		},
		{
			name: "bad share mode",
			setup: func(s *RunSpec) {
				s.ShareMode = "invalid"
			},
			wantErr: "Invalid share mode: invalid",
		},

		// profile: non-path names must be valid identifiers; path-shaped
		// values (leading '/', '.', or containing '/') are passed through
		{
			name: "bad profile name",
			setup: func(s *RunSpec) {
				p := "_invalid"
				s.Profile = &p
			},
			wantErr: "Invalid --profile name: _invalid",
		},
		{
			name: "path-shaped profile accepted",
			setup: func(s *RunSpec) {
				p := "sub/dir"
				s.Profile = &p
			},
			wantErr: "",
		},

		// port: 1..=65535
		{
			name: "port zero out of range",
			setup: func(s *RunSpec) {
				p := 0
				s.Port = &p
			},
			wantErr: "--port out of range: 0",
		},
		{
			name: "port above range",
			setup: func(s *RunSpec) {
				p := 65536
				s.Port = &p
			},
			wantErr: "--port out of range: 65536",
		},
		{
			name: "port max accepted",
			setup: func(s *RunSpec) {
				p := 65535
				s.Port = &p
			},
			wantErr: "",
		},

		// bind
		{
			name: "empty bind",
			setup: func(s *RunSpec) {
				s.Bind = ""
			},
			wantErr: "--bind requires a non-empty address",
		},
		{
			name: "invalid bind character",
			setup: func(s *RunSpec) {
				s.Bind = "bad addr"
			},
			wantErr: "Invalid --bind address: bad addr",
		},

		// name: ASCII alnum first, then alnum/_/./- only
		{
			name: "bad name",
			setup: func(s *RunSpec) {
				n := "bad name"
				s.Name = &n
			},
			wantErr: "Invalid --name: bad name",
		},

		// resolution: WxHxD, depth 8|16|24|32, 640..7680 x 480..4320
		{
			name: "resolution malformed",
			setup: func(s *RunSpec) {
				s.Resolution = "invalid"
			},
			wantErr: resInvalid("invalid"),
		},
		{
			name: "resolution depth not in {8,16,24,32}",
			setup: func(s *RunSpec) {
				s.Resolution = "640x480x7"
			},
			wantErr: resInvalid("640x480x7"),
		},
		{
			name: "resolution width below bounds",
			setup: func(s *RunSpec) {
				s.Resolution = "639x480x24"
			},
			wantErr: "--resolution width out of range: 639",
		},
		{
			name: "resolution width above bounds",
			setup: func(s *RunSpec) {
				s.Resolution = "7681x480x24"
			},
			wantErr: "--resolution width out of range: 7681",
		},
		{
			name: "resolution height below bounds",
			setup: func(s *RunSpec) {
				s.Resolution = "640x479x24"
			},
			wantErr: "--resolution height out of range: 479",
		},
		{
			name: "resolution height above bounds",
			setup: func(s *RunSpec) {
				s.Resolution = "640x4321x24"
			},
			wantErr: "--resolution height out of range: 4321",
		},
		{
			name: "resolution at min bounds accepted",
			setup: func(s *RunSpec) {
				s.Resolution = "640x480x24"
			},
			wantErr: "",
		},

		// dpi: numeric and 72..=480
		{
			name: "dpi non-numeric",
			setup: func(s *RunSpec) {
				d := "invalid"
				s.DPI = &d
			},
			wantErr: "--dpi must be numeric",
		},
		{
			name: "dpi below range",
			setup: func(s *RunSpec) {
				d := "71"
				s.DPI = &d
			},
			wantErr: "--dpi out of range: 71",
		},
		{
			name: "dpi above range",
			setup: func(s *RunSpec) {
				d := "481"
				s.DPI = &d
			},
			wantErr: "--dpi out of range: 481",
		},

		// sizes and cpus
		{
			name: "bad shm size",
			setup: func(s *RunSpec) {
				s.ShmSize = "invalid"
			},
			wantErr: "Invalid size value: invalid",
		},
		{
			name: "bad tmp size",
			setup: func(s *RunSpec) {
				s.TmpSize = "invalid"
			},
			wantErr: "Invalid size value: invalid",
		},
		{
			name: "bad memory size",
			setup: func(s *RunSpec) {
				m := "invalid"
				s.Memory = &m
			},
			wantErr: "Invalid size value: invalid",
		},
		{
			name: "bad cpus",
			setup: func(s *RunSpec) {
				c := "invalid"
				s.CPUs = &c
			},
			wantErr: "Invalid --cpus: invalid",
		},

		// pids limit: 0 rejected (code parity with Rust); negative rejected
		// too — Rust's u32 could not express it, and runargs.go only emits
		// --pids-limit when > 0, so a negative value would silently drop
		// the guardrail (docker default = unlimited).
		{
			name: "pids limit zero rejected",
			setup: func(s *RunSpec) {
				s.PidsLimit = 0
			},
			wantErr: "Invalid --pids-limit: 0",
		},
		{
			name: "pids limit negative rejected",
			setup: func(s *RunSpec) {
				s.PidsLimit = -1
			},
			wantErr: "Invalid --pids-limit: -1",
		},

		// workdir must be absolute
		{
			name: "non-absolute workdir",
			setup: func(s *RunSpec) {
				w := "relative/path"
				s.Workdir = &w
			},
			wantErr: "--workdir must be absolute: relative/path",
		},

		// env vars
		{
			name: "env without equals",
			setup: func(s *RunSpec) {
				s.EnvVars = []string{"NOEQUALS"}
			},
			wantErr: "Invalid --env (expected KEY=VAL)",
		},
		{
			name: "env invalid key",
			setup: func(s *RunSpec) {
				s.EnvVars = []string{"1BAD=value"}
			},
			wantErr: "Invalid --env key (expected KEY=VAL)",
		},
		{
			name: "internal env key HOME refused",
			setup: func(s *RunSpec) {
				s.EnvVars = []string{"HOME=value"}
			},
			wantErr: "Refusing to override internal env var: HOME",
		},
		{
			name: "internal env key APP_BASENAME refused",
			setup: func(s *RunSpec) {
				s.EnvVars = []string{"APP_BASENAME=x"}
			},
			wantErr: "Refusing to override internal env var: APP_BASENAME",
		},
		{
			name: "internal env key SANDBOX_RESOLUTION refused",
			setup: func(s *RunSpec) {
				s.EnvVars = []string{"SANDBOX_RESOLUTION=1x1x1"}
			},
			wantErr: "Refusing to override internal env var: SANDBOX_RESOLUTION",
		},

		// env files
		{
			name: "missing env file",
			setup: func(s *RunSpec) {
				s.EnvFiles = []string{missing}
			},
			wantErr: fmt.Sprintf("--env-file not found: %s", missing),
		},

		// clipboard / audio enums
		{
			name: "clipboard invalid",
			setup: func(s *RunSpec) {
				s.Clipboard = "invalid"
			},
			wantErr: "Invalid --clipboard: invalid",
		},
		{
			name: "audio invalid",
			setup: func(s *RunSpec) {
				s.Audio = "invalid"
			},
			wantErr: "Invalid --audio: invalid",
		},

		// inputs: existence and duplicate basenames
		{
			name: "duplicate input basenames",
			setup: func(s *RunSpec) {
				s.Inputs = []string{validApp, validApp}
			},
			wantErr: "Duplicate --input basename: valid_app",
		},
		{
			name: "missing input",
			setup: func(s *RunSpec) {
				s.Inputs = []string{missing}
			},
			wantErr: fmt.Sprintf("--input not found: %s", missing),
		},

		// output must not be an existing non-directory
		{
			name: "output exists as file",
			setup: func(s *RunSpec) {
				s.Output = &outputFile
			},
			wantErr: fmt.Sprintf("--output exists but is not a directory: %s", outputFile),
		},

		// happy path
		{
			name:    "valid spec passes",
			setup:   func(s *RunSpec) {},
			wantErr: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			spec := DefaultRunSpec()
			spec.AppPath = &validApp
			tt.setup(&spec)

			validated, err := spec.Validate()
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("expected no error, got %q", err.Error())
				}
				if validated == nil {
					t.Fatal("expected a ValidatedRunSpec, got nil")
				}
				return
			}
			if err == nil {
				t.Fatalf("expected error %q, got none", tt.wantErr)
			}
			if err.Error() != tt.wantErr {
				t.Errorf("error mismatch:\n want: %q\n  got: %q", tt.wantErr, err.Error())
			}
		})
	}
}

// TestValidateImage tests validation of the Image field.
func TestValidateImage(t *testing.T) {
	dir := t.TempDir()
	validApp := filepath.Join(dir, "valid_app")
	if err := os.WriteFile(validApp, []byte("#!/bin/sh\n"), 0o644); err != nil {
		t.Fatalf("write valid app: %v", err)
	}

	tests := []struct {
		name    string
		setup   func(*RunSpec)
		wantErr string // empty means validation should pass
	}{
		{
			name: "nil image passes validation",
			setup: func(s *RunSpec) {
				s.Image = nil
			},
			wantErr: "",
		},
		{
			name: "empty image passes validation",
			setup: func(s *RunSpec) {
				s.Image = new(string)
			},
			wantErr: "",
		},
		{
			name: "whitespace-only image passes validation",
			setup: func(s *RunSpec) {
				s.Image = new(string)
				*(s.Image) = "   "
			},
			wantErr: "",
		},
		{
			name: "valid image name passes validation",
			setup: func(s *RunSpec) {
				s.Image = new(string)
				*(s.Image) = "my-image-profile"
			},
			wantErr: "",
		},
		{
			name: "invalid image name with slash fails",
			setup: func(s *RunSpec) {
				s.Image = new(string)
				*(s.Image) = "bad/name"
			},
			wantErr: "invalid image name",
		},
		{
			name: "invalid image name with space fails",
			setup: func(s *RunSpec) {
				s.Image = new(string)
				*(s.Image) = "bad name"
			},
			wantErr: "invalid image name",
		},
		{
			name: "invalid image name starting with non-alnum fails",
			setup: func(s *RunSpec) {
				s.Image = new(string)
				*(s.Image) = "_bad-name"
			},
			wantErr: "invalid image name",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			spec := DefaultRunSpec()
			spec.AppPath = &validApp
			tt.setup(&spec)

			_, err := spec.Validate()
			if tt.wantErr == "" {
				if err != nil {
					t.Errorf("Expected validation to pass, got error: %v", err)
				}
			} else {
				if err == nil {
					t.Fatalf("Expected error containing '%s', got none", tt.wantErr)
				}
				if !strings.Contains(err.Error(), tt.wantErr) {
					t.Errorf("Expected error to contain '%s', got: %v", tt.wantErr, err)
				}
			}
		})
	}
}
