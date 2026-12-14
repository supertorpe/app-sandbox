package webserver

import (
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strconv"

	"github.com/gin-gonic/gin"

	"app-sandbox/internal/session"
)

func isValidContainerName(name string) bool {
	if name == "" {
		return false
	}
	for i, r := range name {
		isAlnum := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
		if i == 0 {
			if !isAlnum {
				return false
			}
			continue
		}
		if !isAlnum && r != '_' && r != '.' && r != '-' {
			return false
		}
	}
	return true
}

// registerSessions wires the sessions API (spec §7.4): list, log streaming,
// stop/rm/open/inspect over the injected adapter, and the audit record.
// Handlers are thin wrappers over the session package — the same calls the
// CLI subcommands make, no business logic here.
func registerSessions(e *gin.Engine, deps Deps) {
	e.GET("/api/sessions", func(c *gin.Context) {
		rows, err := session.ListAll(deps.Adapter, deps.Paths.StateDir())
		if err != nil {
			abortJSON(c, http.StatusInternalServerError, "session_list_failed", err.Error())
			return
		}
		// nil → [] so the body is a JSON array even when nothing runs
		// (same rule as GET /api/configs).
		if rows == nil {
			rows = []session.SessionRow{}
		}
		c.JSON(http.StatusOK, rows)
	})

	e.GET("/api/sessions/:name/logs", func(c *gin.Context) {
		name := c.Param("name")
		if !isValidContainerName(name) {
			abortJSON(c, http.StatusBadRequest, "invalid_name", "invalid container name")
			return
		}
		a := session.AdapterForContainer(deps.Adapter, deps.Paths.StateDir(), name)
		// session.Logs runs the same docker check but hard-codes
		// context.Background(); the stream must die with the request, so
		// this handler repeats ensureDocker (Version) and calls LogsStream
		// with the request context — a client disconnect then kills the
		// `docker logs -f` process (exec.CommandContext).
		if err := a.Version(); err != nil {
			abortJSON(c, http.StatusInternalServerError, "session_logs_failed", err.Error())
			return
		}
		// Tail follows the CLI default (cli.KindLogs: 200); an absent or
		// unparseable value keeps it.
		tail := 200
		if q := c.Query("tail"); q != "" {
			if n, err := strconv.Atoi(q); err == nil && n >= 0 {
				tail = n
			}
		}
		follow := c.Query("follow") == "1"
		c.Header("Content-Type", "text/plain; charset=utf-8")
		err := a.LogsStream(c.Request.Context(), name, tail, follow, flushWriter{c.Writer})
		if err != nil && !c.Writer.Written() {
			// Nothing streamed yet (docker down, unknown container): the
			// failure is still expressible as the JSON envelope.
			abortJSON(c, http.StatusInternalServerError, "session_logs_failed", err.Error())
		}
	})

	e.POST("/api/sessions/:name/stop", func(c *gin.Context) {
		name := c.Param("name")
		if !isValidContainerName(name) {
			abortJSON(c, http.StatusBadRequest, "invalid_name", "invalid container name")
			return
		}
		a := session.AdapterForContainer(deps.Adapter, deps.Paths.StateDir(), name)
		if err := session.Stop(a, name); err != nil {
			abortJSON(c, http.StatusInternalServerError, "session_stop_failed", err.Error())
			return
		}
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})

	e.POST("/api/sessions/:name/open", func(c *gin.Context) {
		name := c.Param("name")
		if !isValidContainerName(name) {
			abortJSON(c, http.StatusBadRequest, "invalid_name", "invalid container name")
			return
		}
		a := session.AdapterForContainer(deps.Adapter, deps.Paths.StateDir(), name)
		// Resolves the noVNC URL only — never opens a browser server-side;
		// the dashboard calls window.open(url) itself (spec §7.4).
		url, err := session.OpenURL(a, name)
		if err != nil {
			abortJSON(c, http.StatusInternalServerError, "session_open_failed", err.Error())
			return
		}
		c.JSON(http.StatusOK, gin.H{"url": url})
	})

	e.DELETE("/api/sessions/:name", func(c *gin.Context) {
		name := c.Param("name")
		if !isValidContainerName(name) {
			abortJSON(c, http.StatusBadRequest, "invalid_name", "invalid container name")
			return
		}
		a := session.AdapterForContainer(deps.Adapter, deps.Paths.StateDir(), name)
		// deps.Paths is the same state root the run manager writes
		// containers/<name>.state into, so Rm unlinks the right file.
		if err := session.Rm(a, name, c.Query("force") == "1", deps.Paths.StateDir()); err != nil {
			abortJSON(c, http.StatusInternalServerError, "session_rm_failed", err.Error())
			return
		}
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})

	e.GET("/api/sessions/:name/inspect", func(c *gin.Context) {
		name := c.Param("name")
		if !isValidContainerName(name) {
			abortJSON(c, http.StatusBadRequest, "invalid_name", "invalid container name")
			return
		}
		a := session.AdapterForContainer(deps.Adapter, deps.Paths.StateDir(), name)
		text, err := session.Inspect(a, name)
		if err != nil {
			abortJSON(c, http.StatusInternalServerError, "session_inspect_failed", err.Error())
			return
		}
		// session.Inspect re-emits valid JSON (env redacted in place) and
		// only falls back to text for non-JSON docker output; the header
		// follows what actually arrived.
		ct := "text/plain; charset=utf-8"
		if json.Valid([]byte(text)) {
			ct = "application/json; charset=utf-8"
		}
		c.Data(http.StatusOK, ct, []byte(text))
	})

	e.GET("/api/sessions/:name/audit", func(c *gin.Context) {
		name := c.Param("name")
		if !isValidContainerName(name) {
			abortJSON(c, http.StatusBadRequest, "invalid_name", "invalid container name")
			return
		}
		// run.Supervised writes state/audit/<name>.json; :name is a single
		// path segment, so the join cannot escape StateDir. Served as
		// written — bytes verbatim, no re-validation: the file is only ever
		// produced by this binary.
		path := filepath.Join(deps.Paths.StateDir(), "audit", name+".json")
		data, err := os.ReadFile(path)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				abortJSON(c, http.StatusNotFound, "audit_not_found",
					"audit record not found: "+name)
				return
			}
			abortJSON(c, http.StatusInternalServerError, "audit_read_failed", err.Error())
			return
		}
		c.Data(http.StatusOK, "application/json; charset=utf-8", data)
	})

	e.GET("/api/sessions/:name/monitor", func(c *gin.Context) {
		name := c.Param("name")
		if !isValidContainerName(name) {
			abortJSON(c, http.StatusBadRequest, "invalid_name", "invalid container name")
			return
		}
		b, err := ReadSessionMonitorReport(deps.Paths.StateDir(), name)
		if err != nil {
			if errors.Is(err, ErrMonitorNotFound) {
				abortJSON(c, http.StatusNotFound, "monitor_not_found", "monitor not found: "+name)
				return
			}
			abortJSON(c, http.StatusInternalServerError, "monitor_read_failed", err.Error())
			return
		}
		c.Data(http.StatusOK, "application/json; charset=utf-8", b)
	})

	e.GET("/api/sessions/:name/monitor/raw/:file", func(c *gin.Context) {
		name := c.Param("name")
		if !isValidContainerName(name) {
			abortJSON(c, http.StatusBadRequest, "invalid_name", "invalid container name")
			return
		}
		b, contentType, err := ReadSessionMonitorRaw(deps.Paths.StateDir(), name, c.Param("file"))
		if err != nil {
			if errors.Is(err, ErrMonitorNotFound) {
				abortJSON(c, http.StatusNotFound, "monitor_not_found", "monitor not found: "+name)
				return
			}
			abortJSON(c, http.StatusInternalServerError, "monitor_read_failed", err.Error())
			return
		}
		c.Data(http.StatusOK, contentType, b)
	})
}

// flushWriter flushes after every write so each `docker logs` chunk reaches
// the client as it arrives — the chunked follow stream of spec §7.4 (no SSE
// in v1).
type flushWriter struct{ w gin.ResponseWriter }

func (f flushWriter) Write(p []byte) (int, error) {
	n, err := f.w.Write(p)
	f.w.Flush()
	return n, err
}
