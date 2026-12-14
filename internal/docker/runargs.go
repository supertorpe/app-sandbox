package docker

import (
	"encoding/base64"
	"fmt"
	"path/filepath"
	"strconv"

	"app-sandbox/internal/domain"
)

// RunContext carries the runtime facts a validated spec cannot know: the
// image to run, the container name, the invoking user, and the optional
// host-side port and app parent directory. Mirrors Rust's
// docker::run::RunContext.
type RunContext struct {
	Image         string
	ContainerName string
	UID           int
	GID           int
	HostPort      *int
	AppDir        *string
	MonitorDir    *string // host path mounted to /sandbox-monitor:rw
}

// BuildRunArgs composes the docker run arguments for spec, porting Rust's
// build_run_args_with_context field-for-field: name/user, env, port
// mapping, mounts, resource flags, security defaults, derived env block,
// labels — image last.
func BuildRunArgs(spec *domain.ValidatedRunSpec, ctx *RunContext) []string {
	s := &spec.Spec
	var args []string

	args = append(args, "--name", ctx.ContainerName)
	args = append(args, "--user", fmt.Sprintf("%d:%d", ctx.UID, ctx.GID))

	if s.Profile != nil {
		args = append(args, "-e", "HOME=/sandbox-profile/home")
		args = append(args, "-e", "SANDBOX_PROFILE=1")
	} else {
		args = append(args, "-e", "HOME=/dev/shm/app-home")
	}
	args = append(args, "-e", "XDG_RUNTIME_DIR=/dev/shm/sandbox-runtime")

	// Host port takes precedence over the spec port; neither set means an
	// ephemeral host port (bind::6080).
	var mapping string
	switch {
	case ctx.HostPort != nil:
		mapping = fmt.Sprintf("%s:%d:6080", s.Bind, *ctx.HostPort)
	case s.Port != nil:
		mapping = fmt.Sprintf("%s:%d:6080", s.Bind, *s.Port)
	default:
		mapping = fmt.Sprintf("%s::6080", s.Bind)
	}
	args = append(args, "-p", mapping)

	if ctx.AppDir != nil {
		args = append(args, "-v", *ctx.AppDir+":/sandbox/host-app:ro")
	}
	if s.Profile != nil {
		args = append(args, "-v", *s.Profile+":/sandbox-profile:rw")
	}
	if s.Output != nil {
		args = append(args, "-v", *s.Output+":/sandbox-output:rw")
	}
	for _, ip := range s.Inputs {
		base, ok := fileName(ip)
		if !ok {
			base = "input"
		}
		args = append(args, "-v", fmt.Sprintf("%s:/sandbox-input/%s:ro", ip, base))
	}
	if ctx.MonitorDir != nil {
		args = append(args, "-v", *ctx.MonitorDir+":/sandbox-monitor:rw")
	}

	tmpSize := s.TmpSize
	if tmpSize == "" {
		tmpSize = "1g"
	}
	args = append(args, "--tmpfs", "/tmp:rw,exec,nosuid,nodev,size="+tmpSize)
	args = append(args, "--shm-size", s.ShmSize)
	if s.Memory != nil {
		args = append(args, "--memory", *s.Memory)
	}
	if s.CPUs != nil {
		args = append(args, "--cpus", *s.CPUs)
	}
	if s.PidsLimit > 0 {
		args = append(args, "--pids-limit", strconv.Itoa(s.PidsLimit))
	}
	// Keep the soft fd limit at runc's default. A kata guest otherwise
	// defaults RLIMIT_NOFILE to ~1e9, and x11vnc scans the whole fd table
	// before serving RFB — noVNC then hangs at "Connecting...".
	args = append(args, "--ulimit", "nofile=1024:524288")

	args = append(args, "--security-opt", "no-new-privileges:true")
	args = append(args, "--cap-drop", "ALL")
	monitorActive := ctx.MonitorDir != nil
	if monitorActive && s.MonitorFSEnabled() {
		args = append(args, "--cap-add", "SYS_PTRACE")
	}

	if s.Runtime != nil {
		args = append(args, "--runtime", *s.Runtime)
	}
	if s.ShareDir != nil {
		args = append(args, "-v", fmt.Sprintf("%s:/sandbox-share:%s", *s.ShareDir, s.ShareMode))
	}
	if s.Workdir != nil {
		args = append(args, "--workdir", *s.Workdir)
		args = append(args, "-e", "WORKDIR="+*s.Workdir)
	}

	appBasename := ""
	if s.AppPath != nil {
		if b, ok := fileName(*s.AppPath); ok {
			appBasename = b
		}
	}
	hasShare, hasOutput, hasInput := "0", "0", "0"
	if s.ShareDir != nil {
		hasShare = "1"
	}
	if s.Output != nil {
		hasOutput = "1"
	}
	if len(s.Inputs) > 0 {
		hasInput = "1"
	}
	shellMode := "0"
	if s.ShellMode {
		shellMode = "1"
	}

	args = append(args, "-e", "APP_BASENAME="+appBasename)
	args = append(args, "-e", "APP_ARGS_B64="+encodeAppArgsB64(s.AppArgs))
	args = append(args, "-e", "INNER_SANDBOX="+s.InnerSandbox)
	args = append(args, "-e", "HAS_SHARE="+hasShare)
	args = append(args, "-e", "SHARE_MODE="+s.ShareMode)
	args = append(args, "-e", "SHELL_MODE="+shellMode)
	args = append(args, "-e", "SANDBOX_RESOLUTION="+s.Resolution)
	if s.DPI != nil {
		args = append(args, "-e", "SANDBOX_DPI="+*s.DPI)
	}
	args = append(args, "-e", "SANDBOX_CLIPBOARD="+s.Clipboard)
	args = append(args, "-e", "HAS_OUTPUT="+hasOutput)
	args = append(args, "-e", "HAS_INPUT="+hasInput)
	if monitorActive && s.MonitorEnabled() {
		args = append(args, "-e", "MONITOR=1")
	} else {
		args = append(args, "-e", "MONITOR=0")
	}
	if monitorActive && s.MonitorFSEnabled() {
		args = append(args, "-e", "MONITOR_FS=1")
	} else {
		args = append(args, "-e", "MONITOR_FS=0")
	}

	for _, ef := range s.EnvFiles {
		args = append(args, "--env-file", ef)
	}
	for _, ev := range s.EnvVars {
		args = append(args, "-e", ev)
	}

	appLabel := appBasename
	if appLabel == "" {
		appLabel = "shell"
	}
	profileLabel := ""
	if s.Profile != nil {
		profileLabel = *s.Profile
	}
	args = append(args, "--label", "app-sandbox.managed=1")
	args = append(args, "--label", "app-sandbox.name="+ctx.ContainerName)
	args = append(args, "--label", "app-sandbox.app="+appLabel)
	args = append(args, "--label", "app-sandbox.profile="+profileLabel)

	args = append(args, ctx.Image)
	return args
}

// fileName mirrors Rust's Path::file_name: it returns false for "", ".",
// ".." and the root, where Rust yields None (callers then fall back to
// "input" or the empty basename).
func fileName(p string) (string, bool) {
	base := filepath.Base(filepath.Clean(p))
	if base == "." || base == ".." || base == "/" {
		return "", false
	}
	return base, true
}

// encodeAppArgsB64 mirrors Rust's encode_app_args_b64: empty input → "",
// otherwise standard base64 over each arg followed by a NUL byte.
func encodeAppArgsB64(args []string) string {
	if len(args) == 0 {
		return ""
	}
	var buf []byte
	for _, a := range args {
		buf = append(buf, a...)
		buf = append(buf, 0)
	}
	return base64.StdEncoding.EncodeToString(buf)
}
