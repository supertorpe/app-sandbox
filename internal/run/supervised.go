package run

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"app-sandbox/internal/docker"
	"app-sandbox/internal/domain"
	"app-sandbox/internal/monitoranalysis"
)

// ControlEvent is a control-plane command delivered to a running supervised run.
type ControlEvent int

const (
	ControlStop ControlEvent = iota
	ControlDetach
)

// Options configures a supervised run — the port of Rust's
// SupervisedRunOptions (src/docker/run.rs:275-282).
type Options struct {
	Adapter     docker.Adapter
	Spec        *domain.ValidatedRunSpec
	Image       string
	StateDir    *string             // nil → no state writes; audit additionally gated on spec.Audit
	RunID       string              // dashboard run id; empty for CLI runs
	Control     <-chan ControlEvent // nil → CLI blocking mode
	URL         chan<- string       // non-nil → send novnc_url when ready
	OpenBrowser func(url string)    // nil or Control!=nil → no auto-open
	Stdout      io.Writer           // the Open: line only; nil → os.Stdout (Rust println!)
	Stderr      io.Writer           // progress lines; nil → os.Stderr (Rust eprintln)
}

// Outcome is the result of a supervised run (Rust RunOutcome).
type Outcome struct {
	ExitCode      int
	ContainerID   string
	ContainerName string
	Detached      bool
}

// AuditRecord is the on-disk audit report: Rust's AuditRecord fields (serde
// snake_case) plus SchemaVersion, required by the design parity checklist
// ("audit JSON schemaVersion: 1").
type AuditRecord struct {
	SchemaVersion int      `json:"schemaVersion"`
	ContainerName string   `json:"container_name"`
	Image         string   `json:"image"`
	ExitCode      int      `json:"exit_code"`
	EnvKeys       []string `json:"env_keys"`
	Labels        []string `json:"labels"`
}

// RunIndex is the persisted mapping from a dashboard run id to the
// container/monitor state dir so the monitor API can resolve it after the
// container is removed/restarted.
type RunIndex struct {
	SchemaVersion int    `json:"schemaVersion"`
	RunID         string `json:"run_id,omitempty"`
	ContainerName string `json:"container_name"`
	App           string `json:"app,omitempty"`
	DockerHost    string `json:"docker_host,omitempty"`
	MonitorDir    string `json:"monitor_dir,omitempty"`
	CreatedAt     string `json:"created_at"`
}

func monitorDir(stateDir, containerName string) string {
	return filepath.Join(stateDir, "monitor", containerName)
}

func writeRunIndex(stateDir string, idx RunIndex) error {
	data, err := json.MarshalIndent(idx, "", "  ")
	if err != nil {
		return err
	}
	return atomicWriteFile(filepath.Join(stateDir, "runs", idx.RunID+".json"), data, 0o644)
}

// Supervised runs the container to completion: readiness polling, control
// handling, early-exit paths, and finalize (audit + keep/rm). Port of Rust
// run_supervised_with (src/docker/run.rs:284-451).
func Supervised(ctx context.Context, opts Options) (*Outcome, error) {
	spec := opts.Spec
	s := &spec.Spec
	a := opts.Adapter
	stderr := stderrOf(opts)

	// Container name: spec.Name or app-sandbox-<pid>-<unixmilli>.
	name := fmt.Sprintf("app-sandbox-%d-%d", os.Getpid(), time.Now().UnixMilli())
	if s.Name != nil {
		name = *s.Name
	}
	uid := os.Getuid()
	if uid < 0 {
		uid = 1000 // Rust `id -u` fallback
	}
	gid := os.Getgid()
	if gid < 0 {
		gid = 1000
	}

	var appDir *string
	if s.AppPath != nil {
		if d, ok := appDirParent(*s.AppPath); ok {
			appDir = &d
		}
	}

	rctx := &docker.RunContext{
		Image:         opts.Image,
		ContainerName: name,
		UID:           uid,
		GID:           gid,
		HostPort:      s.Port,
		AppDir:        appDir,
	}

	monitorPath := ""
	if opts.StateDir != nil && (s.MonitorEnabled() || s.MonitorFSEnabled()) {
		mp := monitorDir(*opts.StateDir, name)
		// The container process (mapped host uid) writes monitor artifacts here;
		// 0o777 keeps this local state dir writable across uid mappings.
		if err := os.MkdirAll(mp, 0o755); err != nil {
			fmt.Fprintf(stderr, "[sandbox] Warning: monitor disabled: %v\n", err)
		} else if err := os.Chmod(mp, 0o777); err != nil {
			fmt.Fprintf(stderr, "[sandbox] Warning: monitor disabled: %v\n", err)
		} else {
			monitorPath = mp
			rctx.MonitorDir = &monitorPath
		}
	}
	if opts.StateDir != nil && opts.RunID != "" {
		app := ""
		if s.AppPath != nil {
			app = *s.AppPath
		}
		dockerHost := ""
		if s.DockerHost != nil {
			dockerHost = *s.DockerHost
		}
		idx := RunIndex{
			SchemaVersion: 1,
			RunID:         opts.RunID,
			ContainerName: name,
			App:           app,
			DockerHost:    dockerHost,
			MonitorDir:    monitorPath,
			CreatedAt:     time.Now().UTC().Format(time.RFC3339Nano),
		}
		if err := writeRunIndex(*opts.StateDir, idx); err != nil {
			fmt.Fprintf(stderr, "[sandbox] Warning: write run index: %v\n", err)
		}
	}

	id, err := a.RunDetached(docker.BuildRunArgs(spec, rctx))
	if err != nil {
		return nil, err
	}
	if id == "" {
		return nil, errors.New("Failed to start container")
	}

	// Host port: fixed spec port, or ephemeral discovery with exactly one
	// retry-restart under a "-retry" name (run.rs:321-331).
	hostPort := 0
	if s.Port != nil {
		hostPort = *s.Port
	} else {
		hp, derr := discoverHostPort(a, id, 6080)
		if derr != nil {
			_ = a.Rm(id, true)
			rctx.ContainerName = name + "-retry"
			if monitorPath != "" && opts.StateDir != nil {
				mp := monitorDir(*opts.StateDir, rctx.ContainerName)
				if err := os.MkdirAll(mp, 0o755); err != nil {
					fmt.Fprintf(stderr, "[sandbox] Warning: monitor disabled: %v\n", err)
					monitorPath = ""
					rctx.MonitorDir = nil
				} else if err := os.Chmod(mp, 0o777); err != nil {
					fmt.Fprintf(stderr, "[sandbox] Warning: monitor disabled: %v\n", err)
					monitorPath = ""
					rctx.MonitorDir = nil
				} else {
					monitorPath = mp
					rctx.MonitorDir = &monitorPath
				}
			}
			newID, rerr := a.RunDetached(docker.BuildRunArgs(spec, rctx))
			if rerr != nil {
				return nil, rerr
			}
			id = newID
			hp, derr = discoverHostPort(a, id, 6080)
			if derr != nil {
				_ = a.Stop(id)
				_ = a.Rm(id, true)
				return nil, derr
			}
			name = rctx.ContainerName
			if opts.StateDir != nil && opts.RunID != "" {
				app := ""
				if s.AppPath != nil {
					app = *s.AppPath
				}
				dockerHost := ""
				if s.DockerHost != nil {
					dockerHost = *s.DockerHost
				}
				idx := RunIndex{
					SchemaVersion: 1,
					RunID:         opts.RunID,
					ContainerName: name,
					App:           app,
					DockerHost:    dockerHost,
					MonitorDir:    monitorPath,
					CreatedAt:     time.Now().UTC().Format(time.RFC3339Nano),
				}
				if err := writeRunIndex(*opts.StateDir, idx); err != nil {
					fmt.Fprintf(stderr, "[sandbox] Warning: write run index: %v\n", err)
				}
			}
		}
		hostPort = hp
	}

	cfg := readinessConfig()
	connectHost := s.Bind
	switch s.Bind {
	case "0.0.0.0", "::", "[::]":
		connectHost = "127.0.0.1"
	}
	baseURL := fmt.Sprintf("http://%s:%d/", connectHost, hostPort)
	novncURL := baseURL + "vnc.html?autoconnect=true&resize=remote&path=websockify"

	fmt.Fprintf(stderr, "[sandbox] Waiting for noVNC at %s\n", baseURL)
	deadline := time.Now().Add(cfg.timeout)
	ready := false
	for time.Now().Before(deadline) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		// Control is checked before container_running, like Rust (run.rs:345
		// vs 370).
		if ev, ok := tryRecvControl(opts.Control); ok {
			switch ev {
			case ControlDetach:
				return &Outcome{ContainerID: id, ContainerName: name, Detached: true}, nil
			case ControlStop:
				_ = a.Stop(id)
				code, werr := waitExit(ctx, a, id)
				if werr != nil {
					return nil, werr
				}
				return finalize(opts, id, name, code)
			}
		}
		if !containerRunning(a, id) {
			fmt.Fprintln(stderr, "[sandbox] Container exited before readiness")
			dumpLogs(ctx, a, id, stderr)
			code, werr := waitExit(ctx, a, id)
			if werr != nil {
				return nil, werr
			}
			return finalize(opts, id, name, code)
		}
		if httpReady(ctx, deadline, baseURL) {
			// Record the URL where session.readContainerURL looks first
			// (state file → label → "-"), so `list`'s URL column and the
			// dashboard sessions view resolve it for CLI and dashboard
			// runs alike — the file the legacy shim's write_container_state
			// wrote and Go had never restored. Best-effort: a failed write
			// must not fail the run (the label/fallbacks still apply).
			if opts.StateDir != nil {
				dockerHost := ""
				if s.DockerHost != nil {
					dockerHost = *s.DockerHost
				}
				_ = writeContainerState(*opts.StateDir, name, novncURL, dockerHost)
			}
			// Rust run.rs:385 uses println! — Open: goes to stdout while
			// every progress line stays on stderr.
			fmt.Fprintf(stdoutOf(opts), "Open: %s\n", novncURL)
			if opts.URL != nil {
				select {
				case opts.URL <- novncURL:
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}
			if opts.Control == nil && opts.OpenBrowser != nil {
				opts.OpenBrowser(novncURL)
			}
			ready = true
			break
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(cfg.interval):
		}
	}
	if !ready {
		fmt.Fprintln(stderr, "[sandbox] Timed out waiting for noVNC")
		dumpLogs(ctx, a, id, stderr)
		_ = a.Stop(id)
		return finalize(opts, id, name, 1)
	}

	// Post-readiness wait: CLI blocks in docker wait; control mode polls for
	// Stop/Detach every 250ms (run.rs:415-441).
	var exitCode int
	if opts.Control == nil {
		code, werr := waitExit(ctx, a, id)
		if werr != nil {
			return nil, werr
		}
		exitCode = code
	} else {
	poll:
		for {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if ev, ok := tryRecvControl(opts.Control); ok {
				switch ev {
				case ControlDetach:
					return &Outcome{ContainerID: id, ContainerName: name, Detached: true}, nil
				case ControlStop:
					_ = a.Stop(id)
					code, werr := waitExit(ctx, a, id)
					if werr != nil {
						return nil, werr
					}
					exitCode = code
					break poll
				}
			}
			if !containerRunning(a, id) {
				code, werr := waitExit(ctx, a, id)
				if werr != nil {
					return nil, werr
				}
				exitCode = code
				break poll
			}
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(250 * time.Millisecond):
			}
		}
	}
	return finalize(opts, id, name, exitCode)
}

// finalize ports Rust's finalize (run.rs:453-494): audit is written before
// removal, then keep decides between the preserved line and rm -f.
func finalize(opts Options, id, name string, exitCode int) (*Outcome, error) {
	s := &opts.Spec.Spec
	keep := s.Keep || (exitCode != 0 && s.KeepOnFailure)
	if s.Audit {
		rec := AuditRecord{
			SchemaVersion: 1,
			ContainerName: name,
			Image:         opts.Image,
			ExitCode:      exitCode,
			EnvKeys:       envKeys(s.EnvVars),
			Labels:        []string{"app-sandbox.managed=1"},
		}
		path := ""
		if s.AuditReport != nil {
			path = *s.AuditReport
		} else if opts.StateDir != nil {
			path = filepath.Join(*opts.StateDir, "audit", name+".json")
		}
		if path != "" {
			if err := writeAuditReport(path, &rec); err != nil {
				fmt.Fprintf(stderrOf(opts), "[sandbox] Warning: write audit report: %v\n", err)
			}
		}
	}
	if opts.StateDir != nil {
		mp := monitorDir(*opts.StateDir, name)
		if st, err := os.Stat(mp); err == nil && st.IsDir() {
			enrichedPath := filepath.Join(*opts.StateDir, "monitor-reports", name+".json")
			if _, err := monitoranalysis.Finalize(mp, enrichedPath, monitoranalysis.FinalizeOptions{
				ContainerName: name,
				ExitCode:      &exitCode,
			}); err != nil {
				fmt.Fprintf(stderrOf(opts), "[sandbox] Warning: finalize monitor report: %v\n", err)
			}
		}
	}
	if keep {
		fmt.Fprintf(stderrOf(opts), "[sandbox] Preserved container: %s\n", id)
	} else {
		_ = opts.Adapter.Rm(id, true)
	}
	return &Outcome{ExitCode: exitCode, ContainerID: id, ContainerName: name}, nil
}

// writeAuditReport writes pretty JSON, creating the parent directory — Rust's
// write_audit_report (run.rs:70-78). Never records env values, only keys.
func writeAuditReport(path string, rec *AuditRecord) error {
	data, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	if err := atomicWriteFile(path, data, 0o644); err != nil {
		return err
	}
	return nil
}

// writeContainerState records the container's noVNC URL and (when
// non-default) its docker daemon in <stateDir>/containers/<name>.state.
// The format is a flat KEY=VALUE file (legacy shell shape) so
// session.readContainerURL keeps parsing URL= and session routing can read
// DOCKER_HOST= without breaking older state files. Parent directories are
// created like the shell's `mkdir -p`.
func writeContainerState(stateDir, name, url, dockerHost string) error {
	path := filepath.Join(stateDir, "containers", name+".state")
	var b strings.Builder
	b.WriteString("URL=")
	b.WriteString(url)
	b.WriteByte('\n')
	if strings.TrimSpace(dockerHost) != "" {
		b.WriteString("DOCKER_HOST=")
		b.WriteString(strings.TrimSpace(dockerHost))
		b.WriteByte('\n')
	}
	return atomicWriteFile(path, []byte(b.String()), 0o644)
}

// atomicWriteFile writes data atomically (temp file + rename) after ensuring
// the parent directory exists. Temp files are cleaned up on failure.
func atomicWriteFile(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	if dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	tmp := fmt.Sprintf("%s.tmp-%d", path, os.Getpid())
	if err := os.WriteFile(tmp, data, mode); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// envKeys splits on the first '=' and keeps only the key; entries without '='
// are dropped (Rust filter_map split_once). The slice is non-nil so empty
// serializes as [] like Rust's Vec.
func envKeys(vars []string) []string {
	keys := make([]string, 0, len(vars))
	for _, v := range vars {
		if k, _, ok := strings.Cut(v, "="); ok {
			keys = append(keys, k)
		}
	}
	return keys
}

// discoverHostPort parses `docker port <id> <port>/tcp` output like Rust
// (run.rs:496-508): first line, text after the last colon, u16.
func discoverHostPort(a docker.Adapter, id string, containerPort int) (int, error) {
	mapping, err := a.Port(id, containerPort)
	if err != nil {
		return 0, err
	}
	first, _, _ := strings.Cut(mapping, "\n") // lines().next().unwrap_or("")
	idx := strings.LastIndex(first, ":")      // rsplit(':').next()
	if idx < 0 {
		return 0, fmt.Errorf("Failed to discover mapped host port: %s", mapping)
	}
	p, err := strconv.Atoi(strings.TrimSpace(first[idx+1:]))
	if err != nil || p < 0 || p > 65535 {
		return 0, fmt.Errorf("Failed to discover mapped host port: %s", mapping)
	}
	return p, nil
}

// containerRunning maps any Adapter.Running error to false — Rust's
// container_running maps inspect errors to false (run.rs:510-515).
func containerRunning(a docker.Adapter, id string) bool {
	running, err := a.Running(id)
	if err != nil {
		return false
	}
	return running
}

// waitExit runs docker wait and maps its error to exit code 1 (Rust
// unwrap_or(1)). The wait runs in a goroutine so ctx cancellation is
// respected; the buffered result chan means the goroutine always finishes
// (its result is simply dropped when we return early).
func waitExit(ctx context.Context, a docker.Adapter, id string) (int, error) {
	type result struct {
		code int
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		code, err := a.Wait(id)
		ch <- result{code, err}
	}()
	select {
	case r := <-ch:
		if r.err != nil {
			return 1, nil
		}
		return r.code, nil
	case <-ctx.Done():
		return 0, ctx.Err()
	}
}

// tryRecvControl performs a non-blocking receive like Rust's try_recv: nil or
// empty channel → no event; a closed channel reports no event too (Rust maps
// Disconnected to None, and the zero value must not read as ControlStop).
func tryRecvControl(ch <-chan ControlEvent) (ControlEvent, bool) {
	if ch == nil {
		return 0, false
	}
	select {
	case ev, ok := <-ch:
		if !ok {
			return 0, false
		}
		return ev, true
	default:
		return 0, false
	}
}

// dumpLogs prints the last 200 log lines to w, only when the call succeeds —
// Rust's `docker.logs(...).map(|l| eprintln!("{l}"))`.
func dumpLogs(ctx context.Context, a docker.Adapter, id string, w io.Writer) {
	var buf bytes.Buffer
	if err := a.LogsStream(ctx, id, 200, false, &buf); err != nil {
		return
	}
	fmt.Fprintln(w, buf.String())
}

// appDirParent mirrors Rust's Path::parent for app_path (run.rs:300-304):
// parent of "foo" is Some(""), of "/foo" is Some("/"), of "/" or "" is None.
func appDirParent(p string) (string, bool) {
	if p == "" {
		return "", false
	}
	q := strings.TrimRight(p, "/")
	if q == "" { // root or only-slashes: no parent
		return "", false
	}
	i := strings.LastIndex(q, "/")
	if i < 0 {
		return "", true
	}
	if i == 0 {
		return "/", true
	}
	return q[:i], true
}

func stderrOf(opts Options) io.Writer {
	if opts.Stderr != nil {
		return opts.Stderr
	}
	return os.Stderr
}

// stdoutOf returns opts.Stdout or os.Stdout — used only for the Open: line,
// matching Rust's println! (run.rs:385).
func stdoutOf(opts Options) io.Writer {
	if opts.Stdout != nil {
		return opts.Stdout
	}
	return os.Stdout
}
