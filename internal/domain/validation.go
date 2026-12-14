package domain

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// regexp patterns shared by validation helpers.
var (
	sizeRe   = regexp.MustCompile(`^[0-9]+([kKmMgG]|[kKmMgG][bB])?$`)
	dpiRe    = regexp.MustCompile(`^[0-9]+$`)
	envKeyRe = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)
)

// INTERNAL_ENV_KEYS contains the list of internal environment keys.
var INTERNAL_ENV_KEYS = []string{
	"APP_BASENAME",
	"APP_ARGS_B64",
	"INNER_SANDBOX",
	"NO_NETWORK",
	"HAS_SHARE",
	"SHARE_MODE",
	"SHELL_MODE",
	"SANDBOX_RESOLUTION",
	"SANDBOX_DPI",
	"HOME",
	"XDG_RUNTIME_DIR",
	"HAS_INPUT",
	"HAS_OUTPUT",
	"SANDBOX_CLIPBOARD",
	"SANDBOX_PROFILE",
	"WORKDIR",
	"SANDBOX_HOST_APP_DIR",
}

// Validate validates the RunSpec.
func (s *RunSpec) Validate() (*ValidatedRunSpec, error) {
	// Normalize fields before validation
	s.Normalize()

	// app/shell
	if s.ShellMode {
		if s.AppPath != nil {
			return nil, errors.New("--shell cannot be combined with <app>")
		}
	} else {
		if s.AppPath == nil {
			return nil, errors.New("Missing <app> argument")
		}
		info, err := os.Stat(*s.AppPath)
		if err != nil || !info.Mode().IsRegular() {
			return nil, fmt.Errorf("App not found or not a regular file: %s", *s.AppPath)
		}
	}

	// inner sandbox
	if s.InnerSandbox != "none" && s.InnerSandbox != "nono" {
		return nil, fmt.Errorf("Invalid --inner-sandbox value: %s (expected none|nono)", s.InnerSandbox)
	}

	// share
	if s.ShareDir != nil {
		info, err := os.Stat(*s.ShareDir)
		if err != nil || !info.IsDir() {
			return nil, fmt.Errorf("--share directory not found: %s", *s.ShareDir)
		}
	}
	if s.ShareMode != "rw" && s.ShareMode != "ro" {
		return nil, fmt.Errorf("Invalid share mode: %s", s.ShareMode)
	}

	// profile
	if s.Profile != nil {
		isPath := strings.HasPrefix(*s.Profile, "/") || strings.HasPrefix(*s.Profile, ".") || strings.Contains(*s.Profile, "/")
		if !isPath && !isValidProfileName(*s.Profile) {
			return nil, fmt.Errorf("Invalid --profile name: %s", *s.Profile)
		}
	}

	// Validate image name if set
	if s.Image != nil {
		if !isValidName(*s.Image) {
			return nil, fmt.Errorf("invalid image name: %s", *s.Image)
		}
	}

	// Validate docker host if set
	if s.DockerHost != nil {
		dh := strings.TrimSpace(*s.DockerHost)
		if dh == "" {
			return nil, errors.New("docker host must not be empty")
		}
		if !strings.HasPrefix(dh, "unix://") && !strings.HasPrefix(dh, "tcp://") && !strings.HasPrefix(dh, "ssh://") && !strings.HasPrefix(dh, "npipe://") && !strings.HasPrefix(dh, "/") {
			return nil, fmt.Errorf("invalid docker host: %s (expected unix://..., tcp://..., ssh://..., npipe://..., or absolute socket path)", dh)
		}
	}

	// port
	if s.Port != nil && (*s.Port < 1 || *s.Port > 65535) {
		return nil, fmt.Errorf("--port out of range: %d", *s.Port)
	}

	// bind
	if s.Bind == "" {
		return nil, errors.New("--bind requires a non-empty address")
	}
	if !isValidBind(s.Bind) {
		return nil, fmt.Errorf("Invalid --bind address: %s", s.Bind)
	}

	// name
	if s.Name != nil && !isValidName(*s.Name) {
		return nil, fmt.Errorf("Invalid --name: %s", *s.Name)
	}

	if err := validateResolution(s.Resolution); err != nil {
		return nil, err
	}

	if s.DPI != nil {
		if !dpiRe.MatchString(*s.DPI) {
			return nil, errors.New("--dpi must be numeric")
		}
		dpi, err := strconv.ParseUint(*s.DPI, 10, 32)
		if err != nil {
			return nil, errors.New("--dpi must be numeric")
		}
		if dpi < 72 || dpi > 480 {
			return nil, fmt.Errorf("--dpi out of range: %d", dpi)
		}
	}

	if err := validateSizeArg(s.ShmSize); err != nil {
		return nil, err
	}
	if err := validateSizeArg(s.TmpSize); err != nil {
		return nil, err
	}
	if s.Memory != nil {
		if err := validateSizeArg(*s.Memory); err != nil {
			return nil, err
		}
	}
	if s.CPUs != nil && !isValidCPUs(*s.CPUs) {
		return nil, fmt.Errorf("Invalid --cpus: %s", *s.CPUs)
	}

	// 0 would drop the guardrail (docker's default is unlimited) and a
	// negative value could never reach docker either — runargs.go only
	// emits --pids-limit when > 0, so both must be rejected here.
	if s.PidsLimit <= 0 {
		return nil, fmt.Errorf("Invalid --pids-limit: %d", s.PidsLimit)
	}

	if s.Workdir != nil && !strings.HasPrefix(*s.Workdir, "/") {
		return nil, fmt.Errorf("--workdir must be absolute: %s", *s.Workdir)
	}

	for _, ev := range s.EnvVars {
		if err := validateEnvPair(ev); err != nil {
			return nil, err
		}
	}
	for _, ef := range s.EnvFiles {
		info, err := os.Stat(ef)
		if err != nil || !info.Mode().IsRegular() {
			return nil, fmt.Errorf("--env-file not found: %s", ef)
		}
	}

	if s.Clipboard != "on" && s.Clipboard != "off" {
		return nil, fmt.Errorf("Invalid --clipboard: %s", s.Clipboard)
	}
	if s.Audio != "none" && s.Audio != "pulse" && s.Audio != "pipewire" {
		return nil, fmt.Errorf("Invalid --audio: %s", s.Audio)
	}

	// inputs - check existence and duplicate basenames
	if len(s.Inputs) > 0 {
		seen := make(map[string]bool)
		for _, ip := range s.Inputs {
			if _, err := os.Stat(ip); err != nil {
				return nil, fmt.Errorf("--input not found: %s", ip)
			}
			base := filepath.Base(ip)
			if seen[base] {
				return nil, fmt.Errorf("Duplicate --input basename: %s", base)
			}
			seen[base] = true
		}
	}

	// output
	if s.Output != nil {
		if info, err := os.Stat(*s.Output); err == nil && !info.IsDir() {
			return nil, fmt.Errorf("--output exists but is not a directory: %s", *s.Output)
		}
	}

	return &ValidatedRunSpec{Spec: *s}, nil
}

// validateResolution validates the resolution string.
func validateResolution(res string) error {
	parts := strings.Split(res, "x")
	if len(parts) != 3 {
		return fmt.Errorf("Invalid --resolution: %s (expected WxHxD, depth 8|16|24|32)", res)
	}
	invalid := fmt.Errorf("Invalid --resolution: %s (expected WxHxD, depth 8|16|24|32)", res)
	w, ok := parseU32(parts[0])
	if !ok {
		return invalid
	}
	h, ok := parseU32(parts[1])
	if !ok {
		return invalid
	}
	d, ok := parseU32(parts[2])
	if !ok {
		return invalid
	}
	if d != 8 && d != 16 && d != 24 && d != 32 {
		return invalid
	}
	if w < 640 || w > 7680 {
		return fmt.Errorf("--resolution width out of range: %d", w)
	}
	if h < 480 || h > 4320 {
		return fmt.Errorf("--resolution height out of range: %d", h)
	}
	return nil
}

// parseU32 mirrors Rust's u32::from_str: optional leading '+', ASCII digits
// only, value must fit in 32 bits. Returns false on any parse failure so the
// caller can emit the same error Rust does.
func parseU32(s string) (uint32, bool) {
	if strings.HasPrefix(s, "+") {
		s = s[1:]
	}
	if s == "" {
		return 0, false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	n, err := strconv.ParseUint(s, 10, 32)
	if err != nil {
		return 0, false
	}
	return uint32(n), true
}

// validateSizeArg validates the size argument.
func validateSizeArg(v string) error {
	if v == "" {
		return errors.New("Invalid size value: ")
	}
	if !sizeRe.MatchString(v) {
		return fmt.Errorf("Invalid size value: %s", v)
	}
	return nil
}

// validateEnvPair validates the environment variable pair.
func validateEnvPair(v string) error {
	parts := strings.SplitN(v, "=", 2)
	if len(parts) != 2 {
		return errors.New("Invalid --env (expected KEY=VAL)")
	}
	k := parts[0]
	if k == "" {
		return errors.New("Invalid --env (expected KEY=VAL)")
	}
	if !envKeyRe.MatchString(k) {
		return errors.New("Invalid --env key (expected KEY=VAL)")
	}
	for _, internalKey := range INTERNAL_ENV_KEYS {
		if k == internalKey {
			return fmt.Errorf("Refusing to override internal env var: %s", k)
		}
	}
	return nil
}

// isASCIILetter reports whether c is an ASCII letter (a-z or A-Z).
func isASCIILetter(c rune) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

// isASCIIDigit reports whether c is an ASCII digit (0-9).
func isASCIIDigit(c rune) bool {
	return c >= '0' && c <= '9'
}

// isASCIIAlnum reports whether c is an ASCII letter or digit.
func isASCIIAlnum(c rune) bool {
	return isASCIILetter(c) || isASCIIDigit(c)
}

// isValidBind checks if the bind address is valid.
func isValidBind(v string) bool {
	if v == "" {
		return false
	}
	for _, c := range v {
		if !isASCIIAlnum(c) && c != '.' && c != ':' && c != '_' && c != '-' {
			return false
		}
	}
	return true
}

// IsValidName reports whether v is a valid container/config/profile-like name.
func IsValidName(v string) bool { return isValidName(v) }

// isValidName checks if the name is valid.
func isValidName(v string) bool {
	if v == "" {
		return false
	}
	if !isASCIIAlnum(rune(v[0])) {
		return false
	}
	for _, c := range v[1:] {
		if !isASCIIAlnum(c) && c != '_' && c != '.' && c != '-' {
			return false
		}
	}
	return true
}

// isValidProfileName checks if the profile name is valid.
func isValidProfileName(v string) bool {
	if v == "" {
		return false
	}
	if !isASCIIAlnum(rune(v[0])) {
		return false
	}
	for _, c := range v[1:] {
		if !isASCIIAlnum(c) && c != '_' && c != '.' && c != '-' {
			return false
		}
	}
	return true
}

// isValidCPUs checks if the CPUs string is valid.
func isValidCPUs(v string) bool {
	if v == "" {
		return false
	}
	dot := false
	digit := false
	for _, c := range v {
		if c == '.' {
			if dot {
				return false
			}
			dot = true
		} else if isASCIIDigit(c) {
			digit = true
		} else {
			return false
		}
	}
	return digit
}
