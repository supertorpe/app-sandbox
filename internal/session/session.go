// Package session ports the Rust session module: listing managed containers,
// streaming logs, noVNC URL resolution, stop/rm, redacted inspect output and
// best-effort browser opening.
package session

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"app-sandbox/internal/docker"
	"app-sandbox/internal/state"
)

// SessionRow is one managed container as printed by `app-sandbox list`.
type SessionRow struct {
	Name    string
	Status  string
	App     string
	Profile string
	Created string
	URL     string
}

// psFormat is Rust's docker ps --format template (literal tabs, splitn(5)).
const psFormat = "{{.Names}}\t{{.Status}}\t{{.Label \"app-sandbox.app\"}}\t{{.Label \"app-sandbox.profile\"}}\t{{.Label \"app-sandbox.created\"}}"

// ensureDocker mirrors Rust's ensure_docker: docker version must succeed.
func ensureDocker(a docker.Adapter) error {
	return a.Version()
}

func validateContainerName(name string) error {
	if name == "" {
		return errors.New("invalid container name")
	}
	for i, r := range name {
		isAlnum := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
		if i == 0 {
			if !isAlnum {
				return fmt.Errorf("invalid container name %q", name)
			}
			continue
		}
		if !isAlnum && r != '_' && r != '.' && r != '-' {
			return fmt.Errorf("invalid container name %q", name)
		}
	}
	return nil
}

// List returns one SessionRow per managed container (docker ps -a filtered on
// app-sandbox.managed=1). Missing or empty labels become "-"; the URL resolves
// state file → docker label → "-". When stateDir is empty, the XDG default is used.
func List(a docker.Adapter, stateDir string) ([]SessionRow, error) {
	return listWithAdapter(a, a, stateDir)
}

// ListAll returns managed containers from the default daemon and from any
// other docker daemons recorded in container state files. The default daemon
// remains authoritative (its errors are returned); extra daemons are best-
// effort so a stale/unreachable socket does not hide local sessions.
func ListAll(defaultAdapter docker.Adapter, stateDir string) ([]SessionRow, error) {
	if stateDir == "" {
		stateDir = state.FromXDG().StateDir()
	}
	// The default daemon is queried through the injected adapter so tests and
	// non-CLI adapters keep working.
	rows, err := listWithAdapter(defaultAdapter, defaultAdapter, stateDir)
	if err != nil {
		return nil, err
	}
	if !canProbeRealDockerHosts(defaultAdapter) {
		return rows, nil
	}
	seen := make(map[string]struct{}, len(rows))
	for _, r := range rows {
		seen[r.Name] = struct{}{}
	}
	for _, host := range discoverStateDockerHosts(stateDir) {
		extra := docker.CLIAdapter{DockerHost: host}
		if err := ensureDocker(extra); err != nil {
			continue
		}
		more, err := listWithAdapter(extra, extra, stateDir)
		if err != nil {
			continue
		}
		for _, r := range more {
			if _, ok := seen[r.Name]; ok {
				continue
			}
			seen[r.Name] = struct{}{}
			rows = append(rows, r)
		}
	}
	return rows, nil
}

func listWithAdapter(a docker.Adapter, urlAdapter docker.Adapter, stateDir string) ([]SessionRow, error) {
	if err := ensureDocker(a); err != nil {
		return nil, err
	}
	if stateDir == "" {
		stateDir = state.FromXDG().StateDir()
	}
	out, err := a.PsManaged(psFormat)
	if err != nil {
		return nil, err
	}
	var rows []SessionRow
	for _, raw := range strings.Split(out, "\n") {
		line := strings.TrimSuffix(raw, "\r") // Rust's lines() strips \r
		if strings.TrimSpace(line) == "" {
			continue
		}
		parts := strings.SplitN(line, "\t", 5)
		// Missing or empty label fields print "-"; the name stays as-is.
		field := func(i int) string {
			if i >= len(parts) || parts[i] == "" {
				return "-"
			}
			return parts[i]
		}
		name := ""
		if len(parts) > 0 {
			name = parts[0]
		}
		rows = append(rows, SessionRow{
			Name:    name,
			Status:  field(1),
			App:     field(2),
			Profile: field(3),
			Created: field(4),
			URL:     readContainerURL(urlAdapter, name, stateDir),
		})
	}
	return rows, nil
}

func canProbeRealDockerHosts(defaultAdapter docker.Adapter) bool {
	switch defaultAdapter.(type) {
	case docker.CLIAdapter, *docker.CLIAdapter:
		return true
	default:
		return false
	}
}

func discoverStateDockerHosts(stateDir string) []string {
	if stateDir == "" {
		stateDir = state.FromXDG().StateDir()
	}
	seen := map[string]struct{}{}
	var hosts []string
	add := func(host string) {
		host = strings.TrimSpace(host)
		if host == "" {
			return
		}
		if _, ok := seen[host]; ok {
			return
		}
		seen[host] = struct{}{}
		hosts = append(hosts, host)
	}

	entries, err := os.ReadDir(filepath.Join(stateDir, "containers"))
	if err == nil {
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".state") {
				continue
			}
			name := strings.TrimSuffix(e.Name(), ".state")
			add(ReadContainerDockerHost(stateDir, name))
		}
	}
	// Runs may record a docker host even when the container state file predates
	// DockerHost persistence (or was written by an older binary).
	runEntries, err := os.ReadDir(filepath.Join(stateDir, "runs"))
	if err == nil {
		for _, e := range runEntries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
				continue
			}
			b, err := os.ReadFile(filepath.Join(stateDir, "runs", e.Name()))
			if err != nil {
				continue
			}
			var idx struct {
				DockerHost string `json:"docker_host"`
			}
			if err := json.Unmarshal(b, &idx); err != nil {
				continue
			}
			add(idx.DockerHost)
		}
	}
	// Common local kata socket: best-effort so existing kata sessions show up
	// even when launched before docker_host was persisted.
	// (Caller may still gate probing; this only reports candidate hosts.)
	for _, sock := range []string{"/run/docker-kata.sock", "/var/run/docker-kata.sock"} {
		if _, err := os.Stat(sock); err == nil {
			add("unix://" + sock)
			break // same daemon is often reachable via both paths
		}
	}
	sort.Strings(hosts)
	return hosts
}

// ReadContainerState reads the legacy flat KEY=VALUE state file written for a
// managed container. Missing files or keys return empty strings.
func ReadContainerState(stateDir, name string) (url, dockerHost string) {
	if stateDir == "" {
		stateDir = state.FromXDG().StateDir()
	}
	stateFile := filepath.Join(stateDir, "containers", name+".state")
	content, err := os.ReadFile(stateFile)
	if err != nil {
		return "", ""
	}
	for _, raw := range strings.Split(string(content), "\n") {
		line := strings.TrimSuffix(raw, "\r")
		switch {
		case strings.HasPrefix(line, "URL="):
			if url == "" {
				url = strings.TrimSpace(strings.TrimPrefix(line, "URL="))
			}
		case strings.HasPrefix(line, "DOCKER_HOST="):
			if dockerHost == "" {
				dockerHost = strings.TrimSpace(strings.TrimPrefix(line, "DOCKER_HOST="))
			}
		}
	}
	return url, dockerHost
}

// ReadContainerDockerHost returns the docker daemon recorded for a managed
// container, or "" when the container belongs to the default daemon / no
// state file exists.
func ReadContainerDockerHost(stateDir, name string) string {
	_, host := ReadContainerState(stateDir, name)
	return host
}

// AdapterForContainer resolves the docker adapter that owns a managed
// container. Containers launched against a non-default daemon record their
// DOCKER_HOST in the state file; everything else uses the default adapter.
// For legacy state files without DOCKER_HOST, it probes known daemons so
// sessions launched before host persistence still route correctly.
func AdapterForContainer(defaultAdapter docker.Adapter, stateDir, name string) docker.Adapter {
	host := ReadContainerDockerHost(stateDir, name)
	if strings.TrimSpace(host) != "" {
		return docker.CLIAdapter{DockerHost: host}
	}
	if stateDir == "" {
		stateDir = state.FromXDG().StateDir()
	}
	if !canProbeRealDockerHosts(defaultAdapter) {
		return defaultAdapter
	}
	// Fast path: default daemon knows this container.
	if _, err := defaultAdapter.Inspect(name); err == nil {
		return defaultAdapter
	}
	for _, h := range discoverStateDockerHosts(stateDir) {
		a := docker.CLIAdapter{DockerHost: h}
		if _, err := a.Inspect(name); err == nil {
			// Best-effort: remember the daemon so future actions avoid probing.
			_ = writeContainerStateDockerHost(stateDir, name, h)
			return a
		}
	}
	return defaultAdapter
}

func writeContainerStateDockerHost(stateDir, name, dockerHost string) error {
	if stateDir == "" {
		stateDir = state.FromXDG().StateDir()
	}
	stateFile := filepath.Join(stateDir, "containers", name+".state")
	content, err := os.ReadFile(stateFile)
	if err != nil {
		return err
	}
	if strings.Contains(string(content), "DOCKER_HOST=") {
		return nil
	}
	f, err := os.OpenFile(stateFile, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = fmt.Fprintf(f, "DOCKER_HOST=%s\n", strings.TrimSpace(dockerHost))
	return err
}

// readContainerURL resolves a container's noVNC URL: the URL= line of
// state/containers/<name>.state, else the app-sandbox.url docker label, else
// "-".
func readContainerURL(a docker.Adapter, name, stateDir string) string {
	url, _ := ReadContainerState(stateDir, name)
	if url != "" {
		return url
	}
	if out, err := a.Inspect(name); err == nil {
		if label := inspectURLLabel(out); label != "" && label != "<no value>" {
			return label
		}
	}
	return "-"
}

// inspectURLLabel pulls Config.Labels["app-sandbox.url"] out of a
// `docker inspect` JSON document (missing key → "").
func inspectURLLabel(out string) string {
	var arr []struct {
		Config struct {
			Labels map[string]string `json:"Labels"`
		} `json:"Config"`
	}
	if err := json.Unmarshal([]byte(out), &arr); err != nil || len(arr) == 0 {
		return ""
	}
	return arr[0].Config.Labels["app-sandbox.url"]
}

// Logs streams `docker logs --tail <tail> [-f] <name>` into w (the CLI passes
// os.Stdout).
func Logs(a docker.Adapter, name string, tail int, follow bool, w io.Writer) error {
	if err := validateContainerName(name); err != nil {
		return err
	}
	if err := ensureDocker(a); err != nil {
		return err
	}
	return a.LogsStream(context.Background(), name, tail, follow, w)
}

// OpenURL resolves the container's 6080 mapping into a noVNC URL. Connect
// hosts 0.0.0.0 / :: / [::] / empty map to 127.0.0.1. It never opens a
// browser — callers (CLI, dashboard) do that themselves.
func OpenURL(a docker.Adapter, name string) (string, error) {
	if err := validateContainerName(name); err != nil {
		return "", err
	}
	if err := ensureDocker(a); err != nil {
		return "", err
	}
	out, err := a.Port(name, 6080)
	if err != nil {
		return "", fmt.Errorf("docker port: %w", err)
	}
	mapping := ""
	if lines := strings.Split(out, "\n"); len(lines) > 0 {
		mapping = strings.TrimSpace(lines[0])
	}
	// Port is after the last colon; host is everything before it.
	port := mapping
	if i := strings.LastIndex(port, ":"); i >= 0 {
		port = port[i+1:]
	}
	if port = strings.TrimSpace(port); port == "" || !isAllDigits(port) {
		return "", fmt.Errorf("Could not resolve noVNC port for %s (is it running?)", name)
	}
	host := ""
	if i := strings.LastIndex(mapping, ":"); i >= 0 {
		host = mapping[:i]
	}
	switch host {
	case "0.0.0.0", "::", "[::]", "":
		host = "127.0.0.1"
	}
	return fmt.Sprintf("http://%s:%s/vnc.html?autoconnect=true&resize=remote&path=websockify", host, port), nil
}

// isAllDigits reports whether s is non-empty and all ASCII digits.
func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// Stop stops a container (Rust: docker stop, spawn failure only).
func Stop(a docker.Adapter, name string) error {
	if err := validateContainerName(name); err != nil {
		return err
	}
	if err := ensureDocker(a); err != nil {
		return err
	}
	return a.Stop(name)
}

// Rm removes a container, optionally forced, and best-effort unlinks the
// container's state file under <stateDir>/containers/<name>.state so files
// do not accumulate and a reused --name never shows a stale URL. The unlink
// runs only after docker rm succeeded (the container is really gone) and a
// missing file is not an error; stateDir "" skips the cleanup.
func Rm(a docker.Adapter, name string, force bool, stateDir string) error {
	if err := validateContainerName(name); err != nil {
		return err
	}
	if err := ensureDocker(a); err != nil {
		return err
	}
	if err := a.Rm(name, force); err != nil {
		return err
	}
	if stateDir != "" {
		_ = os.Remove(filepath.Join(stateDir, "containers", name+".state"))
	}
	return nil
}

// Inspect returns `docker inspect <name>` with Env values redacted
// (K=V → K=<redacted>), always newline-terminated.
func Inspect(a docker.Adapter, name string) (string, error) {
	if err := validateContainerName(name); err != nil {
		return "", err
	}
	if err := ensureDocker(a); err != nil {
		return "", err
	}
	out, err := a.Inspect(name)
	if err != nil {
		return "", fmt.Errorf("docker inspect: %w", err)
	}
	// The adapter reports no exit status; an empty stdout is the observable
	// signature of a failed inspect (Rust: bail on !status.success()).
	if strings.TrimSpace(out) == "" {
		return "", fmt.Errorf("docker inspect failed for %s", name)
	}
	text := redactInspectOutput(out)
	if !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	return text, nil
}

// redactInspectOutput redacts Env entries of valid inspect JSON (pretty
// re-emit, like serde_json::to_string_pretty) and falls back to redacting
// KEY=VALUE inside quoted strings for non-JSON output.
func redactInspectOutput(raw string) string {
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber() // keep numeric literals verbatim
	var v any
	if err := dec.Decode(&v); err == nil {
		// serde_json::from_str rejects trailing content after one value.
		if _, err := dec.Token(); errors.Is(err, io.EOF) {
			redactInspectValue(v)
			var buf bytes.Buffer
			enc := json.NewEncoder(&buf)
			enc.SetEscapeHTML(false) // serde does not escape <, >, &
			enc.SetIndent("", "  ")
			if err := enc.Encode(v); err == nil {
				return strings.TrimSuffix(buf.String(), "\n")
			}
		}
	}
	return redactFallback(raw)
}

// redactInspectValue redacts every object's Env array, then recurses
// (Config.Env nested values are reached through the recursion).
func redactInspectValue(v any) {
	switch t := v.(type) {
	case map[string]any:
		if env, ok := t["Env"]; ok {
			if arr, ok := env.([]any); ok {
				redactEnvArray(arr)
			}
		}
		for _, val := range t {
			redactInspectValue(val)
		}
	case []any:
		for _, item := range t {
			redactInspectValue(item)
		}
	}
}

// redactEnvArray masks each K=V string as K=<redacted> (non-K=V strings become
// <redacted>), like Rust's redact_env_array.
func redactEnvArray(arr []any) {
	for i, item := range arr {
		s, ok := item.(string)
		if !ok {
			continue
		}
		if k, _, found := strings.Cut(s, "="); found {
			arr[i] = k + "=<redacted>"
		} else {
			arr[i] = "<redacted>"
		}
	}
}

// redactFallback is Rust's conservative non-JSON path: redact KEY=VALUE inside
// quoted strings whose key looks like an environment variable.
func redactFallback(raw string) string {
	runes := []rune(raw)
	var out strings.Builder
	i := 0
	for i < len(runes) {
		c := runes[i]
		i++
		if c != '"' {
			out.WriteRune(c)
			continue
		}
		var s strings.Builder
		closed := false
		for i < len(runes) {
			ch := runes[i]
			i++
			if ch == '"' {
				closed = true
				break
			}
			s.WriteRune(ch)
			if ch == '\\' && i < len(runes) {
				s.WriteRune(runes[i])
				i++
			}
		}
		str := s.String()
		if k, _, found := strings.Cut(str, "="); found && isEnvKey(k) {
			out.WriteByte('"')
			out.WriteString(k)
			out.WriteString("=<redacted>")
			if closed {
				out.WriteByte('"')
			}
			continue
		}
		out.WriteByte('"')
		out.WriteString(str)
		if closed {
			out.WriteByte('"')
		}
	}
	return out.String()
}

// isEnvKey reports whether k looks like an environment variable name: non-
// empty, first char '_' or ASCII letter, all chars '_' or ASCII alphanumeric.
func isEnvKey(k string) bool {
	if k == "" {
		return false
	}
	for i, r := range k {
		switch {
		case i == 0:
			if r != '_' && (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') {
				return false
			}
		default:
			if r != '_' && (r < '0' || r > '9') && (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') {
				return false
			}
		}
	}
	return true
}

// OpenBrowser opens url with xdg-open, falling back to `gio open` and `open`,
// best effort — it never reports failure.
func OpenBrowser(url string) {
	for _, args := range [][]string{
		{"xdg-open", url},
		{"gio", "open", url},
		{"open", url},
	} {
		cmd := exec.Command(args[0], args[1:]...)
		if err := cmd.Start(); err == nil {
			go func() { _ = cmd.Wait() }() // reap in the background, like Rust's fire-and-forget spawn
			return
		}
	}
}
