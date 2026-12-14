package webserver

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"app-sandbox/internal/domain"
)

// registerRuns wires the runs API: the 202+poll launch contract, the
// side-effect-free preview, list/get, and the stop/detach controls (spec
// §7.4). Routes register only when deps.Runs is wired — engines built
// before the run manager exists answer 404 on these paths instead of
// serving 500s.
func registerRuns(e *gin.Engine, deps Deps) {
	if deps.Runs == nil {
		return
	}

	e.POST("/api/runs", func(c *gin.Context) {
		var spec domain.RunSpec
		if err := c.ShouldBindJSON(&spec); err != nil {
			abortJSON(c, http.StatusBadRequest, "invalid_body", "malformed run spec")
			return
		}
		// Start validates synchronously: a bad spec is a 400 before any
		// goroutine or docker call; everything else answers 202 {id} and is
		// polled via GET /api/runs/:id. Build errors surface there as state
		// `failed`, never as an HTTP 500 on this request.
		id, err := deps.Runs.Start(spec)
		if err != nil {
			abortJSON(c, http.StatusBadRequest, "invalid_run_spec", err.Error())
			return
		}
		c.JSON(http.StatusAccepted, gin.H{"id": id})
	})

	e.POST("/api/runs/preview", func(c *gin.Context) {
		var spec domain.RunSpec
		if err := c.ShouldBindJSON(&spec); err != nil {
			abortJSON(c, http.StatusBadRequest, "invalid_body", "malformed run spec")
			return
		}
		// Validation and dangerous warnings only — zero docker calls.
		valid, errs, warnings := deps.Runs.Preview(spec)
		c.JSON(http.StatusOK, gin.H{"valid": valid, "errors": errs, "warnings": warnings})
	})

	e.GET("/api/runs", func(c *gin.Context) {
		c.JSON(http.StatusOK, deps.Runs.List())
	})

	e.GET("/api/runs/history", func(c *gin.Context) {
		rows, err := deps.Runs.ListRunHistory()
		if err != nil {
			abortJSON(c, http.StatusInternalServerError, "run_history_failed", err.Error())
			return
		}
		c.JSON(http.StatusOK, rows)
	})

	e.GET("/api/runs/:id/monitor/raw/:file", func(c *gin.Context) {
		b, contentType, err := deps.Runs.ReadMonitorRaw(c.Param("id"), c.Param("file"))
		if err != nil {
			if errors.Is(err, ErrMonitorNotFound) {
				abortJSON(c, http.StatusNotFound, "monitor_not_found", "monitor not found: "+c.Param("id"))
				return
			}
			abortJSON(c, http.StatusInternalServerError, "monitor_read_failed", err.Error())
			return
		}
		c.Data(http.StatusOK, contentType, b)
	})

	e.GET("/api/runs/:id/monitor", func(c *gin.Context) {
		b, err := deps.Runs.ReadMonitorReport(c.Param("id"))
		if err != nil {
			if errors.Is(err, ErrMonitorNotFound) {
				abortJSON(c, http.StatusNotFound, "monitor_not_found", "monitor not found: "+c.Param("id"))
				return
			}
			abortJSON(c, http.StatusInternalServerError, "monitor_read_failed", err.Error())
			return
		}
		c.Data(http.StatusOK, "application/json; charset=utf-8", b)
	})

	e.GET("/api/runs/:id/build-log", func(c *gin.Context) {
		id := c.Param("id")
		offStr := c.DefaultQuery("offset", "0")
		off, err := strconv.ParseInt(offStr, 10, 64)
		if err != nil || off < 0 {
			abortJSON(c, http.StatusBadRequest, "invalid_offset", "invalid offset")
			return
		}
		data, start, next, truncated, ok := deps.Runs.BuildLog(id, off)
		if !ok {
			abortJSON(c, http.StatusNotFound, "run_not_found", "run not found: "+id)
			return
		}
		c.Header("X-Log-Offset", strconv.FormatInt(next, 10))
		c.Header("X-Log-Start", strconv.FormatInt(start, 10))
		if truncated {
			c.Header("X-Log-Truncated", "1")
		}
		c.Data(http.StatusOK, "text/plain; charset=utf-8", data)
	})

	e.GET("/api/runs/:id", func(c *gin.Context) {
		st, ok := deps.Runs.Get(c.Param("id"))
		if !ok {
			abortJSON(c, http.StatusNotFound, "run_not_found", "run not found: "+c.Param("id"))
			return
		}
		c.JSON(http.StatusOK, st)
	})

	e.POST("/api/runs/:id/stop", func(c *gin.Context) {
		respondControl(c, deps.Runs.Stop(c.Param("id")))
	})
	e.POST("/api/runs/:id/detach", func(c *gin.Context) {
		respondControl(c, deps.Runs.Detach(c.Param("id")))
	})
}

// respondControl maps a Stop/Detach error onto the envelope: unknown id →
// 404, an already-terminal/already-pending control state → 409.
func respondControl(c *gin.Context, err error) {
	if err != nil {
		switch {
		case errors.Is(err, ErrNotFound):
			abortJSON(c, http.StatusNotFound, "run_not_found", "run not found: "+c.Param("id"))
		case errors.Is(err, ErrAlreadyFinished):
			abortJSON(c, http.StatusConflict, "already_finished", "run already finished")
		case errors.Is(err, ErrControlPending):
			abortJSON(c, http.StatusConflict, "control_pending", "run control already pending")
		default:
			abortJSON(c, http.StatusInternalServerError, "run_control_failed", err.Error())
		}
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}
