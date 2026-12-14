package docker

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const testDockerHost = "unix:///run/docker-kata.sock"

// stubDockerHost installs a fake `docker` that appends the value of
// DOCKER_HOST to a log file, then exits 0 with a container id for `run`.
// The parent environment points DOCKER_HOST at a different daemon so a test
// fails if the adapter merely inherits it instead of overriding it.
func stubDockerHost(t *testing.T) (hostLog string) {
	t.Helper()
	dir := t.TempDir()
	hostLog = filepath.Join(dir, "host.log")
	script := `#!/bin/sh
printf '%s\n' "${DOCKER_HOST:-<unset>}" >> "$DOCKER_HOST_LOG"
if [ "$1" = "run" ]; then printf 'cid123\n'; fi
if [ "$1" = "image" ] && [ "${2:-}" = "inspect" ]; then printf '[]\n'; fi
exit 0
`
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(script), 0o755); err != nil {
		t.Fatalf("writing stub docker: %v", err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("DOCKER_HOST_LOG", hostLog)
	t.Setenv("DOCKER_HOST", "unix:///wrong-daemon.sock")
	return hostLog
}

// TestCLIAdapterHonorsDockerHost pins that every docker invocation carries the
// adapter's DockerHost. A daemon selected per run (for example a dedicated
// kata daemon) must be used for builds, runs, inspection, logs and cleanup
// alike; otherwise a run is split across two daemons.
func TestCLIAdapterHonorsDockerHost(t *testing.T) {
	cases := []struct {
		name string
		call func(CLIAdapter) error
	}{
		{"Version", func(a CLIAdapter) error { return a.Version() }},
		{"Info", func(a CLIAdapter) error { return a.Info() }},
		{"ImageExists", func(a CLIAdapter) error { _, err := a.ImageExists("img:1"); return err }},
		{"BuildImage", func(a CLIAdapter) error { return a.BuildImage("/ctx", "img:1", nil) }},
		{"BuildImageCapture", func(a CLIAdapter) error {
			_, err := a.BuildImageCapture("/ctx", "img:1", nil, 0)
			return err
		}},
		{"BuildImageStream", func(a CLIAdapter) error {
			return a.BuildImageStream("/ctx", "img:1", nil, io.Discard)
		}},
		{"ImageEntrypoint", func(a CLIAdapter) error { _, err := a.ImageEntrypoint("img:1"); return err }},
		{"TagImage", func(a CLIAdapter) error { return a.TagImage("src", "dst") }},
		{"RunDetached", func(a CLIAdapter) error { _, err := a.RunDetached([]string{"img:1"}); return err }},
		{"Port", func(a CLIAdapter) error { _, err := a.Port("cid", 6080); return err }},
		{"Inspect", func(a CLIAdapter) error { _, err := a.Inspect("cid"); return err }},
		{"Running", func(a CLIAdapter) error { _, err := a.Running("cid"); return err }},
		{"LogsStream", func(a CLIAdapter) error {
			return a.LogsStream(context.Background(), "cid", 10, false, io.Discard)
		}},
		{"Stop", func(a CLIAdapter) error { return a.Stop("cid") }},
		{"Rm", func(a CLIAdapter) error { return a.Rm("cid", true) }},
		{"Wait", func(a CLIAdapter) error { _, err := a.Wait("cid"); return err }},
		{"PsManaged", func(a CLIAdapter) error { _, err := a.PsManaged("{{.ID}}"); return err }},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			hostLog := stubDockerHost(t)
			if err := tc.call(CLIAdapter{DockerHost: testDockerHost}); err != nil {
				t.Fatalf("%s: %v", tc.name, err)
			}
			data, err := os.ReadFile(hostLog)
			if err != nil {
				t.Fatalf("reading host log: %v", err)
			}
			if got := strings.TrimSpace(string(data)); got != testDockerHost {
				t.Errorf("DOCKER_HOST seen by docker = %q, want %q", got, testDockerHost)
			}
		})
	}
}

// TestCLIAdapterEmptyDockerHostInheritsEnv keeps the documented behaviour: an
// empty DockerHost must not override the process environment.
func TestCLIAdapterEmptyDockerHostInheritsEnv(t *testing.T) {
	hostLog := stubDockerHost(t)
	if err := (CLIAdapter{}).Info(); err != nil {
		t.Fatalf("Info: %v", err)
	}
	data, err := os.ReadFile(hostLog)
	if err != nil {
		t.Fatalf("reading host log: %v", err)
	}
	if got := strings.TrimSpace(string(data)); got != "unix:///wrong-daemon.sock" {
		t.Errorf("DOCKER_HOST = %q, want inherited value", got)
	}
}
