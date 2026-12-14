package session

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"app-sandbox/internal/docker"
)

// ---------------------------------------------------------------------------
// mock adapter
// ---------------------------------------------------------------------------

type portCall struct {
	id   string
	port int
}

type rmCall struct {
	id    string
	force bool
}

// mockAdapter is a canned docker.Adapter recording every call session makes.
type mockAdapter struct {
	versionErr   error
	versionCalls int
	psOut        string
	psErr        error
	psFormats    []string
	portOut      string
	portErr      error
	portCalls    []portCall
	inspectOut   string
	inspectErr   error
	inspectIDs   []string
	logsID       string
	logsTail     int
	logsFollow   bool
	logsWrite    string
	stopIDs      []string
	rmCalls      []rmCall
	rmErr        error
}

var _ docker.Adapter = (*mockAdapter)(nil)

func (m *mockAdapter) Version() error {
	m.versionCalls++
	return m.versionErr
}

func (m *mockAdapter) Info() error                      { return nil }
func (m *mockAdapter) ImageExists(string) (bool, error) { return false, nil }
func (m *mockAdapter) BuildImage(string, string, map[string]string) error {
	return nil
}
func (m *mockAdapter) BuildImageCapture(string, string, map[string]string, int64) (string, error) {
	return "", nil
}
func (m *mockAdapter) BuildImageStream(string, string, map[string]string, io.Writer) error {
	return nil
}
func (m *mockAdapter) ImageEntrypoint(string) (string, error) { return "", nil }
func (m *mockAdapter) TagImage(string, string) error          { return nil }
func (m *mockAdapter) RunDetached([]string) (string, error)   { return "", nil }
func (m *mockAdapter) Running(string) (bool, error)           { return false, nil }
func (m *mockAdapter) Wait(string) (int, error)               { return 0, nil }

func (m *mockAdapter) Port(id string, port int) (string, error) {
	m.portCalls = append(m.portCalls, portCall{id: id, port: port})
	return m.portOut, m.portErr
}

func (m *mockAdapter) Inspect(id string) (string, error) {
	m.inspectIDs = append(m.inspectIDs, id)
	return m.inspectOut, m.inspectErr
}

func (m *mockAdapter) LogsStream(_ context.Context, id string, tail int, follow bool, w io.Writer) error {
	m.logsID, m.logsTail, m.logsFollow = id, tail, follow
	if m.logsWrite != "" {
		if _, err := io.WriteString(w, m.logsWrite); err != nil {
			return err
		}
	}
	return nil
}

func (m *mockAdapter) Stop(id string) error {
	m.stopIDs = append(m.stopIDs, id)
	return nil
}

func (m *mockAdapter) Rm(id string, force bool) error {
	m.rmCalls = append(m.rmCalls, rmCall{id: id, force: force})
	return m.rmErr
}

func (m *mockAdapter) PsManaged(format string) (string, error) {
	m.psFormats = append(m.psFormats, format)
	return m.psOut, m.psErr
}

// ---------------------------------------------------------------------------
// helpers
// ---------------------------------------------------------------------------

// setStateHome points XDG_STATE_HOME at a fresh temp dir (torn down by t).
func setStateHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("XDG_STATE_HOME", home)
	return filepath.Join(home, "app-sandbox", "containers")
}

func writeState(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("creating state dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, name+".state"), []byte(content), 0o644); err != nil {
		t.Fatalf("writing state file: %v", err)
	}
}

// ---------------------------------------------------------------------------
// List
// ---------------------------------------------------------------------------

// TestListParsesManagedRows pins the ps format template (Rust's), tab
// splitting with "-" for missing/empty labels, and blank-line skipping.
func TestListParsesManagedRows(t *testing.T) {
	setStateHome(t)
	a := &mockAdapter{psOut: "c1\tUp 2 hours\tmyapp\tdefault\t2026-12-09\n" +
		"c2\t\t\t\t\n" +
		"\n" +
		"c3\tUp 3 minutes\n"}

	rows, err := List(a, "")
	if err != nil {
		t.Fatalf("List: %v", err)
	}

	want := []SessionRow{
		{Name: "c1", Status: "Up 2 hours", App: "myapp", Profile: "default", Created: "2026-12-09", URL: "-"},
		{Name: "c2", Status: "-", App: "-", Profile: "-", Created: "-", URL: "-"},
		{Name: "c3", Status: "Up 3 minutes", App: "-", Profile: "-", Created: "-", URL: "-"},
	}
	if len(rows) != len(want) {
		t.Fatalf("List returned %d rows, want %d: %+v", len(rows), len(want), rows)
	}
	for i := range want {
		if rows[i] != want[i] {
			t.Errorf("row[%d] = %+v, want %+v", i, rows[i], want[i])
		}
	}

	// The exact Rust format template, with literal tabs.
	wantFormat := "{{.Names}}\t{{.Status}}\t{{.Label \"app-sandbox.app\"}}\t{{.Label \"app-sandbox.profile\"}}\t{{.Label \"app-sandbox.created\"}}"
	if len(a.psFormats) != 1 || a.psFormats[0] != wantFormat {
		t.Errorf("PsManaged format = %q, want %q", a.psFormats, wantFormat)
	}
	if a.versionCalls != 1 {
		t.Errorf("Version called %d times, want 1 (Rust ensure_docker)", a.versionCalls)
	}
}

func TestListPropagatesErrors(t *testing.T) {
	t.Run("version", func(t *testing.T) {
		a := &mockAdapter{versionErr: errors.New("docker is required: not found")}
		if _, err := List(a, ""); err == nil || !strings.Contains(err.Error(), "docker is required") {
			t.Errorf("List err = %v, want docker-is-required error", err)
		}
	})
	t.Run("ps", func(t *testing.T) {
		a := &mockAdapter{psErr: errors.New("docker ps failed")}
		if _, err := List(a, ""); err == nil || !strings.Contains(err.Error(), "docker ps failed") {
			t.Errorf("List err = %v, want docker-ps-failed error", err)
		}
	})
}

// TestListURLFallbackOrder pins the resolution order: state file URL= line →
// docker inspect label app-sandbox.url → "-".
func TestListURLFallbackOrder(t *testing.T) {
	containers := setStateHome(t)
	labelInspect := `[{"Config":{"Labels":{"app-sandbox.url":"http://label.example/vnc"}}}]`

	t.Run("state file wins over docker label", func(t *testing.T) {
		writeState(t, containers, "c-state", "URL=http://state.example/vnc\nOTHER=1\n")
		a := &mockAdapter{psOut: "c-state\tUp\tapp\tprof\twhen\n", inspectOut: labelInspect}
		rows, err := List(a, "")
		if err != nil {
			t.Fatalf("List: %v", err)
		}
		if got := rows[0].URL; got != "http://state.example/vnc" {
			t.Errorf("URL = %q, want state-file URL", got)
		}
	})

	t.Run("docker label used when no state file", func(t *testing.T) {
		a := &mockAdapter{psOut: "c-label\tUp\tapp\tprof\twhen\n", inspectOut: labelInspect}
		rows, err := List(a, "")
		if err != nil {
			t.Fatalf("List: %v", err)
		}
		if got := rows[0].URL; got != "http://label.example/vnc" {
			t.Errorf("URL = %q, want docker-label URL", got)
		}
	})

	t.Run("empty state URL falls through to label", func(t *testing.T) {
		writeState(t, containers, "c-empty", "URL=\n")
		a := &mockAdapter{psOut: "c-empty\tUp\tapp\tprof\twhen\n", inspectOut: labelInspect}
		rows, err := List(a, "")
		if err != nil {
			t.Fatalf("List: %v", err)
		}
		if got := rows[0].URL; got != "http://label.example/vnc" {
			t.Errorf("URL = %q, want docker-label URL after empty state URL", got)
		}
	})

	t.Run("dash when neither source has a URL", func(t *testing.T) {
		a := &mockAdapter{psOut: "c-none\tUp\tapp\tprof\twhen\n", inspectOut: `[{"Config":{}}]`}
		rows, err := List(a, "")
		if err != nil {
			t.Fatalf("List: %v", err)
		}
		if got := rows[0].URL; got != "-" {
			t.Errorf("URL = %q, want %q", got, "-")
		}
	})

	t.Run("dash when inspect fails", func(t *testing.T) {
		a := &mockAdapter{psOut: "c-err\tUp\tapp\tprof\twhen\n", inspectErr: errors.New("boom")}
		rows, err := List(a, "")
		if err != nil {
			t.Fatalf("List: %v", err)
		}
		if got := rows[0].URL; got != "-" {
			t.Errorf("URL = %q, want %q", got, "-")
		}
	})
}

// ---------------------------------------------------------------------------
// OpenURL
// ---------------------------------------------------------------------------

// TestOpenURLMapsConnectHost pins the noVNC URL shape and the host mapping
// 0.0.0.0 / :: / [::] / empty → 127.0.0.1 (first port line only).
func TestOpenURLMapsConnectHost(t *testing.T) {
	cases := []struct {
		mapping string
		want    string
	}{
		{"0.0.0.0:6080", "http://127.0.0.1:6080/vnc.html?autoconnect=true&resize=remote&path=websockify"},
		{"[::]:6080", "http://127.0.0.1:6080/vnc.html?autoconnect=true&resize=remote&path=websockify"},
		{":::6080", "http://127.0.0.1:6080/vnc.html?autoconnect=true&resize=remote&path=websockify"},
		{"6080", "http://127.0.0.1:6080/vnc.html?autoconnect=true&resize=remote&path=websockify"},
		{"192.168.1.9:6080", "http://192.168.1.9:6080/vnc.html?autoconnect=true&resize=remote&path=websockify"},
		{"localhost:6080", "http://localhost:6080/vnc.html?autoconnect=true&resize=remote&path=websockify"},
		// First line wins when docker reports several bindings.
		{"0.0.0.0:6080\n0.0.0.0:6081", "http://127.0.0.1:6080/vnc.html?autoconnect=true&resize=remote&path=websockify"},
	}
	for _, c := range cases {
		a := &mockAdapter{portOut: c.mapping}
		got, err := OpenURL(a, "web")
		if err != nil {
			t.Errorf("OpenURL(%q): %v", c.mapping, err)
			continue
		}
		if got != c.want {
			t.Errorf("OpenURL(%q) = %q, want %q", c.mapping, got, c.want)
		}
		if len(a.portCalls) != 1 || a.portCalls[0] != (portCall{id: "web", port: 6080}) {
			t.Errorf("Port calls = %+v, want [{web 6080}]", a.portCalls)
		}
	}
}

// TestOpenURLFailsWithoutMapping pins the clear failure when no 6080 mapping
// is resolvable ("is it running?").
func TestOpenURLFailsWithoutMapping(t *testing.T) {
	for _, mapping := range []string{"", "0.0.0.0:", "garbage", "0.0.0.0:abc"} {
		a := &mockAdapter{portOut: mapping}
		_, err := OpenURL(a, "web")
		if err == nil {
			t.Errorf("OpenURL(%q): want error, got nil", mapping)
			continue
		}
		want := "Could not resolve noVNC port for web (is it running?)"
		if err.Error() != want {
			t.Errorf("OpenURL(%q) err = %q, want %q", mapping, err.Error(), want)
		}
	}
}

func TestOpenURLPropagatesErrors(t *testing.T) {
	t.Run("version", func(t *testing.T) {
		a := &mockAdapter{versionErr: errors.New("docker is required")}
		if _, err := OpenURL(a, "web"); err == nil {
			t.Error("OpenURL: want version error, got nil")
		}
	})
	t.Run("port", func(t *testing.T) {
		a := &mockAdapter{portErr: errors.New("docker port: boom")}
		_, err := OpenURL(a, "web")
		if err == nil || !strings.Contains(err.Error(), "boom") {
			t.Errorf("OpenURL err = %v, want port error", err)
		}
	})
}

// ---------------------------------------------------------------------------
// Logs / Stop / Rm
// ---------------------------------------------------------------------------

func TestLogsStreamsToWriter(t *testing.T) {
	a := &mockAdapter{logsWrite: "line one\nline two\n"}
	var buf bytes.Buffer
	if err := Logs(a, "web", 100, true, &buf); err != nil {
		t.Fatalf("Logs: %v", err)
	}
	if a.logsID != "web" || a.logsTail != 100 || !a.logsFollow {
		t.Errorf("LogsStream args = (%q, %d, %v), want (web, 100, true)", a.logsID, a.logsTail, a.logsFollow)
	}
	if got := buf.String(); got != "line one\nline two\n" {
		t.Errorf("writer got %q, want log output", got)
	}
	if a.versionCalls != 1 {
		t.Errorf("Version called %d times, want 1", a.versionCalls)
	}
}

func TestStopAndRm(t *testing.T) {
	t.Run("stop", func(t *testing.T) {
		a := &mockAdapter{}
		if err := Stop(a, "web"); err != nil {
			t.Fatalf("Stop: %v", err)
		}
		if len(a.stopIDs) != 1 || a.stopIDs[0] != "web" {
			t.Errorf("Stop ids = %v, want [web]", a.stopIDs)
		}
		if a.versionCalls != 1 {
			t.Errorf("Version called %d times, want 1", a.versionCalls)
		}
	})
	t.Run("rm force", func(t *testing.T) {
		a := &mockAdapter{}
		if err := Rm(a, "web", true, t.TempDir()); err != nil {
			t.Fatalf("Rm: %v", err)
		}
		want := []rmCall{{id: "web", force: true}}
		if len(a.rmCalls) != 1 || a.rmCalls[0] != want[0] {
			t.Errorf("Rm calls = %+v, want %+v", a.rmCalls, want)
		}
	})
	t.Run("rm without force", func(t *testing.T) {
		a := &mockAdapter{}
		if err := Rm(a, "web", false, t.TempDir()); err != nil {
			t.Fatalf("Rm: %v", err)
		}
		want := []rmCall{{id: "web", force: false}}
		if len(a.rmCalls) != 1 || a.rmCalls[0] != want[0] {
			t.Errorf("Rm calls = %+v, want %+v", a.rmCalls, want)
		}
	})
	t.Run("version error", func(t *testing.T) {
		a := &mockAdapter{versionErr: errors.New("docker is required")}
		if err := Stop(a, "web"); err == nil {
			t.Error("Stop: want version error, got nil")
		}
		if err := Rm(a, "web", false, t.TempDir()); err == nil {
			t.Error("Rm: want version error, got nil")
		}
	})
}

// TestRmUnlinksStateFile pins the state-file cleanup inside Rm: a successful
// rm best-effort removes <StateDir>/containers/<name>.state (files otherwise
// accumulate, and a reused --name shows a stale URL between start and
// readiness), a missing file is not an error, and a failed docker rm keeps
// the state file of the still-existing container.
func TestRmUnlinksStateFile(t *testing.T) {
	t.Run("removes a pre-created state file", func(t *testing.T) {
		containers := setStateHome(t)
		writeState(t, containers, "web", "URL=http://127.0.0.1:6080/vnc.html\n")
		a := &mockAdapter{}

		if err := Rm(a, "web", true, filepath.Dir(containers)); err != nil {
			t.Fatalf("Rm: %v", err)
		}
		if _, err := os.Stat(filepath.Join(containers, "web.state")); !os.IsNotExist(err) {
			t.Errorf("state file not unlinked (stat err = %v, want IsNotExist)", err)
		}
	})

	t.Run("missing state file is not an error", func(t *testing.T) {
		containers := setStateHome(t) // empty dir, no web.state
		a := &mockAdapter{}
		if err := Rm(a, "web", true, filepath.Dir(containers)); err != nil {
			t.Errorf("Rm with no state file: %v", err)
		}
	})

	t.Run("failed docker rm keeps the state file", func(t *testing.T) {
		containers := setStateHome(t)
		writeState(t, containers, "web", "URL=http://127.0.0.1:6080/vnc.html\n")
		a := &mockAdapter{rmErr: errors.New("container is running")}

		if err := Rm(a, "web", false, filepath.Dir(containers)); err == nil {
			t.Fatal("Rm: want adapter error, got nil")
		}
		if _, err := os.Stat(filepath.Join(containers, "web.state")); err != nil {
			t.Errorf("state file must survive a failed rm (stat err = %v)", err)
		}
	})
}

// ---------------------------------------------------------------------------
// Inspect + redaction
// ---------------------------------------------------------------------------

// TestInspectRedactsEnvValues ports Rust's redact_inspect_output unit test and
// pins the pretty JSON shape (2-space indent, no HTML escaping, trailing
// newline added by Inspect).
func TestInspectRedactsEnvValues(t *testing.T) {
	in := `[{"Config":{"Env":["TOKEN=supersecret","PATH=/usr/bin"],"Image":"a<b&c"}}]`
	a := &mockAdapter{inspectOut: in}

	got, err := Inspect(a, "web")
	if err != nil {
		t.Fatalf("Inspect: %v", err)
	}
	if strings.Contains(got, "supersecret") {
		t.Errorf("secret leaked: %s", got)
	}
	if !strings.Contains(got, "TOKEN=<redacted>") {
		t.Errorf("key should remain: %s", got)
	}
	want := "[\n" +
		"  {\n" +
		"    \"Config\": {\n" +
		"      \"Env\": [\n" +
		"        \"TOKEN=<redacted>\",\n" +
		"        \"PATH=<redacted>\"\n" +
		"      ],\n" +
		"      \"Image\": \"a<b&c\"\n" +
		"    }\n" +
		"  }\n" +
		"]\n"
	if got != want {
		t.Errorf("Inspect output:\n%s\nwant:\n%s", got, want)
	}
}

// TestRedactInspectOutputFallback covers non-JSON output: KEY=VALUE inside
// quoted strings is redacted only when the key looks like an env var.
func TestRedactInspectOutputFallback(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{`oops "TOKEN=secret" tail`, `oops "TOKEN=<redacted>" tail`},
		{`"my-key=1"`, `"my-key=1"`},        // dash is not an env-key char
		{`"1abc=2"`, `"1abc=2"`},            // must start with letter or _
		{`"TOKEN=abc`, `"TOKEN=<redacted>`}, // unterminated string
		{`plain text`, `plain text`},
		{``, ``},
		{`"a\"b=1"`, `"a\"b=1"`}, // escaped quote breaks the key pattern
	}
	for _, c := range cases {
		if got := redactInspectOutput(c.in); got != c.want {
			t.Errorf("redactInspectOutput(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestInspectFailsOnEmptyOutput(t *testing.T) {
	a := &mockAdapter{inspectOut: ""}
	_, err := Inspect(a, "web")
	if err == nil || !strings.Contains(err.Error(), "docker inspect failed for web") {
		t.Errorf("Inspect err = %v, want docker-inspect-failed error", err)
	}
}

func TestInspectPropagatesErrors(t *testing.T) {
	a := &mockAdapter{versionErr: errors.New("docker is required")}
	if _, err := Inspect(a, "web"); err == nil {
		t.Error("Inspect: want version error, got nil")
	}
	b := &mockAdapter{inspectErr: errors.New("spawn failure")}
	if _, err := Inspect(b, "web"); err == nil {
		t.Error("Inspect: want inspect error, got nil")
	}
}

func TestReadContainerState(t *testing.T) {
	dir := t.TempDir()
	name := "kata-box"
	stateDir := filepath.Join(dir, "containers")
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stateDir, name+".state"),
		[]byte("URL=http://127.0.0.1:32769/vnc.html?x=1\nDOCKER_HOST=unix:///run/docker-kata.sock\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	url, host := ReadContainerState(dir, name)
	if url != "http://127.0.0.1:32769/vnc.html?x=1" {
		t.Fatalf("url=%q", url)
	}
	if host != "unix:///run/docker-kata.sock" {
		t.Fatalf("host=%q", host)
	}
	if got := ReadContainerDockerHost(dir, name); got != "unix:///run/docker-kata.sock" {
		t.Fatalf("docker host=%q", got)
	}
	if url2, host2 := ReadContainerState(dir, "missing"); url2 != "" || host2 != "" {
		t.Fatalf("missing state = (%q,%q)", url2, host2)
	}
}

func TestAdapterForContainerRecordedHost(t *testing.T) {
	dir := t.TempDir()
	name := "kata-box"
	stateDir := filepath.Join(dir, "containers")
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stateDir, name+".state"),
		[]byte("URL=http://127.0.0.1:1/\nDOCKER_HOST=unix:///run/docker-kata.sock\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	def := &mockAdapter{}
	got := AdapterForContainer(def, dir, name)
	cli, ok := got.(docker.CLIAdapter)
	if !ok {
		t.Fatalf("adapter type = %T, want docker.CLIAdapter", got)
	}
	if cli.DockerHost != "unix:///run/docker-kata.sock" {
		t.Fatalf("DockerHost=%q", cli.DockerHost)
	}
}
