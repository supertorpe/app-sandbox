package docker

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
)

// Adapter is the docker surface used across the codebase: the Rust
// DockerAdapter trait plus the doctor/session commands (Version, Info,
// Running, LogsStream, PsManaged).
type Adapter interface {
	Version() error
	Info() error
	ImageExists(tag string) (bool, error)
	BuildImage(contextDir, tag string, buildArgs map[string]string) error
	BuildImageCapture(contextDir, tag string, buildArgs map[string]string, limitBytes int64) (string, error)
	BuildImageStream(contextDir, tag string, buildArgs map[string]string, w io.Writer) error
	ImageEntrypoint(tag string) (string, error)
	TagImage(src, dst string) error
	RunDetached(args []string) (string, error)
	Port(id string, containerPort int) (string, error)
	Inspect(id string) (string, error)
	Running(id string) (bool, error)
	LogsStream(ctx context.Context, id string, tail int, follow bool, w io.Writer) error
	Stop(id string) error
	Rm(id string, force bool) error
	Wait(id string) (int, error)
	PsManaged(format string) (string, error) // docker ps -a --filter label=app-sandbox.managed=1 --format <format>
}

// CLIAdapter drives the docker CLI, mirroring Rust's CliDockerAdapter.
type CLIAdapter struct {
	// DockerHost selects the docker daemon (e.g. unix:///run/docker-kata.sock).
	// Empty uses the default docker context/environment.
	DockerHost string
}

func (a CLIAdapter) command(args ...string) *exec.Cmd {
	cmd := exec.Command("docker", args...)
	if strings.TrimSpace(a.DockerHost) != "" {
		cmd.Env = append(os.Environ(), "DOCKER_HOST="+strings.TrimSpace(a.DockerHost))
	}
	return cmd
}

func (a CLIAdapter) commandContext(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "docker", args...)
	if strings.TrimSpace(a.DockerHost) != "" {
		cmd.Env = append(os.Environ(), "DOCKER_HOST="+strings.TrimSpace(a.DockerHost))
	}
	return cmd
}

// captureArgs runs `docker <args...>` collecting stdout. Like Rust's
// Command::output()?, a non-zero exit is not an error — only a failure to
// spawn the process is.
func captureArgs(args ...string) (string, error) {
	var stdout, stderr bytes.Buffer
	cmd := exec.Command("docker", args...)
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			return "", fmt.Errorf("docker: %w", err)
		}
	}
	return stdout.String(), nil
}

// Version runs `docker version` with output discarded (Rust ensure_docker:
// Stdio::null, status only).
func (a CLIAdapter) Version() error {
	cmd := a.command("version")
	cmd.Stdout, cmd.Stderr = io.Discard, io.Discard
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("docker is required: %w", err)
	}
	return nil
}

// Info runs `docker info` with output discarded (Rust doctor: Stdio::null,
// status only).
func (a CLIAdapter) Info() error {
	cmd := a.command("info")
	cmd.Stdout, cmd.Stderr = io.Discard, io.Discard
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("docker daemon unreachable: %w", err)
	}
	return nil
}

// ImageExists reports whether `docker image inspect <tag>` succeeds.
func (a CLIAdapter) ImageExists(tag string) (bool, error) {
	// Output() captures stdout/stderr like Rust's output()?; a non-zero exit
	// (image missing) is a normal "false", only spawn failures error.
	_, err := a.command("image", "inspect", tag).Output()
	if err == nil {
		return true, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return false, nil
	}
	return false, err
}

// BuildImage runs `docker build` with the given build args, streaming output
// to this process's streams like Rust's Command::status().
func (a CLIAdapter) BuildImage(contextDir, tag string, buildArgs map[string]string) error {
	args := []string{"build"}
	for k, v := range buildArgs {
		args = append(args, "--build-arg", k+"="+v)
	}
	args = append(args, "-t", tag, contextDir)
	cmd := a.command(args...)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("docker build failed: %w", err)
	}
	return nil
}

// BuildImageCapture runs `docker build` capturing combined stdout/stderr. The
// returned output is capped to the tail limitBytes when limitBytes > 0.
func (a CLIAdapter) BuildImageCapture(contextDir, tag string, buildArgs map[string]string, limitBytes int64) (string, error) {
	args := []string{"build"}
	for k, v := range buildArgs {
		args = append(args, "--build-arg", k+"="+v)
	}
	args = append(args, "-t", tag, contextDir)
	cmd := a.command(args...)
	var buf bytes.Buffer
	cmd.Stdout, cmd.Stderr = &buf, &buf
	err := cmd.Run()
	out := tailString(buf.String(), limitBytes)
	if err != nil {
		return out, fmt.Errorf("docker build failed: %w", err)
	}
	return out, nil
}

// BuildImageStream runs `docker build` streaming combined stdout/stderr to w.
// It is used by the dashboard path to surface live build output.
func (a CLIAdapter) BuildImageStream(contextDir, tag string, buildArgs map[string]string, w io.Writer) error {
	args := []string{"build"}
	for k, v := range buildArgs {
		args = append(args, "--build-arg", k+"="+v)
	}
	args = append(args, "-t", tag, contextDir)
	cmd := a.command(args...)
	if w == nil {
		w = io.Discard
	}
	cmd.Stdout, cmd.Stderr = w, w
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("docker build failed: %w", err)
	}
	return nil
}

func tailString(s string, limit int64) string {
	if limit <= 0 || int64(len(s)) <= limit {
		return s
	}
	return s[len(s)-int(limit):]
}

// ImageEntrypoint returns the image's configured entrypoint as JSON (the
// docker inspect format). Used for post-build contract verification.
func (a CLIAdapter) ImageEntrypoint(tag string) (string, error) {
	out, err := a.command("image", "inspect", "--format", "{{json .Config.Entrypoint}}", "--", tag).Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return "", fmt.Errorf("docker image inspect failed: %s", strings.TrimSpace(string(exitErr.Stderr)))
		}
		return "", fmt.Errorf("docker image inspect: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
}

// TagImage runs `docker tag`, streaming output like Rust's status().
func (a CLIAdapter) TagImage(src, dst string) error {
	cmd := a.command("tag", src, dst)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("docker tag failed: %w", err)
	}
	return nil
}

// RunDetached runs `docker run -d <args...>` and returns the trimmed
// container id; on failure the error carries docker's stderr, like Rust.
func (a CLIAdapter) RunDetached(args []string) (string, error) {
	full := append([]string{"run", "-d"}, args...)
	out, err := a.command(full...).Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return "", fmt.Errorf("docker run failed: %s", strings.TrimSpace(string(exitErr.Stderr)))
		}
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// Port runs `docker port <id> <port>/tcp` and returns the trimmed mapping.
func (a CLIAdapter) Port(id string, containerPort int) (string, error) {
	out, err := a.command("port", "--", id, strconv.Itoa(containerPort)+"/tcp").Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// Inspect runs `docker inspect <id>` and returns its stdout (Rust: output()?
// with no status check — a missing container yields an empty string).
func (a CLIAdapter) Inspect(id string) (string, error) {
	out, err := a.command("inspect", "--", id).Output()
	if err != nil {
		return "", nil
	}
	return string(out), nil
}

// Running reports whether the container is running, via the inspect JSON like
// Rust's container_running (a missing container inspects to "" → false).
func (a CLIAdapter) Running(id string) (bool, error) {
	out, err := a.Inspect(id)
	if err != nil {
		return false, err
	}
	return strings.Contains(out, `"Running": true`) || strings.Contains(out, `"Running":true`), nil
}

// LogsStream pipes `docker logs --tail <tail> [-f] <id>` into w until the
// process exits or ctx is cancelled.
func (a CLIAdapter) LogsStream(ctx context.Context, id string, tail int, follow bool, w io.Writer) error {
	args := []string{"logs", "--tail", strconv.Itoa(tail)}
	if follow {
		args = append(args, "-f")
	}
	args = append(args, "--", id)
	cmd := a.commandContext(ctx, args...)
	cmd.Stdout, cmd.Stderr = w, w
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("docker logs: %w", err)
	}
	return nil
}

// Stop runs `docker stop <id>`.
func (a CLIAdapter) Stop(id string) error {
	cmd := a.command("stop", "--", id)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("docker stop: %w", err)
	}
	return nil
}

// Rm runs `docker rm [-f] -- <id>`.
func (a CLIAdapter) Rm(id string, force bool) error {
	args := []string{"rm"}
	if force {
		args = append(args, "-f")
	}
	args = append(args, "--", id)
	cmd := a.command(args...)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("docker rm: %w", err)
	}
	return nil
}

// Wait runs `docker wait <id>` and returns the container's exit code;
// unparseable output falls back to 1 (Rust: parse().unwrap_or(1)).
func (a CLIAdapter) Wait(id string) (int, error) {
	out, err := a.command("wait", "--", id).Output()
	if err != nil {
		return 0, err
	}
	n, convErr := strconv.Atoi(strings.TrimSpace(string(out)))
	if convErr != nil {
		return 1, nil
	}
	return n, nil
}

// PsManaged lists managed containers:
// docker ps -a --filter label=app-sandbox.managed=1 --format <format>.
func (a CLIAdapter) PsManaged(format string) (string, error) {
	out, err := a.command("ps", "-a",
		"--filter", "label=app-sandbox.managed=1",
		"--format", format).Output()
	if err != nil {
		return "", fmt.Errorf("docker ps failed: %w", err)
	}
	return string(out), nil
}

// CLIAdapter satisfies Adapter.
var _ Adapter = CLIAdapter{}
