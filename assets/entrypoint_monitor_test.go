package assets

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestEntrypointContainsMonitorHooks(t *testing.T) {
	s := Entrypoint
	for _, want := range []string{
		"MONITOR=",
		"MONITOR_FS=",
		"MONITOR_DIR=",
		"/sandbox-monitor",
		"sandbox-monitor.py",
		"monitor_finalize",
		"run_app_monitored",
		"--monitor",
		"--monitor-fs",
	} {
		if !strings.Contains(s, want) {
			t.Fatalf("entrypoint missing %q", want)
		}
	}
}

func TestDockerfileContainsMonitorDeps(t *testing.T) {
	s := Dockerfile
	for _, want := range []string{
		"python3-minimal",
		"strace",
		"sandbox-monitor.py",
	} {
		if !strings.Contains(s, want) {
			t.Fatalf("Dockerfile missing %q", want)
		}
	}
}

func TestMonitorHelperFinalizePreservesErrorAndNoStateFlags(t *testing.T) {
	// Skip when python3 is unavailable (e.g. minimal go test images).
	python3, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not available")
	}
	helper := filepath.Join(".", "monitor-helper.py")

	t.Run("preserves_start_failed_error", func(t *testing.T) {
		out := t.TempDir()
		report := `{"schemaVersion":1,"status":"error","monitor":true,"monitorFs":false,"startedAt":"t","finishedAt":null,"exitCode":null,"network":{"status":"active","connections":[],"uniqueIps":[],"uniquePorts":[],"totalEvents":0,"domains":[]},"filesystem":{"status":"disabled","traceFile":null},"warnings":["dns_deferred","start_failed:OSError"]}`
		if err := os.WriteFile(filepath.Join(out, "monitor-report.json"), []byte(report), 0o644); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(python3, helper, "finalize", "--out", out, "--status", "exit", "--exit-code", "7", "--monitor", "1", "--monitor-fs", "0")
		b, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("finalize failed: %v\n%s", err, b)
		}
		got := readJSONMap(t, filepath.Join(out, "monitor-report.json"))
		if got["status"] != "error" {
			t.Fatalf("status=%v want error", got["status"])
		}
		if got["exitCode"] != float64(7) {
			t.Fatalf("exitCode=%v want 7", got["exitCode"])
		}
		warnings, _ := got["warnings"].([]any)
		if !containsString(warnings, "start_failed:OSError") {
			t.Fatalf("warnings=%v missing start_failed:OSError", warnings)
		}
	})

	t.Run("no_state_fs_only_uses_flags", func(t *testing.T) {
		out := t.TempDir()
		cmd := exec.Command(python3, helper, "finalize", "--out", out, "--status", "exit", "--exit-code", "0", "--monitor", "0", "--monitor-fs", "1")
		b, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("finalize failed: %v\n%s", err, b)
		}
		got := readJSONMap(t, filepath.Join(out, "monitor-report.json"))
		if got["monitor"] != false {
			t.Fatalf("monitor=%v want false", got["monitor"])
		}
		if got["monitorFs"] != true {
			t.Fatalf("monitorFs=%v want true", got["monitorFs"])
		}
		net, _ := got["network"].(map[string]any)
		if net["status"] != "disabled" {
			t.Fatalf("network.status=%v want disabled", net["status"])
		}
		warnings, _ := got["warnings"].([]any)
		if containsString(warnings, "dns_deferred") {
			t.Fatalf("warnings=%v should not contain dns_deferred", warnings)
		}
		if got["status"] != "partial" {
			t.Fatalf("status=%v want partial", got["status"])
		}
	})
}

func TestEntrypointNonoAllowsMonitorDirForFSTrace(t *testing.T) {
	// Regression: when fs monitoring wraps the app with strace inside the nono
	// sandbox, strace must be able to write the trace to MONITOR_DIR. Without
	// this allow, nono's Landlock sandbox denies fopen of $MONITOR_DIR/fs.trace.
	s := Entrypoint
	nonoIdx := strings.Index(s, "run_with_nono()")
	allowIdx := strings.Index(s, `--allow "$MONITOR_DIR"`)
	execIdx := strings.Index(s, `HOME=/dev/shm/sandbox-nono-home "${nono_cmd[@]}"`)
	if nonoIdx < 0 || execIdx < 0 {
		t.Fatalf("missing anchors: nono=%d exec=%d", nonoIdx, execIdx)
	}
	if allowIdx < 0 {
		t.Fatalf("entrypoint missing nono allow for MONITOR_DIR (needed for fs.trace inside nono)")
	}
	if !(nonoIdx < allowIdx && allowIdx < execIdx) {
		t.Fatalf("monitor dir allow must be inside run_with_nono before nono invocation: nono=%d allow=%d exec=%d", nonoIdx, allowIdx, execIdx)
	}
	// Guard should be tied to fs monitoring.
	guardIdx := strings.Index(s, `MONITOR_FS`)
	if guardIdx < 0 {
		t.Fatalf("entrypoint missing MONITOR_FS guard")
	}
}

func readJSONMap(t *testing.T, path string) map[string]any {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("unmarshal %s: %v\n%s", path, err, b)
	}
	return m
}

func containsString(v []any, want string) bool {
	for _, it := range v {
		if s, ok := it.(string); ok && s == want {
			return true
		}
	}
	return false
}
