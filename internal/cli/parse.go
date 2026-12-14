// Package cli implements argument parsing for the app-sandbox command line.
// It is a faithful port of the Rust src/cli/mod.rs parser: parse dispatches
// on the first positional token and falls through to run-mode parsing for
// anything that is not a reserved subcommand.
package cli

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"app-sandbox/internal/domain"
)

// CommandKind identifies which subcommand a Parse result represents.
type CommandKind int

// The set of commands Parse can produce.
const (
	KindRun CommandKind = iota
	KindLaunch
	KindConfigList
	KindConfigShow
	KindConfigRm
	KindList
	KindLogs
	KindOpen
	KindStop
	KindRm
	KindInspect
	KindDoctor
	KindDesktopEntryPrint
	KindInstallDesktop
	KindUninstallDesktop
	KindGui
)

// kindNames maps each CommandKind to its debug name.
var kindNames = map[CommandKind]string{
	KindRun:               "Run",
	KindLaunch:            "Launch",
	KindConfigList:        "ConfigList",
	KindConfigShow:        "ConfigShow",
	KindConfigRm:          "ConfigRm",
	KindList:              "List",
	KindLogs:              "Logs",
	KindOpen:              "Open",
	KindStop:              "Stop",
	KindRm:                "Rm",
	KindInspect:           "Inspect",
	KindDoctor:            "Doctor",
	KindDesktopEntryPrint: "DesktopEntryPrint",
	KindInstallDesktop:    "InstallDesktop",
	KindUninstallDesktop:  "UninstallDesktop",
	KindGui:               "Gui",
}

// String returns the debug name of the command kind.
func (k CommandKind) String() string {
	if name, ok := kindNames[k]; ok {
		return name
	}
	return fmt.Sprintf("CommandKind(%d)", int(k))
}

// Command is the parsed representation of a CLI invocation. Spec is only
// meaningful for KindRun; Name for KindLaunch/KindConfigShow/KindConfigRm/
// KindLogs/KindOpen/KindStop/KindRm/KindInspect; AppArgs for KindLaunch;
// Follow/Tail for KindLogs; Force for KindRm. ExplicitRun is true only for
// an explicit "run" subcommand and false for fallthrough app invocation.
type Command struct {
	Kind        CommandKind
	Spec        domain.RunSpec
	Name        string
	AppArgs     []string
	Follow      bool
	Tail        int
	Force       bool
	ExplicitRun bool
}

// Parse parses the CLI arguments (excluding argv[0]). An empty argument list
// yields KindGui; the first token dispatches a reserved subcommand, and any
// other token falls through to run-mode parsing so that app paths like
// ./list keep working. --help/-h/--version inside parse surface as the
// sentinel errors "help requested"/"version requested", which main handles
// before calling Parse.
func Parse(args []string) (Command, error) {
	if len(args) == 0 {
		return Command{Kind: KindGui}, nil
	}
	rest := args
	switch rest[0] {
	case "run":
		return parseRun(rest[1:], true)
	case "launch":
		return parseLaunch(rest[1:])
	case "config":
		return parseConfig(rest[1:])
	case "list", "ps":
		return Command{Kind: KindList}, nil
	case "logs":
		return parseLogs(rest[1:])
	case "open":
		return parseOpen(rest[1:])
	case "stop":
		return parseStop(rest[1:])
	case "rm":
		return parseRm(rest[1:])
	case "inspect":
		return parseInspect(rest[1:])
	case "doctor":
		return Command{Kind: KindDoctor}, nil
	case "desktop-entry":
		return parseDesktopEntry(rest[1:])
	case "install-desktop":
		return Command{Kind: KindInstallDesktop}, nil
	case "uninstall-desktop":
		return Command{Kind: KindUninstallDesktop}, nil
	case "gui":
		return Command{Kind: KindGui}, nil
	default:
		return parseRun(rest, false)
	}
}

func parseLaunch(args []string) (Command, error) {
	if len(args) == 0 {
		return Command{}, errors.New("launch requires <config-name>")
	}
	name := args[0]
	appArgs := []string{}
	if len(args) > 1 {
		if args[1] == "--" {
			appArgs = append(appArgs, args[2:]...)
		} else {
			// v1: no run-flag overrides
			return Command{}, errors.New("launch accepts only <config-name> and optional -- <app-args...>")
		}
	}
	return Command{Kind: KindLaunch, Name: name, AppArgs: appArgs}, nil
}

func parseConfig(args []string) (Command, error) {
	if len(args) == 0 {
		return Command{}, errors.New("config requires a subcommand")
	}
	switch args[0] {
	case "list":
		return Command{Kind: KindConfigList}, nil
	case "show":
		if len(args) < 2 {
			return Command{}, errors.New("config show requires <name>")
		}
		return Command{Kind: KindConfigShow, Name: args[1]}, nil
	case "rm":
		if len(args) < 2 {
			return Command{}, errors.New("config rm requires <name>")
		}
		return Command{Kind: KindConfigRm, Name: args[1]}, nil
	default:
		return Command{}, fmt.Errorf("unknown config subcommand: %s", args[0])
	}
}

func parseLogs(args []string) (Command, error) {
	var name string
	nameSet := false
	follow := false
	tail := 200
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--follow" || a == "-f":
			follow = true
		case a == "--tail":
			i++
			if i >= len(args) {
				return Command{}, errors.New("--tail requires N")
			}
			n, err := parseRustU32(args[i])
			if err != nil {
				return Command{}, err
			}
			tail = n
		case strings.HasPrefix(a, "-"):
			return Command{}, fmt.Errorf("Unknown logs option: %s", a)
		default:
			if nameSet {
				return Command{}, fmt.Errorf("Unexpected logs argument: %s", a)
			}
			name = a
			nameSet = true
		}
	}
	if !nameSet {
		return Command{}, errors.New("logs requires <name>")
	}
	return Command{Kind: KindLogs, Name: name, Follow: follow, Tail: tail}, nil
}

func parseOpen(args []string) (Command, error) {
	if len(args) == 0 {
		return Command{}, errors.New("open requires <name>")
	}
	return Command{Kind: KindOpen, Name: args[0]}, nil
}

func parseStop(args []string) (Command, error) {
	if len(args) == 0 {
		return Command{}, errors.New("stop requires <name>")
	}
	return Command{Kind: KindStop, Name: args[0]}, nil
}

func parseRm(args []string) (Command, error) {
	force := false
	var name string
	nameSet := false
	for _, a := range args {
		switch a {
		case "--force", "-f":
			force = true
		default:
			name = a
			nameSet = true
		}
	}
	if !nameSet {
		return Command{}, errors.New("rm requires <name>")
	}
	return Command{Kind: KindRm, Name: name, Force: force}, nil
}

func parseInspect(args []string) (Command, error) {
	if len(args) == 0 {
		return Command{}, errors.New("inspect requires <name>")
	}
	return Command{Kind: KindInspect, Name: args[0]}, nil
}

func parseDesktopEntry(args []string) (Command, error) {
	if len(args) > 0 && args[0] == "--print" {
		return Command{Kind: KindDesktopEntryPrint}, nil
	}
	return Command{}, errors.New("desktop-entry requires --print")
}

func parseRun(args []string, explicit bool) (Command, error) {
	spec := domain.DefaultRunSpec()
	var sawShareMode string
	shareModeSeen := false
	shareModeExplicit := false
loop:
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--help" || a == "-h":
			// main handles --help at top-level; reaching here is an error.
			return Command{}, errors.New("help requested")
		case a == "--version":
			return Command{}, errors.New("version requested")
		case a == "--no-monitor":
			spec.Monitor = domain.BoolPtr(false)
			spec.Explicit.Monitor = true
		case a == "--monitor-fs":
			spec.MonitorFS = domain.BoolPtr(true)
			spec.Explicit.MonitorFS = true
		case a == "--no-monitor-fs":
			spec.MonitorFS = domain.BoolPtr(false)
			spec.Explicit.MonitorFS = true
		case a == "--shell":
			spec.ShellMode = true
			spec.Explicit.ShellMode = true
		case a == "--share":
			i++
			if i >= len(args) {
				return Command{}, errors.New("--share requires a directory")
			}
			dir, mode, explicit, err := parseShareArg(args[i])
			if err != nil {
				return Command{}, err
			}
			if shareModeSeen && shareModeExplicit && explicit && sawShareMode != mode {
				return Command{}, fmt.Errorf("Conflicting share modes: already set to %s, requested %s", sawShareMode, mode)
			}
			if explicit || !shareModeExplicit {
				spec.ShareMode = mode
				shareModeExplicit = explicit
			}
			spec.ShareDir = &dir
			shareModeSeen = true
			sawShareMode = spec.ShareMode
		case a == "--share-ro":
			i++
			if i >= len(args) {
				return Command{}, errors.New("--share-ro requires a directory")
			}
			dir := args[i]
			if dir == "" {
				return Command{}, errors.New("--share-ro requires a non-empty directory path")
			}
			if shareModeSeen && shareModeExplicit && sawShareMode != "ro" {
				return Command{}, fmt.Errorf("Conflicting share modes: already set to %s, requested ro", sawShareMode)
			}
			spec.ShareDir = &dir
			spec.ShareMode = "ro"
			shareModeExplicit = true
			shareModeSeen = true
			sawShareMode = "ro"
		case a == "--input":
			i++
			if i >= len(args) {
				return Command{}, errors.New("--input requires a path")
			}
			spec.Inputs = append(spec.Inputs, args[i])
		case a == "--output":
			i++
			if i >= len(args) {
				return Command{}, errors.New("--output requires a directory")
			}
			v := args[i]
			spec.Output = &v
		case a == "--profile":
			i++
			if i >= len(args) {
				return Command{}, errors.New("--profile requires a name or path")
			}
			v := args[i]
			spec.Profile = &v
		case a == "--resolution":
			i++
			if i >= len(args) {
				return Command{}, errors.New("--resolution requires WxHxD")
			}
			spec.Resolution = args[i]
		case a == "--dpi":
			i++
			if i >= len(args) {
				return Command{}, errors.New("--dpi requires a number")
			}
			v := args[i]
			spec.DPI = &v
		case a == "--shm-size":
			i++
			if i >= len(args) {
				return Command{}, errors.New("--shm-size requires a size")
			}
			spec.ShmSize = args[i]
			spec.Explicit.ShmSize = true
		case a == "--memory":
			i++
			if i >= len(args) {
				return Command{}, errors.New("--memory requires a size")
			}
			v := args[i]
			spec.Memory = &v
			spec.Explicit.Memory = true
		case a == "--cpus":
			i++
			if i >= len(args) {
				return Command{}, errors.New("--cpus requires a number")
			}
			v := args[i]
			spec.CPUs = &v
		case a == "--pids-limit":
			i++
			if i >= len(args) {
				return Command{}, errors.New("--pids-limit requires a number")
			}
			n, err := parseRustU32(args[i])
			if err != nil {
				return Command{}, err
			}
			spec.PidsLimit = n
			spec.Explicit.PidsLimit = true
		case a == "--env":
			i++
			if i >= len(args) {
				return Command{}, errors.New("--env requires KEY=VAL")
			}
			spec.EnvVars = append(spec.EnvVars, args[i])
		case a == "--env-file":
			i++
			if i >= len(args) {
				return Command{}, errors.New("--env-file requires a path")
			}
			spec.EnvFiles = append(spec.EnvFiles, args[i])
		case a == "--workdir":
			i++
			if i >= len(args) {
				return Command{}, errors.New("--workdir requires a path")
			}
			v := args[i]
			spec.Workdir = &v
		case a == "--runtime":
			i++
			if i >= len(args) {
				return Command{}, errors.New("--runtime requires a name")
			}
			v := args[i]
			spec.Runtime = &v
		case a == "--docker-host":
			i++
			if i >= len(args) {
				return Command{}, errors.New("--docker-host requires a value")
			}
			v := args[i]
			spec.DockerHost = &v
		case a == "--inner-sandbox":
			i++
			if i >= len(args) {
				return Command{}, errors.New("--inner-sandbox requires none|nono")
			}
			spec.InnerSandbox = args[i]
		case a == "--preset":
			i++
			if i >= len(args) {
				return Command{}, errors.New("--preset requires inspect|shell|trusted")
			}
			v := args[i]
			spec.Preset = &v
		case a == "--keep":
			spec.Keep = true
			spec.Explicit.Keep = true
		case a == "--keep-on-failure":
			spec.KeepOnFailure = true
			spec.Explicit.KeepOnFailure = true
		case a == "--audit":
			spec.Audit = true
			spec.Explicit.Audit = true
		case a == "--audit-report":
			i++
			if i >= len(args) {
				return Command{}, errors.New("--audit-report requires a path")
			}
			v := args[i]
			spec.AuditReport = &v
			spec.Audit = true
			spec.Explicit.Audit = true
		case a == "--clipboard":
			i++
			if i >= len(args) {
				return Command{}, errors.New("--clipboard requires on|off")
			}
			spec.Clipboard = args[i]
		case a == "--audio":
			i++
			if i >= len(args) {
				return Command{}, errors.New("--audio requires none|pulse|pipewire")
			}
			spec.Audio = args[i]
		case a == "--gpu":
			spec.GPU = true
		case a == "--verbose":
			spec.Verbose = true
		case a == "--diagnose":
			spec.Diagnose = true
		case a == "--port":
			i++
			if i >= len(args) {
				return Command{}, errors.New("--port requires a number")
			}
			n, err := parseRustU32(args[i])
			if err != nil {
				return Command{}, err
			}
			v := n
			spec.Port = &v
		case a == "--bind":
			i++
			if i >= len(args) {
				return Command{}, errors.New("--bind requires an address")
			}
			spec.Bind = args[i]
		case a == "--name":
			i++
			if i >= len(args) {
				return Command{}, errors.New("--name requires a value")
			}
			v := args[i]
			spec.Name = &v
		case a == "--image":
			i++
			if i >= len(args) {
				return Command{}, errors.New("--image requires a profile name")
			}
			v := strings.TrimSpace(args[i])
			if v == "" {
				return Command{}, errors.New("--image requires a non-empty profile name")
			}
			spec.Image = &v
		case a == "--build":
			spec.Build = true
		case a == "--":
			spec.AppArgs = append([]string{}, args[i+1:]...)
			break loop
		case strings.HasPrefix(a, "-"):
			return Command{}, fmt.Errorf("Unknown option: %s", a)
		default:
			if spec.AppPath == nil {
				v := a
				spec.AppPath = &v
			} else {
				return Command{}, fmt.Errorf("Unexpected argument: %s", a)
			}
		}
	}
	return Command{Kind: KindRun, Spec: spec, ExplicitRun: explicit}, nil
}

// parseShareArg splits a --share value into directory, mode, and whether the
// mode was explicit. Only a trailing ":ro"/":rw" is a mode; a colon inside
// the path is part of the directory.
func parseShareArg(raw string) (dir, mode string, explicit bool, err error) {
	if strings.HasSuffix(raw, ":ro") {
		dir = strings.TrimSuffix(raw, ":ro")
		if dir == "" {
			return "", "", false, errors.New("--share requires a non-empty directory path")
		}
		return dir, "ro", true, nil
	}
	if strings.HasSuffix(raw, ":rw") {
		dir = strings.TrimSuffix(raw, ":rw")
		if dir == "" {
			return "", "", false, errors.New("--share requires a non-empty directory path")
		}
		return dir, "rw", true, nil
	}
	if raw == "" {
		return "", "", false, errors.New("--share requires a non-empty directory path")
	}
	return raw, "rw", false, nil
}

// parseRustU32 mirrors Rust's u32::from_str: optional leading '+', ASCII
// digits only, value must fit in 32 bits, with Rust's exact error messages.
func parseRustU32(s string) (int, error) {
	if strings.HasPrefix(s, "+") {
		s = s[1:]
	}
	if s == "" {
		return 0, errors.New("cannot parse integer from empty string")
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, errors.New("invalid digit found in string")
		}
	}
	n, err := strconv.ParseUint(s, 10, 32)
	if err != nil {
		return 0, errors.New("number too large to fit in target type")
	}
	return int(n), nil
}
