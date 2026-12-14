package docker

import (
	"os"
	"reflect"
	"testing"

	"app-sandbox/internal/domain"
)

// validatedShell mirrors the Rust test helper in tests/docker_run_args.rs:
// DefaultRunSpec with shell_mode, then ApplyPreset + Validate.
func validatedShell(t *testing.T, mutate func(*domain.RunSpec)) *domain.ValidatedRunSpec {
	t.Helper()
	s := domain.DefaultRunSpec()
	s.ShellMode = true
	if mutate != nil {
		mutate(&s)
	}
	s.ApplyPreset()
	v, err := s.Validate()
	if err != nil {
		t.Fatalf("validate: %v", err)
	}
	return v
}

// hasPair reports whether flag and value appear adjacently in args.
func hasPair(args []string, flag, value string) bool {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == flag && args[i+1] == value {
			return true
		}
	}
	return false
}

func requirePair(t *testing.T, args []string, flag, value string) {
	t.Helper()
	if !hasPair(args, flag, value) {
		t.Errorf("missing pair %s %s\nargs: %q", flag, value, args)
	}
}

// countToken counts occurrences of an exact token in args.
func countToken(args []string, tok string) int {
	n := 0
	for _, a := range args {
		if a == tok {
			n++
		}
	}
	return n
}

func requireCount(t *testing.T, args []string, tok string, want int) {
	t.Helper()
	if got := countToken(args, tok); got != want {
		t.Errorf("token %q appears %d times, want %d\nargs: %q", tok, got, want, args)
	}
}

func indexOf(args []string, tok string) int {
	for i, a := range args {
		if a == tok {
			return i
		}
	}
	return -1
}

func strPtr(s string) *string { return &s }
func intPtr(i int) *int       { return &i }

// TestBuildRunArgsMinimal is golden group (a): a default shell-mode run must
// carry the security defaults, the ephemeral port mapping, the app-parent
// mount, the managed labels and the empty APP_ARGS_B64 encoding.
func TestBuildRunArgsMinimal(t *testing.T) {
	spec := validatedShell(t, nil)
	appDir := "/host/app" // ctx.AppDir is not validated; fixed keeps goldens stable
	ctx := &RunContext{
		Image:         "app-sandbox:test",
		ContainerName: "app-sandbox-test",
		UID:           1000,
		GID:           1000,
		HostPort:      nil,
		AppDir:        &appDir,
	}
	args := BuildRunArgs(spec, ctx)

	requirePair(t, args, "--name", "app-sandbox-test")
	requirePair(t, args, "--user", "1000:1000")
	requirePair(t, args, "-e", "HOME=/dev/shm/app-home")
	requirePair(t, args, "-e", "XDG_RUNTIME_DIR=/dev/shm/sandbox-runtime")
	requirePair(t, args, "-p", "127.0.0.1::6080")
	requirePair(t, args, "-v", "/host/app:/sandbox/host-app:ro")
	requirePair(t, args, "--tmpfs", "/tmp:rw,exec,nosuid,nodev,size=1g")
	requirePair(t, args, "--shm-size", "512m")
	requirePair(t, args, "--pids-limit", "512")
	requirePair(t, args, "--ulimit", "nofile=1024:524288")
	requirePair(t, args, "--security-opt", "no-new-privileges:true")
	requirePair(t, args, "--cap-drop", "ALL")

	requirePair(t, args, "-e", "APP_BASENAME=")
	requirePair(t, args, "-e", "APP_ARGS_B64=") // empty args → empty encoding
	requirePair(t, args, "-e", "INNER_SANDBOX=none")
	requirePair(t, args, "-e", "HAS_SHARE=0")
	requirePair(t, args, "-e", "SHARE_MODE=rw")
	requirePair(t, args, "-e", "SHELL_MODE=1")
	requirePair(t, args, "-e", "SANDBOX_RESOLUTION=1280x800x24")
	requirePair(t, args, "-e", "SANDBOX_CLIPBOARD=on")
	requirePair(t, args, "-e", "HAS_OUTPUT=0")
	requirePair(t, args, "-e", "HAS_INPUT=0")

	requirePair(t, args, "--label", "app-sandbox.managed=1")
	requirePair(t, args, "--label", "app-sandbox.name=app-sandbox-test")
	requirePair(t, args, "--label", "app-sandbox.app=shell")
	requirePair(t, args, "--label", "app-sandbox.profile=")

	// Default (non-profile) run must not carry profile env or mounts.
	if hasPair(args, "-e", "HOME=/sandbox-profile/home") {
		t.Errorf("unexpected profile HOME in default run: %q", args)
	}
	if hasPair(args, "-e", "SANDBOX_PROFILE=1") {
		t.Errorf("unexpected SANDBOX_PROFILE in default run: %q", args)
	}
	// No resource flags beyond the defaults.
	requireCount(t, args, "--memory", 0)
	requireCount(t, args, "--cpus", 0)
	requireCount(t, args, "--network", 0)
	requireCount(t, args, "--runtime", 0)
	requireCount(t, args, "--env-file", 0)

	// Image is the final element.
	if got := args[len(args)-1]; got != ctx.Image {
		t.Errorf("last element = %q, want image %q", got, ctx.Image)
	}
}

// TestBuildRunArgsFull is golden group (b): every optional flag appears
// exactly once with the spec's values.
func TestBuildRunArgsFull(t *testing.T) {
	tmp := t.TempDir()
	appPath := tmp + "/app/myapp"
	share := tmp + "/share"
	output := tmp + "/out"
	profile := tmp + "/profile"
	envFile := tmp + "/envs"
	in1 := tmp + "/in1/report.csv"
	in2 := tmp + "/in2/notes.txt"
	for _, p := range []string{tmp + "/app", tmp + "/in1", tmp + "/in2"} {
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", p, err)
		}
	}
	for _, p := range []string{appPath, envFile, in1, in2} {
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatalf("write %s: %v", p, err)
		}
	}
	for _, p := range []string{share, output, profile} {
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", p, err)
		}
	}

	s := domain.DefaultRunSpec()
	s.ShellMode = false
	s.AppPath = strPtr(appPath)
	s.AppArgs = []string{"--flag", "va lue"}
	s.Runtime = strPtr("sysboxr")
	s.ShareDir = strPtr(share)
	s.ShareMode = "ro"
	s.Inputs = []string{in1, in2}
	s.Output = strPtr(output)
	s.Profile = strPtr(profile)
	s.EnvFiles = []string{envFile}
	s.EnvVars = []string{"FOO=1", "BAR=2"}
	s.Workdir = strPtr("/work/dir")
	s.DPI = strPtr("144")
	s.Clipboard = "off"
	s.Resolution = "1920x1080x24"
	s.Memory = strPtr("1g")
	s.CPUs = strPtr("1.5")
	s.ShmSize = "768m"
	s.PidsLimit = 1024
	s.Port = intPtr(8080)
	s.ApplyPreset()
	spec, err := s.Validate()
	if err != nil {
		t.Fatalf("validate: %v", err)
	}

	ctx := &RunContext{
		Image:         "app-sandbox:test",
		ContainerName: "app-sandbox-test",
		UID:           1000,
		GID:           1000,
		HostPort:      nil, // spec.Port applies when no host port is bound
	}
	args := BuildRunArgs(spec, ctx)

	// Each flag exactly once.
	for _, flag := range []string{
		"--name", "--user", "-p", "--tmpfs", "--shm-size", "--memory",
		"--cpus", "--pids-limit", "--ulimit", "--security-opt", "--cap-drop",
		"--runtime", "--workdir", "--env-file",
	} {
		requireCount(t, args, flag, 1)
	}
	requireCount(t, args, "--label", 4)

	// Mounts: profile/output :rw, inputs :ro with basenames, share with mode.
	requireCount(t, args, "-v", 5)
	requirePair(t, args, "-v", profile+":/sandbox-profile:rw")
	requirePair(t, args, "-v", output+":/sandbox-output:rw")
	requirePair(t, args, "-v", in1+":/sandbox-input/report.csv:ro")
	requirePair(t, args, "-v", in2+":/sandbox-input/notes.txt:ro")
	requirePair(t, args, "-v", share+":/sandbox-share:ro")

	// Port mapping uses spec.Port when HostPort is unset.
	requirePair(t, args, "-p", "127.0.0.1:8080:6080")

	// Resource flags carry spec values.
	requirePair(t, args, "--shm-size", "768m")
	requirePair(t, args, "--memory", "1g")
	requirePair(t, args, "--cpus", "1.5")
	requirePair(t, args, "--pids-limit", "1024")
	requirePair(t, args, "--ulimit", "nofile=1024:524288")
	requirePair(t, args, "--runtime", "sysboxr")
	requirePair(t, args, "--workdir", "/work/dir")

	// Profile run env: profile HOME + marker instead of the default HOME.
	requirePair(t, args, "-e", "HOME=/sandbox-profile/home")
	requirePair(t, args, "-e", "SANDBOX_PROFILE=1")
	if hasPair(args, "-e", "HOME=/dev/shm/app-home") {
		t.Errorf("default HOME leaked into profile run: %q", args)
	}

	// Repeated -e pairs and workdir env.
	requirePair(t, args, "-e", "FOO=1")
	requirePair(t, args, "-e", "BAR=2")
	requirePair(t, args, "-e", "WORKDIR=/work/dir")
	requirePair(t, args, "--env-file", envFile)

	// Derived env values.
	requirePair(t, args, "-e", "APP_BASENAME=myapp")
	requirePair(t, args, "-e", "APP_ARGS_B64=LS1mbGFnAHZhIGx1ZQA=") // "--flag\0va lue\0"
	requirePair(t, args, "-e", "SHELL_MODE=0")
	requirePair(t, args, "-e", "HAS_SHARE=1")
	requirePair(t, args, "-e", "SHARE_MODE=ro")
	requirePair(t, args, "-e", "SANDBOX_RESOLUTION=1920x1080x24")
	requirePair(t, args, "-e", "SANDBOX_DPI=144")
	requirePair(t, args, "-e", "SANDBOX_CLIPBOARD=off")
	requirePair(t, args, "-e", "HAS_OUTPUT=1")
	requirePair(t, args, "-e", "HAS_INPUT=1")
	requirePair(t, args, "-e", "XDG_RUNTIME_DIR=/dev/shm/sandbox-runtime")

	// Labels carry the app basename and profile path.
	requirePair(t, args, "--label", "app-sandbox.managed=1")
	requirePair(t, args, "--label", "app-sandbox.name=app-sandbox-test")
	requirePair(t, args, "--label", "app-sandbox.app=myapp")
	requirePair(t, args, "--label", "app-sandbox.profile="+profile)

	// Repeated env vars must not be collapsed.
	requireCount(t, args, "FOO=1", 1)
	requireCount(t, args, "BAR=2", 1)

	if got := args[len(args)-1]; got != ctx.Image {
		t.Errorf("last element = %q, want image %q", got, ctx.Image)
	}
}

// TestBuildRunArgsOrder is golden group (c): the full minimal sequence is
// pinned exactly (a set/multiset check for every token whose order the
// implementation fixes), plus the two named order rules — image last and
// --tmpfs before --shm-size.
func TestBuildRunArgsOrder(t *testing.T) {
	spec := validatedShell(t, nil)
	appDir := "/host/app"
	ctx := &RunContext{
		Image:         "app-sandbox:test",
		ContainerName: "app-sandbox-test",
		UID:           1000,
		GID:           1000,
		HostPort:      nil,
		AppDir:        &appDir,
	}
	args := BuildRunArgs(spec, ctx)

	want := []string{
		"--name", "app-sandbox-test",
		"--user", "1000:1000",
		"-e", "HOME=/dev/shm/app-home",
		"-e", "XDG_RUNTIME_DIR=/dev/shm/sandbox-runtime",
		"-p", "127.0.0.1::6080",
		"-v", "/host/app:/sandbox/host-app:ro",
		"--tmpfs", "/tmp:rw,exec,nosuid,nodev,size=1g",
		"--shm-size", "512m",
		"--pids-limit", "512",
		"--ulimit", "nofile=1024:524288",
		"--security-opt", "no-new-privileges:true",
		"--cap-drop", "ALL",
		"-e", "APP_BASENAME=",
		"-e", "APP_ARGS_B64=",
		"-e", "INNER_SANDBOX=none",
		"-e", "HAS_SHARE=0",
		"-e", "SHARE_MODE=rw",
		"-e", "SHELL_MODE=1",
		"-e", "SANDBOX_RESOLUTION=1280x800x24",
		"-e", "SANDBOX_CLIPBOARD=on",
		"-e", "HAS_OUTPUT=0",
		"-e", "HAS_INPUT=0",
		"-e", "MONITOR=0",
		"-e", "MONITOR_FS=0",
		"--label", "app-sandbox.managed=1",
		"--label", "app-sandbox.name=app-sandbox-test",
		"--label", "app-sandbox.app=shell",
		"--label", "app-sandbox.profile=",
		"app-sandbox:test",
	}
	if !reflect.DeepEqual(args, want) {
		t.Errorf("args mismatch\ngot:  %q\nwant: %q", args, want)
	}

	// Named order rules (implied by the golden, asserted explicitly).
	if got := args[len(args)-1]; got != ctx.Image {
		t.Errorf("image must be last, got %q", got)
	}
	tmpfsIdx, shmIdx := indexOf(args, "--tmpfs"), indexOf(args, "--shm-size")
	if tmpfsIdx < 0 || shmIdx < 0 {
		t.Fatalf("missing --tmpfs or --shm-size: %q", args)
	}
	if tmpfsIdx > shmIdx {
		t.Errorf("--tmpfs (idx %d) must precede --shm-size (idx %d)", tmpfsIdx, shmIdx)
	}
	// Opening pair order: --name <name> --user <uid:gid>.
	if args[0] != "--name" || args[1] != "app-sandbox-test" ||
		args[2] != "--user" || args[3] != "1000:1000" {
		t.Errorf("opening pair order wrong: %q", args[:4])
	}
}

// TestBuildRunArgsShareMountAndInputFallback covers the remaining value
// branches: the default rw share mode, and Rust's file_name fallback to
// "input" for a path with no file name ("/" passes validation's existence
// check but Path::file_name yields None).
func TestBuildRunArgsShareMountAndInputFallback(t *testing.T) {
	tmp := t.TempDir()
	share := tmp + "/share"
	if err := os.MkdirAll(share, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", share, err)
	}
	spec := validatedShell(t, func(s *domain.RunSpec) {
		s.ShareDir = &share // ShareMode stays the default "rw"
		s.Inputs = []string{"/"}
	})
	ctx := &RunContext{
		Image:         "app-sandbox:test",
		ContainerName: "app-sandbox-test",
		UID:           1000,
		GID:           1000,
	}
	args := BuildRunArgs(spec, ctx)

	requirePair(t, args, "-v", share+":/sandbox-share:rw")
	requirePair(t, args, "-e", "SHARE_MODE=rw")
	requirePair(t, args, "-v", "/:/sandbox-input/input:ro")
	requirePair(t, args, "-e", "HAS_SHARE=1")
	requirePair(t, args, "-e", "HAS_INPUT=1")
}

// TestBuildRunArgsPortMapping pins the three (hostPort, specPort) cases from
// Rust's match in build_run_args_with_context.
func TestBuildRunArgsPortMapping(t *testing.T) {
	tests := []struct {
		name     string
		hostPort *int
		port     *int
		want     string
	}{
		{"host port wins over spec port", intPtr(9999), intPtr(8080), "127.0.0.1:9999:6080"},
		{"spec port only", nil, intPtr(8080), "127.0.0.1:8080:6080"},
		{"ephemeral when neither set", nil, nil, "127.0.0.1::6080"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			spec := validatedShell(t, func(s *domain.RunSpec) { s.Port = tc.port })
			ctx := &RunContext{
				Image:         "app-sandbox:test",
				ContainerName: "app-sandbox-test",
				UID:           1000,
				GID:           1000,
				HostPort:      tc.hostPort,
			}
			args := BuildRunArgs(spec, ctx)
			requirePair(t, args, "-p", tc.want)
			requireCount(t, args, "-p", 1)
		})
	}
}

// TestBuildRunArgsAppArgsB64 pins encode_app_args_b64: empty → "", otherwise
// standard base64 over NUL-separated args (each arg followed by a NUL).
func TestBuildRunArgsAppArgsB64(t *testing.T) {
	tests := []struct {
		name    string
		appArgs []string
		want    string
	}{
		{"empty args", nil, ""},
		{"empty slice", []string{}, ""},
		{"two args", []string{"a", "b"}, "YQBiAA=="}, // base64("a\x00b\x00")
		{"spaces preserved", []string{"--flag", "va lue"}, "LS1mbGFnAHZhIGx1ZQA="},
		{"utf-8 bytes", []string{"héllo"}, "aMOpbGxvAA=="},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			spec := validatedShell(t, func(s *domain.RunSpec) { s.AppArgs = tc.appArgs })
			ctx := &RunContext{
				Image:         "app-sandbox:test",
				ContainerName: "app-sandbox-test",
				UID:           1000,
				GID:           1000,
			}
			args := BuildRunArgs(spec, ctx)
			requirePair(t, args, "-e", "APP_ARGS_B64="+tc.want)
		})
	}
}

func TestBuildRunArgsMonitorMountAndEnv(t *testing.T) {
	monitorDir := "/host/monitor"
	spec := validatedShell(t, func(s *domain.RunSpec) {
		s.Monitor = domain.BoolPtr(true)
	})
	ctx := &RunContext{
		Image:         "app-sandbox:test",
		ContainerName: "app-sandbox-test",
		UID:           1000,
		GID:           1000,
		MonitorDir:    &monitorDir,
	}
	args := BuildRunArgs(spec, ctx)

	requirePair(t, args, "-v", "/host/monitor:/sandbox-monitor:rw")
	requirePair(t, args, "-e", "MONITOR=1")
	// Network-monitor-only: FS must stay off and no ptrace cap.
	requirePair(t, args, "-e", "MONITOR_FS=0")
	requireCount(t, args, "--cap-add", 0)
	if hasPair(args, "--cap-add", "SYS_PTRACE") {
		t.Errorf("unexpected SYS_PTRACE for network-monitor-only: %q", args)
	}
}

func TestBuildRunArgsMonitorFSAddsSysPtraceOnlyWhenMounted(t *testing.T) {
	monitorDir := "/host/monitor"
	specFS := validatedShell(t, func(s *domain.RunSpec) {
		s.MonitorFS = domain.BoolPtr(true)
	})
	ctx := &RunContext{
		Image:         "app-sandbox:test",
		ContainerName: "app-sandbox-test",
		UID:           1000,
		GID:           1000,
		MonitorDir:    &monitorDir,
	}
	argsFS := BuildRunArgs(specFS, ctx)
	requirePair(t, argsFS, "-e", "MONITOR_FS=1")
	requirePair(t, argsFS, "--cap-add", "SYS_PTRACE")

	specNoFS := validatedShell(t, func(s *domain.RunSpec) {
		s.MonitorFS = domain.BoolPtr(false)
	})
	argsNoFS := BuildRunArgs(specNoFS, ctx)
	requirePair(t, argsNoFS, "-e", "MONITOR_FS=0")
	requireCount(t, argsNoFS, "--cap-add", 0)
	if hasPair(argsNoFS, "--cap-add", "SYS_PTRACE") {
		t.Errorf("unexpected SYS_PTRACE when monitor_fs disabled: %q", argsNoFS)
	}
}

func TestBuildRunArgsMonitorNotEmittedWithoutMount(t *testing.T) {
	// Monitor setup failed (no mounted monitor dir): do not claim active monitoring
	// inside the container, and do not add FS-only ptrace capability.
	spec := validatedShell(t, func(s *domain.RunSpec) {
		s.Monitor = domain.BoolPtr(true)
		s.MonitorFS = domain.BoolPtr(true)
	})
	ctx := &RunContext{
		Image:         "app-sandbox:test",
		ContainerName: "app-sandbox-test",
		UID:           1000,
		GID:           1000,
		MonitorDir:    nil,
	}
	args := BuildRunArgs(spec, ctx)
	requirePair(t, args, "-e", "MONITOR=0")
	requirePair(t, args, "-e", "MONITOR_FS=0")
	requireCount(t, args, "--cap-add", 0)
	if hasPair(args, "--cap-add", "SYS_PTRACE") {
		t.Errorf("unexpected SYS_PTRACE when monitor dir missing: %q", args)
	}
	if hasPair(args, "-v", "/sandbox-monitor:rw") {
		t.Errorf("unexpected monitor mount when monitor dir missing: %q", args)
	}
}
