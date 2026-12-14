package docker

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// stubDocker installs a fake `docker` executable at the front of PATH. It
// appends its argv (one argument per line, so boundaries survive spaces) to
// $DOCKER_STUB_LOG, emits $DOCKER_STUB_STDOUT on stdout and
// $DOCKER_STUB_STDERR on stderr, then exits with $DOCKER_STUB_EXIT.
func stubDocker(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	logPath := filepath.Join(dir, "argv.log")
	script := `#!/bin/sh
for a in "$@"; do printf '%s\n' "$a"; done >> "$DOCKER_STUB_LOG"
printf '%s' "$DOCKER_STUB_STDOUT"
printf '%s' "$DOCKER_STUB_STDERR" >&2
exit "${DOCKER_STUB_EXIT:-0}"
`
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(script), 0o755); err != nil {
		t.Fatalf("writing stub docker: %v", err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("DOCKER_STUB_LOG", logPath)
	t.Setenv("DOCKER_STUB_STDOUT", "")
	t.Setenv("DOCKER_STUB_STDERR", "")
	t.Setenv("DOCKER_STUB_EXIT", "0")
	return logPath
}

// stubArgv returns the argv the stub docker received, or nil if never called.
func stubArgv(t *testing.T, logPath string) []string {
	t.Helper()
	data, err := os.ReadFile(logPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		t.Fatalf("reading stub log: %v", err)
	}
	text := strings.TrimSuffix(string(data), "\n")
	if text == "" {
		return nil
	}
	return strings.Split(text, "\n")
}

func wantArgv(t *testing.T, got []string, want ...string) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("argv = %q, want %q", got, want)
	}
}

func TestCLIAdapterImageExists(t *testing.T) {
	t.Run("present", func(t *testing.T) {
		logPath := stubDocker(t)
		ok, err := CLIAdapter{}.ImageExists("app-sandbox:abc")
		if err != nil {
			t.Fatalf("ImageExists: %v", err)
		}
		if !ok {
			t.Error("ImageExists = false, want true")
		}
		wantArgv(t, stubArgv(t, logPath), "image", "inspect", "app-sandbox:abc")
	})
	t.Run("missing", func(t *testing.T) {
		logPath := stubDocker(t)
		t.Setenv("DOCKER_STUB_EXIT", "1")
		ok, err := CLIAdapter{}.ImageExists("app-sandbox:abc")
		if err != nil {
			t.Fatalf("ImageExists on missing image: %v", err)
		}
		if ok {
			t.Error("ImageExists = true, want false")
		}
		wantArgv(t, stubArgv(t, logPath), "image", "inspect", "app-sandbox:abc")
	})
	t.Run("docker unavailable", func(t *testing.T) {
		t.Setenv("PATH", t.TempDir()) // no docker on PATH
		if _, err := (CLIAdapter{}).ImageExists("x"); err == nil {
			t.Error("ImageExists with no docker binary: want error, got nil")
		}
	})
}

func TestCLIAdapterBuildImage(t *testing.T) {
	logPath := stubDocker(t)
	err := CLIAdapter{}.BuildImage("/ctx", "tag:1", map[string]string{"INSTALL_NONO": "1"})
	if err != nil {
		t.Fatalf("BuildImage: %v", err)
	}
	wantArgv(t, stubArgv(t, logPath),
		"build", "--build-arg", "INSTALL_NONO=1", "-t", "tag:1", "/ctx")

	t.Run("failure", func(t *testing.T) {
		stubDocker(t)
		t.Setenv("DOCKER_STUB_EXIT", "1")
		err := CLIAdapter{}.BuildImage("/ctx", "tag:1", nil)
		if err == nil || !strings.Contains(err.Error(), "docker build failed") {
			t.Errorf("err = %v, want docker build failed", err)
		}
	})
}

func TestCLIAdapterTagImage(t *testing.T) {
	logPath := stubDocker(t)
	if err := (CLIAdapter{}).TagImage("src", "dst"); err != nil {
		t.Fatalf("TagImage: %v", err)
	}
	wantArgv(t, stubArgv(t, logPath), "tag", "src", "dst")

	t.Setenv("DOCKER_STUB_EXIT", "1")
	if err := (CLIAdapter{}).TagImage("src", "dst"); err == nil ||
		!strings.Contains(err.Error(), "docker tag failed") {
		t.Errorf("err = %v, want docker tag failed", err)
	}
}

func TestCLIAdapterRunDetached(t *testing.T) {
	t.Run("success trims container id", func(t *testing.T) {
		logPath := stubDocker(t)
		t.Setenv("DOCKER_STUB_STDOUT", "abc123\n")
		id, err := CLIAdapter{}.RunDetached([]string{"--rm", "img", "sh"})
		if err != nil {
			t.Fatalf("RunDetached: %v", err)
		}
		if id != "abc123" {
			t.Errorf("id = %q, want abc123", id)
		}
		wantArgv(t, stubArgv(t, logPath), "run", "-d", "--rm", "img", "sh")
	})
	t.Run("failure carries stderr", func(t *testing.T) {
		stubDocker(t)
		t.Setenv("DOCKER_STUB_EXIT", "1")
		t.Setenv("DOCKER_STUB_STDERR", "no such image\n")
		_, err := CLIAdapter{}.RunDetached([]string{"img"})
		if err == nil || !strings.Contains(err.Error(), "docker run failed") ||
			!strings.Contains(err.Error(), "no such image") {
			t.Errorf("err = %v, want docker run failed with stderr", err)
		}
	})
}

func TestCLIAdapterPort(t *testing.T) {
	logPath := stubDocker(t)
	t.Setenv("DOCKER_STUB_STDOUT", "0.0.0.0:32768\n")
	got, err := CLIAdapter{}.Port("cid", 6080)
	if err != nil {
		t.Fatalf("Port: %v", err)
	}
	if got != "0.0.0.0:32768" {
		t.Errorf("Port = %q, want 0.0.0.0:32768", got)
	}
	wantArgv(t, stubArgv(t, logPath), "port", "--", "cid", "6080/tcp")
}

func TestCLIAdapterInspectAndRunning(t *testing.T) {
	t.Run("inspect argv and stdout", func(t *testing.T) {
		logPath := stubDocker(t)
		t.Setenv("DOCKER_STUB_STDOUT", `[{"State":{"Running": true}}]`)
		got, err := CLIAdapter{}.Inspect("cid")
		if err != nil {
			t.Fatalf("Inspect: %v", err)
		}
		if !strings.Contains(got, `"Running": true`) {
			t.Errorf("Inspect = %q, want Running state", got)
		}
		wantArgv(t, stubArgv(t, logPath), "inspect", "--", "cid")
	})
	t.Run("running true", func(t *testing.T) {
		stubDocker(t)
		t.Setenv("DOCKER_STUB_STDOUT", `[{"State":{"Running": true}}]`)
		ok, err := CLIAdapter{}.Running("cid")
		if err != nil || !ok {
			t.Errorf("Running = %v, %v; want true, nil", ok, err)
		}
	})
	t.Run("running false", func(t *testing.T) {
		stubDocker(t)
		t.Setenv("DOCKER_STUB_STDOUT", `[{"State":{"Running": false}}]`)
		ok, err := CLIAdapter{}.Running("cid")
		if err != nil || ok {
			t.Errorf("Running = %v, %v; want false, nil", ok, err)
		}
	})
}

func TestCLIAdapterWait(t *testing.T) {
	t.Run("parses exit code", func(t *testing.T) {
		logPath := stubDocker(t)
		t.Setenv("DOCKER_STUB_STDOUT", "7\n")
		got, err := CLIAdapter{}.Wait("cid")
		if err != nil {
			t.Fatalf("Wait: %v", err)
		}
		if got != 7 {
			t.Errorf("Wait = %d, want 7", got)
		}
		wantArgv(t, stubArgv(t, logPath), "wait", "--", "cid")
	})
	t.Run("unparseable output falls back to 1", func(t *testing.T) {
		stubDocker(t)
		t.Setenv("DOCKER_STUB_STDOUT", "garbage")
		got, err := CLIAdapter{}.Wait("cid")
		if err != nil {
			t.Fatalf("Wait: %v", err)
		}
		if got != 1 {
			t.Errorf("Wait = %d, want 1 (Rust unwrap_or)", got)
		}
	})
}

func TestCLIAdapterStopRmReturnErrors(t *testing.T) {
	logPath := stubDocker(t)
	t.Setenv("DOCKER_STUB_EXIT", "1")
	if err := (CLIAdapter{}).Stop("cid"); err == nil {
		t.Error("Stop err = nil, want error")
	}
	if err := (CLIAdapter{}).Rm("cid", true); err == nil {
		t.Error("Rm(force) err = nil, want error")
	}
	if err := (CLIAdapter{}).Rm("cid", false); err == nil {
		t.Error("Rm err = nil, want error")
	}
	wantArgv(t, stubArgv(t, logPath),
		"stop", "--", "cid",
		"rm", "-f", "--", "cid",
		"rm", "--", "cid")
}

func TestCLIAdapterPsManaged(t *testing.T) {
	logPath := stubDocker(t)
	t.Setenv("DOCKER_STUB_STDOUT", "one\ntwo\n")
	got, err := CLIAdapter{}.PsManaged("{{.Names}}")
	if err != nil {
		t.Fatalf("PsManaged: %v", err)
	}
	if got != "one\ntwo\n" {
		t.Errorf("PsManaged = %q", got)
	}
	wantArgv(t, stubArgv(t, logPath),
		"ps", "-a", "--filter", "label=app-sandbox.managed=1", "--format", "{{.Names}}")

	t.Run("failure", func(t *testing.T) {
		stubDocker(t)
		t.Setenv("DOCKER_STUB_EXIT", "1")
		if _, err := (CLIAdapter{}).PsManaged("{{.Names}}"); err == nil ||
			!strings.Contains(err.Error(), "docker ps failed") {
			t.Errorf("err = %v, want docker ps failed", err)
		}
	})
}

func TestCLIAdapterVersionAndInfo(t *testing.T) {
	t.Run("version ok", func(t *testing.T) {
		logPath := stubDocker(t)
		if err := (CLIAdapter{}).Version(); err != nil {
			t.Errorf("Version: %v", err)
		}
		wantArgv(t, stubArgv(t, logPath), "version")
	})
	t.Run("version unavailable", func(t *testing.T) {
		stubDocker(t)
		t.Setenv("DOCKER_STUB_EXIT", "1")
		if err := (CLIAdapter{}).Version(); err == nil ||
			!strings.Contains(err.Error(), "docker is required") {
			t.Errorf("err = %v, want docker is required", err)
		}
	})
	t.Run("info ok", func(t *testing.T) {
		logPath := stubDocker(t)
		if err := (CLIAdapter{}).Info(); err != nil {
			t.Errorf("Info: %v", err)
		}
		wantArgv(t, stubArgv(t, logPath), "info")
	})
	t.Run("info unreachable", func(t *testing.T) {
		stubDocker(t)
		t.Setenv("DOCKER_STUB_EXIT", "1")
		if err := (CLIAdapter{}).Info(); err == nil ||
			!strings.Contains(err.Error(), "docker daemon unreachable") {
			t.Errorf("err = %v, want docker daemon unreachable", err)
		}
	})
}

func TestCLIAdapterLogsStream(t *testing.T) {
	logPath := stubDocker(t)
	t.Setenv("DOCKER_STUB_STDOUT", "line1\nline2\n")
	var buf bytes.Buffer
	err := CLIAdapter{}.LogsStream(context.Background(), "cid", 200, true, &buf)
	if err != nil {
		t.Fatalf("LogsStream: %v", err)
	}
	if buf.String() != "line1\nline2\n" {
		t.Errorf("streamed = %q, want docker logs output", buf.String())
	}
	wantArgv(t, stubArgv(t, logPath), "logs", "--tail", "200", "-f", "--", "cid")

	t.Run("no follow omits -f", func(t *testing.T) {
		logPath := stubDocker(t)
		var b bytes.Buffer
		if err := (CLIAdapter{}).LogsStream(context.Background(), "cid", 10, false, &b); err != nil {
			t.Fatalf("LogsStream: %v", err)
		}
		wantArgv(t, stubArgv(t, logPath), "logs", "--tail", "10", "--", "cid")
	})
}

func TestCLIAdapterBuildImageStream(t *testing.T) {
	logPath := stubDocker(t)
	t.Setenv("DOCKER_STUB_STDOUT", "step 1\nstep 2\n")
	var buf bytes.Buffer
	err := (CLIAdapter{}).BuildImageStream("/ctx", "tag:1", map[string]string{"INSTALL_NONO": "1"}, &buf)
	if err != nil {
		t.Fatalf("BuildImageStream: %v", err)
	}
	if !strings.Contains(buf.String(), "step 1") {
		t.Fatalf("streamed output = %q, want build output", buf.String())
	}
	argv := stubArgv(t, logPath)
	wantArgv(t, argv, "build", "--build-arg", "INSTALL_NONO=1", "-t", "tag:1", "/ctx")

	t.Run("failure", func(t *testing.T) {
		stubDocker(t)
		t.Setenv("DOCKER_STUB_EXIT", "1")
		t.Setenv("DOCKER_STUB_STDOUT", "partial\n")
		var out bytes.Buffer
		err := (CLIAdapter{}).BuildImageStream("/ctx", "tag:1", nil, &out)
		if err == nil || !strings.Contains(err.Error(), "docker build failed") {
			t.Fatalf("err = %v, want docker build failed", err)
		}
		if !strings.Contains(out.String(), "partial") {
			t.Fatalf("output on failure = %q, want partial output", out.String())
		}
	})
}

// CLIAdapter must satisfy the Adapter interface.
var _ Adapter = CLIAdapter{}
