// This file holds the CLI entry point logic (runCLI), the command dispatch
// port of Rust src/main.rs::run, and run_spec — main.go only wires process
// metadata and os.Exit.
package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"

	"app-sandbox/internal/cli"
	"app-sandbox/internal/config"
	"app-sandbox/internal/desktop"
	"app-sandbox/internal/docker"
	"app-sandbox/internal/doctor"
	"app-sandbox/internal/domain"
	"app-sandbox/internal/imageprofile"
	"app-sandbox/internal/run"
	"app-sandbox/internal/session"
	"app-sandbox/internal/state"
	"app-sandbox/internal/webserver"
)

// interrupt is the injectable signal source for serveDashboard (spec §7.3).
// Production leaves it nil and serveDashboard installs a real
// signal.Notify(SIGINT/SIGTERM) channel; tests assign their own channel
// and send on it to trigger the shutdown path without signalling the whole
// test process.
var interrupt chan os.Signal

// defaultWebAddr is the dashboard listen address when -web-addr is absent:
// loopback with an ephemeral port (spec §7.2).
const defaultWebAddr = "127.0.0.1:0"

// runCLI handles the CLI entry point for tests and production. It returns
// the process exit code with Rust src/main.rs's mapping: 0 success, 2 for
// --version/--help, parse errors and usage-ish errors ("missing <app>",
// "usage"), 1 for every other failure.
func runCLI(args []string) int {
	// The leading-only -web-addr/-web-allow-remote flags are consumed before
	// anything else sees the rest (spec §7.2).
	addr, rest, allowRemote, sawDash, werr := parseWebAddr(args)
	if werr != nil {
		fmt.Fprintf(os.Stderr, "[sandbox] %s\n", werr)
		printUsage()
		return 2
	}

	// Rust main scans the whole argv for --version first, then --help/-h,
	// before any parsing.
	for _, a := range rest {
		if a == "--version" {
			fmt.Println(versionLine(runtime.Version()))
			return 0
		}
	}
	for _, a := range rest {
		if a == "--help" || a == "-h" {
			printUsage()
			return 0
		}
	}

	cmd, err := cli.Parse(rest)
	if err != nil {
		// Rust's parse branch prints only the message — no usage.
		fmt.Fprintf(os.Stderr, "[sandbox] %s\n", err)
		return 2
	}

	if sawDash && !dashboardAllowedWithCommand(cmd) {
		fmt.Fprintf(os.Stderr, "[sandbox] %s\n", fmt.Errorf("-web-addr/-web-allow-remote are valid only in dashboard mode (no arguments or gui) or before a fallthrough app invocation, not with %q", strings.Join(rest, " ")))
		printUsage()
		return 2
	}

	code, err := dispatch(cmd, addr, allowRemote)
	if err != nil {
		msg := err.Error()
		fmt.Fprintf(os.Stderr, "[sandbox] %s\n", msg)
		lower := strings.ToLower(msg)
		if strings.Contains(lower, "missing <app>") || strings.Contains(lower, "usage") {
			printUsage()
			return 2
		}
		return 1
	}
	return code
}

// dashboardAllowedWithCommand reports whether leading dashboard flags may be
// combined with a parsed command. Dashboard mode (gui) and fallthrough app
// invocations routed to dashboard prefill are allowed; explicit subcommands are
// not, to avoid ambiguous combos like "-web-addr ... ps".
func dashboardAllowedWithCommand(cmd cli.Command) bool {
	if cmd.Kind == cli.KindGui {
		return true
	}
	if cmd.Kind == cli.KindRun && !cmd.ExplicitRun {
		return true
	}
	return false
}

func prefillSpec(spec domain.RunSpec) domain.RunSpec {
	spec.EnvVars = nil // secrets must not be placed in dashboard URLs
	return spec
}

func dashboardPrefillPath(spec domain.RunSpec) (string, error) {
	b, err := json.Marshal(prefillSpec(spec))
	if err != nil {
		return "", err
	}
	return "/launcher?prefill=" + base64.RawURLEncoding.EncodeToString(b), nil
}

// parseWebAddr consumes the leading-only -web-addr/-web-allow-remote flags
// before cli.Parse sees the rest (spec §7.2). It validates flag position,
// value shape, and loopback safety, but does not decide whether the remainder
// is a supported dashboard invocation; runCLI does that after parsing so a
// fallthrough app invocation can be routed to dashboard prefill.
func isLoopbackHost(host string) bool {
	h := strings.TrimSpace(strings.ToLower(host))
	if h == "localhost" || h == "127.0.0.1" || h == "::1" || h == "[::1]" {
		return true
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && ip.IsLoopback()
}

func parseWebAddr(args []string) (addr string, rest []string, allowRemote bool, sawDashboardFlag bool, err error) {
	addr, rest = defaultWebAddr, args
	allowRemote = false
	sawDashboardFlag = false
	// Consume leading dashboard flags in any order.
	for {
		if len(rest) > 0 && rest[0] == "-web-allow-remote" {
			allowRemote = true
			sawDashboardFlag = true
			rest = rest[1:]
			continue
		}
		if len(rest) > 0 && rest[0] == "-web-addr" {
			if len(rest) < 2 {
				return "", nil, false, false, errors.New("-web-addr requires a host:port value")
			}
			addr = rest[1]
			sawDashboardFlag = true
			rest = rest[2:]
			continue
		}
		break
	}
	host, _, e := net.SplitHostPort(addr)
	if e != nil {
		return "", nil, false, false, fmt.Errorf("invalid -web-addr %q (expected host:port)", addr)
	}
	if !allowRemote && !isLoopbackHost(host) {
		return "", nil, false, false, fmt.Errorf("invalid -web-addr %q (host must be loopback; pass -web-allow-remote to override)", addr)
	}
	for _, a := range rest {
		if a == "-web-addr" || a == "-web-allow-remote" {
			return "", nil, false, false, errors.New("-web-addr/-web-allow-remote must come before the subcommand (leading-only flags)")
		}
	}
	return addr, rest, allowRemote, sawDashboardFlag, nil
}

// dispatch executes a parsed command and returns its exit code, mirroring
// Rust src/main.rs::run. webAddr is the -web-addr listen address, only
// consumed by the dashboard arm. Errors bubble up to runCLI, which prints
// the [sandbox]-prefixed message and classifies the exit code.
func dispatch(cmd cli.Command, webAddr string, allowRemote bool) (int, error) {
	switch cmd.Kind {
	case cli.KindGui:
		return serveDashboard(webAddr, allowRemote, "")
	case cli.KindRun:
		if !cmd.ExplicitRun {
			path, err := dashboardPrefillPath(cmd.Spec)
			if err != nil {
				return 0, err
			}
			return serveDashboard(webAddr, allowRemote, path)
		}
		spec := cmd.Spec
		spec.ApplyPreset()
		validated, err := spec.Validate()
		if err != nil {
			return 0, err
		}
		return runSpec(validated)
	case cli.KindLaunch:
		store := config.NewStore(state.FromXDG())
		spec, err := store.LaunchSpec(cmd.Name, cmd.AppArgs)
		if err != nil {
			return 0, configError(err)
		}
		validated, err := spec.Validate()
		if err != nil {
			return 0, err
		}
		return runSpec(validated)
	case cli.KindConfigList, cli.KindConfigShow, cli.KindConfigRm:
		return dispatchConfig(cmd)
	case cli.KindList:
		paths := state.FromXDG()
		rows, err := session.ListAll(docker.CLIAdapter{}, paths.StateDir())
		if err != nil {
			return 0, err
		}
		fmt.Printf("%-28s %-20s %-20s %-45s %-20s CREATED\n",
			"NAME", "STATUS", "APP", "URL", "PROFILE")
		for _, r := range rows {
			fmt.Printf("%-28s %-20s %-20s %-45s %-20s %s\n",
				r.Name, r.Status, r.App, r.URL, r.Profile, r.Created)
		}
		return 0, nil
	case cli.KindLogs:
		a := session.AdapterForContainer(docker.CLIAdapter{}, state.FromXDG().StateDir(), cmd.Name)
		if err := session.Logs(a, cmd.Name, cmd.Tail, cmd.Follow, os.Stdout); err != nil {
			return 0, err
		}
		return 0, nil
	case cli.KindOpen:
		a := session.AdapterForContainer(docker.CLIAdapter{}, state.FromXDG().StateDir(), cmd.Name)
		url, err := session.OpenURL(a, cmd.Name)
		if err != nil {
			return 0, err
		}
		fmt.Printf("Open: %s\n", url)
		session.OpenBrowser(url)
		return 0, nil
	case cli.KindStop:
		a := session.AdapterForContainer(docker.CLIAdapter{}, state.FromXDG().StateDir(), cmd.Name)
		if err := session.Stop(a, cmd.Name); err != nil {
			return 0, err
		}
		return 0, nil
	case cli.KindRm:
		stateDir := state.FromXDG().StateDir()
		a := session.AdapterForContainer(docker.CLIAdapter{}, stateDir, cmd.Name)
		if err := session.Rm(a, cmd.Name, cmd.Force, stateDir); err != nil {
			return 0, err
		}
		return 0, nil
	case cli.KindInspect:
		a := session.AdapterForContainer(docker.CLIAdapter{}, state.FromXDG().StateDir(), cmd.Name)
		text, err := session.Inspect(a, cmd.Name)
		if err != nil {
			return 0, err
		}
		fmt.Print(text)
		return 0, nil
	case cli.KindDoctor:
		return doctor.Run(docker.CLIAdapter{}, state.FromXDG()), nil
	case cli.KindDesktopEntryPrint:
		fmt.Print(desktop.DesktopEntryPrint())
		return 0, nil
	case cli.KindInstallDesktop:
		selfExe, err := os.Executable()
		if err != nil {
			return 0, fmt.Errorf("resolving current executable: %w", err)
		}
		path, err := desktop.Install(selfExe)
		if err != nil {
			return 0, err
		}
		fmt.Fprintf(os.Stderr, "[sandbox] Installed desktop entry: %s\n", path)
		return 0, nil
	case cli.KindUninstallDesktop:
		if err := desktop.Uninstall(); err != nil {
			return 0, err
		}
		fmt.Fprintln(os.Stderr, "[sandbox] Removed desktop integration")
		return 0, nil
	}
	// Unreachable: every CommandKind Parse can produce is handled above.
	return 0, fmt.Errorf("unhandled command: %s", cmd.Kind)
}

// serveDashboard runs the web dashboard for no-args/`gui` invocations
// (spec §7.2): listen on addr (loopback, ephemeral port by default), print
// `app-sandbox dashboard: <url>` to stdout so headless sessions can point a
// browser or SSH tunnel at it, best-effort open a local browser, then serve
// until SIGINT/SIGTERM. When openPath is non-empty, the browser is pointed at
// that dashboard path (used for fallthrough prefill) while the printed line
// still carries the URL.
//
// On signal only the HTTP server stops: run goroutines are deliberately
// never cancelled — dashboard runs outlive the HTTP side (spec §7.3; the
// RunManager has no shutdown API by design) and their containers keep
// running, so the names of still-running managed containers print for a
// later `app-sandbox stop <name>`. Tests inject their signal through the
// package-level interrupt channel.
func serveDashboard(addr string, allowRemote bool, openPath string) (int, error) {
	// Gin's default debug mode prints [GIN-debug] route lines to stdout,
	// which would pollute the dashboard's machine-readable output (the
	// `app-sandbox dashboard: <url>` line tests and scripts parse).
	gin.SetMode(gin.ReleaseMode)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return 0, err
	}
	paths := state.FromXDG()
	imageStore := imageprofile.NewStore(paths)
	engine := webserver.New(webserver.Deps{
		Paths:       paths,
		Adapter:     docker.CLIAdapter{},
		Store:       config.NewStore(paths),
		ImageStore:  imageStore,
		Version:     version,
		Commit:      commit,
		Date:        date,
		Runs:        webserver.NewRunManager(docker.CLIAdapter{}, paths, imageStore),
		AllowRemote: allowRemote,
	})
	srv := &http.Server{Handler: engine}
	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.Serve(ln) }()

	base := "http://" + ln.Addr().String() + "/"
	openURL := base
	if openPath != "" {
		openURL = "http://" + ln.Addr().String() + openPath
	}
	fmt.Printf("app-sandbox dashboard: %s\n", openURL)
	session.OpenBrowser(openURL)

	exitCh := make(chan struct{}, 1)
	stopTray, _ := startDesktopTray(openURL, func() {
		select {
		case exitCh <- struct{}{}:
		default:
		}
	})
	defer stopTray()

	sigCh := interrupt
	if sigCh == nil {
		sigCh = make(chan os.Signal, 1)
		signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
		defer signal.Stop(sigCh)
	}
	select {
	case <-sigCh:
	case <-exitCh:
	case err := <-serveErr:
		return 0, fmt.Errorf("dashboard server: %w", err)
	}

	// Stop the HTTP server only — never the run goroutines (spec §7.3).
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = srv.Shutdown(ctx)
	printStillRunning()
	return 0, nil
}

// printStillRunning prints the names of running managed containers after a
// dashboard signal (spec §7.3 process-exit semantics): nothing is stopped
// or removed, so the user can `app-sandbox stop <name>` later. Nothing
// prints when docker is unreachable or no container is running.
func printStillRunning() {
	rows, err := session.ListAll(docker.CLIAdapter{}, state.FromXDG().StateDir())
	if err != nil {
		return
	}
	var names []string
	for _, r := range rows {
		// `docker ps` status reads "Up 3 seconds" while running.
		if strings.HasPrefix(r.Status, "Up") {
			names = append(names, r.Name)
		}
	}
	if len(names) > 0 {
		fmt.Printf("still running: %s\n", strings.Join(names, " "))
	}
}

// dispatchConfig is the `config` subcommand arm of dispatch (Rust's
// Command::Config): names print one per line, show writes the redacted TOML
// verbatim, rm deletes — each with Rust's error formatting via configError.
func dispatchConfig(cmd cli.Command) (int, error) {
	store := config.NewStore(state.FromXDG())
	switch cmd.Kind {
	case cli.KindConfigList:
		names, err := store.List()
		if err != nil {
			return 0, configError(err)
		}
		for _, name := range names {
			fmt.Println(name)
		}
		return 0, nil
	case cli.KindConfigShow:
		text, err := store.Show(cmd.Name)
		if err != nil {
			return 0, configError(err)
		}
		fmt.Print(text)
		return 0, nil
	default: // cli.KindConfigRm
		if err := store.Remove(cmd.Name); err != nil {
			return 0, configError(err)
		}
		return 0, nil
	}
}

// configError rewrites the Go store's lowercase validation/not-found messages
// to the capitalized forms Rust bails with ("Config not found: ...",
// "Invalid config name: ...", ...) so CLI stderr is byte-identical. Contextual
// messages that Rust also keeps lowercase ("reading config ...",
// "parsing config ...", "shell config does not accept ...") pass through
// unchanged.
func configError(err error) error {
	msg := err.Error()
	for _, prefix := range []string{
		"config not found",
		"invalid config name",
		"invalid config target kind",
		"invalid config path",
	} {
		if strings.HasPrefix(msg, prefix) {
			return fmt.Errorf("%s%s", strings.ToUpper(msg[:1]), msg[1:])
		}
	}
	return err
}

// runSpec is the port of Rust src/main.rs::run_spec: print the diagnose
// summary first (main.rs:114-116, before ensure_image), then ensure the
// image for the validated spec and run the container to completion under
// supervision in plain CLI mode (no control channel, no URL sender).
func runSpec(spec *domain.ValidatedRunSpec) (int, error) {
	if spec.Spec.Diagnose || spec.Spec.Verbose {
		fmt.Fprintln(os.Stderr, diagnoseSummary(spec))
	}
	paths := state.FromXDG()
	imageStore := imageprofile.NewStore(paths)
	dockerHost := ""
	if spec.Spec.DockerHost != nil {
		dockerHost = *spec.Spec.DockerHost
	}
	adapter := docker.CLIAdapter{DockerHost: dockerHost}
	image, err := docker.ResolveImage(adapter, imageStore, &spec.Spec, paths.CacheDir(), nil)
	if err != nil {
		return 0, err
	}
	stateDir := paths.StateDir()
	managedName := ""
	if spec.Spec.Name != nil {
		managedName = *spec.Spec.Name
	} else {
		managedName = fmt.Sprintf("app-sandbox-%d-%d", os.Getpid(), time.Now().UnixMilli())
		spec.Spec.Name = &managedName
	}
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(sigCh)
	go func() {
		<-sigCh
		fmt.Fprintf(os.Stderr, "[sandbox] still running: %s\n", managedName)
		os.Exit(130)
	}()
	outcome, err := run.Supervised(context.Background(), run.Options{
		Adapter:     adapter,
		Spec:        spec,
		Image:       image,
		StateDir:    &stateDir,
		Control:     nil,
		URL:         nil,
		OpenBrowser: session.OpenBrowser,
		Stderr:      os.Stderr,
	})
	if err != nil {
		return 0, err
	}
	return outcome.ExitCode, nil
}

// diagnoseSummary is the port of Rust src/docker/run.rs::diagnose_summary:
// one line listing the effective spec in Rust's field order, with "-"
// standing in for absent optional fields.
func diagnoseSummary(spec *domain.ValidatedRunSpec) string {
	s := &spec.Spec
	port := "-"
	if s.Port != nil {
		port = strconv.Itoa(*s.Port)
	}
	return fmt.Sprintf(
		"[sandbox] diagnose: shell=%v network=%v share=%s share_mode=%s profile=%s resolution=%s dpi=%s shm=%s memory=%s cpus=%s pids=%d runtime=%s inner_sandbox=%s keep=%v keep_on_failure=%v audit=%v clipboard=%s audio=%s gpu=%v bind=%s port=%s app=%s args_count=%d env_keys_count=%d env_files_count=%d",
		s.ShellMode,
		true,
		optStr(s.ShareDir),
		s.ShareMode,
		optStr(s.Profile),
		s.Resolution,
		optStr(s.DPI),
		s.ShmSize,
		optStr(s.Memory),
		optStr(s.CPUs),
		s.PidsLimit,
		optStr(s.Runtime),
		s.InnerSandbox,
		s.Keep,
		s.KeepOnFailure,
		s.Audit,
		s.Clipboard,
		s.Audio,
		s.GPU,
		s.Bind,
		port,
		optStr(s.AppPath),
		len(s.AppArgs),
		len(s.EnvVars),
		len(s.EnvFiles),
	)
}

// optStr renders an optional string field like Rust's unwrap_or("-").
func optStr(p *string) string {
	if p == nil {
		return "-"
	}
	return *p
}

// printUsage prints CLI usage. Fallthrough app invocation opens the dashboard
// prefilled (no auto-run); explicit `run` remains the supervised/scriptable path.
func printUsage() {
	fmt.Fprintln(os.Stderr, "Usage: app-sandbox [options] <app> [-- <app-args...>]        (opens dashboard prefilled, no auto-run)\n"+
		"       app-sandbox run [options] <app> [-- <app-args...>]  (runs supervised directly)\n"+
		"       app-sandbox run [options] --shell                   (runs supervised directly)\n"+
		"       app-sandbox gui\n"+
		"       app-sandbox list|ps\n"+
		"       app-sandbox logs <name> [--follow] [--tail N]\n"+
		"       app-sandbox open <name>\n"+
		"       app-sandbox stop <name>\n"+
		"       app-sandbox rm <name> [--force]\n"+
		"       app-sandbox inspect <name>\n"+
		"       app-sandbox doctor\n"+
		"       app-sandbox desktop-entry --print\n"+
		"       app-sandbox install-desktop|uninstall-desktop\n"+
		"\n"+
		"Run options:\n"+
		"  --no-monitor     Disable network monitoring (default: on)\n"+
		"  --monitor-fs     Enable filesystem access tracing (default: off; reduced isolation, adds SYS_PTRACE cap)\n"+
		"  --no-monitor-fs  Disable filesystem access tracing")
}
