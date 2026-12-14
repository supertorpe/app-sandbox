// Package testutil provides shared helpers for the cmd/app-sandbox
// end-to-end tests.
package testutil

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// MockDocker installs a fake `docker` executable for the duration of t: an
// executable shell script in a fresh temp dir, that dir prepended to PATH,
// and a pre-created log file that every invocation appends its arguments to
// (one line per call, `"$@"` space-joined like the Rust mock).
//
// The script mirrors tests/helpers/mock_bin/docker: exit 0 and stdout "[]"
// by default, with MOCK_DOCKER_* environment variables for per-test
// overrides — IMAGE_EXISTS_RC, VERSION_RC, INFO_RC, BUILD_RC, RUN_RC,
// WAIT_RC, CONTAINER_ID, HOST_PORT, LOGS_OUTPUT, PS_OUTPUT and RUNNING.
//
// It returns the script's directory (so tests can drop sibling helpers such
// as a no-op xdg-open next to it) and the log path. The log is created empty
// up front, so "docker was never invoked" assertions can read it directly.
func MockDocker(t *testing.T) (dockerDir string, logPath string) {
	t.Helper()
	dir := t.TempDir()
	logPath = filepath.Join(dir, "docker.log")
	if err := os.WriteFile(logPath, nil, 0o644); err != nil {
		t.Fatalf("creating docker log: %v", err)
	}
	quotedLog := "'" + strings.ReplaceAll(logPath, "'", `'\''`) + "'"
	script := `#!/bin/sh
set -eu
echo "$@" >> ` + quotedLog + `
cmd="${1:-}"
sub="${2:-}"
if [ "$cmd" = "image" ] && [ "$sub" = "inspect" ]; then
  echo "[]"
  exit "${MOCK_DOCKER_IMAGE_EXISTS_RC:-0}"
fi
if [ "$cmd" = "version" ]; then exit "${MOCK_DOCKER_VERSION_RC:-0}"; fi
if [ "$cmd" = "info" ]; then exit "${MOCK_DOCKER_INFO_RC:-0}"; fi
if [ "$cmd" = "build" ]; then exit "${MOCK_DOCKER_BUILD_RC:-0}"; fi
if [ "$cmd" = "run" ]; then
  echo "${MOCK_DOCKER_CONTAINER_ID:-deadbeefcafebabe}"
  exit "${MOCK_DOCKER_RUN_RC:-0}"
fi
if [ "$cmd" = "wait" ]; then echo "${MOCK_DOCKER_WAIT_RC:-0}"; exit 0; fi
if [ "$cmd" = "logs" ]; then echo "${MOCK_DOCKER_LOGS_OUTPUT:-mock logs}"; exit 0; fi
if [ "$cmd" = "port" ]; then echo "127.0.0.1:${MOCK_DOCKER_HOST_PORT:-12345}"; exit 0; fi
if [ "$cmd" = "inspect" ]; then
  echo "[{\"State\":{\"Running\":${MOCK_DOCKER_RUNNING:-true},\"ExitCode\":${MOCK_DOCKER_WAIT_RC:-0}}}]"
  exit 0
fi
if [ "$cmd" = "ps" ]; then printf '%s\n' "${MOCK_DOCKER_PS_OUTPUT:-}"; exit 0; fi
if [ "$cmd" = "tag" ] || [ "$cmd" = "stop" ] || [ "$cmd" = "rm" ]; then exit 0; fi
exit 0
`
	path := filepath.Join(dir, "docker")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatalf("writing mock docker: %v", err)
	}
	// Re-chmod: WriteFile keeps an existing file's old mode and the umask can
	// strip bits at creation (same guard as desktop.Install).
	if err := os.Chmod(path, 0o755); err != nil {
		t.Fatalf("chmod mock docker: %v", err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return dir, logPath
}
