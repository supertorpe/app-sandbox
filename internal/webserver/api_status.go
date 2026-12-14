package webserver

import (
	"net/http"
	"os"
	"strings"

	"github.com/gin-gonic/gin"

	"app-sandbox/internal/desktop"
	"app-sandbox/internal/doctor"
)

// statusBody is GET /api/status.
type statusBody struct {
	Version    string `json:"version"`
	Commit     string `json:"commit"`
	Date       string `json:"date"`
	DockerOK   bool   `json:"docker_ok"`
	ActiveRuns int    `json:"active_runs"`
}

// registerStatus wires GET /api/status and GET /api/doctor — the same
// checks the CLI subcommands run, over the injected adapter and paths.
func registerStatus(e *gin.Engine, deps Deps) {
	e.GET("/api/status", func(c *gin.Context) {
		active := 0
		if deps.Runs != nil {
			active = deps.Runs.ActiveCount()
		}
		c.JSON(http.StatusOK, statusBody{
			Version:    deps.Version,
			Commit:     deps.Commit,
			Date:       deps.Date,
			DockerOK:   deps.Adapter.Version() == nil,
			ActiveRuns: active,
		})
	})

	e.GET("/api/doctor", func(c *gin.Context) {
		text, ok := doctor.Report(deps.Adapter, deps.Paths)
		c.JSON(http.StatusOK, gin.H{
			"ok":    ok,
			"lines": strings.Split(strings.TrimSuffix(text, "\n"), "\n"),
		})
	})
}

// registerDesktop wires the desktop-integration endpoints: the same files as
// the CLI subcommands, idempotent in both directions.
func registerDesktop(e *gin.Engine) {
	e.POST("/api/desktop/install", func(c *gin.Context) {
		exe, err := os.Executable()
		if err != nil {
			abortJSON(c, http.StatusInternalServerError, "desktop_install_failed", err.Error())
			return
		}
		path, err := desktop.Install(exe)
		if err != nil {
			abortJSON(c, http.StatusInternalServerError, "desktop_install_failed", err.Error())
			return
		}
		c.JSON(http.StatusOK, gin.H{"path": path})
	})

	e.POST("/api/desktop/uninstall", func(c *gin.Context) {
		if err := desktop.Uninstall(); err != nil {
			abortJSON(c, http.StatusInternalServerError, "desktop_uninstall_failed", err.Error())
			return
		}
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})
}
