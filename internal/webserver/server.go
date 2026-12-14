// Package webserver serves the dashboard: the JSON API under /api behind the
// Origin/Host guard, with an SPA fallback for everything else.
package webserver

import (
	"io/fs"
	"strings"

	"github.com/gin-gonic/gin"

	"app-sandbox/internal/config"
	"app-sandbox/internal/docker"
	"app-sandbox/internal/imageprofile"
	"app-sandbox/internal/state"
	"app-sandbox/web"
)

// Deps are the collaborators the engine wires into its routes. FS serves
// the dashboard files; a nil field selects web.FS (the embedded UI, which
// reports nil in plain non-embedui builds), and tests inject their own.
type Deps struct {
	Paths       state.Paths
	Adapter     docker.Adapter
	Store       *config.Store
	ImageStore  *imageprofile.Store
	Version     string
	Commit      string
	Date        string
	Runs        *RunManager
	AllowRemote bool
	FS          func() fs.FS
}

// New builds the Gin engine: the guard on /api, the API routes, and the SPA
// fallback registered last.
func New(deps Deps) *gin.Engine {
	e := gin.New()
	e.Use(gin.Recovery())
	// Guard applies to /api only (see Guard); everything else falls through.
	e.Use(Guard(deps.AllowRemote))

	// FS default (disclosed): web.FS — nil under !embedui, so plain builds
	// keep the JSON-404 behavior while tests inject a fixture FS.
	if deps.FS == nil {
		deps.FS = web.FS
	}

	registerStatus(e, deps)
	registerConfigs(e, deps)
	registerImages(e, deps)
	registerRuns(e, deps)
	registerDesktop(e)
	registerSessions(e, deps)
	registerFS(e)
	registerSPA(e, deps)
	return e
}

// isAPIPath reports whether p is under the /api tree the guard protects.
func isAPIPath(p string) bool {
	return p == "/api" || strings.HasPrefix(p, "/api/")
}

// errorBody is the JSON error envelope every handler returns.
type errorBody struct {
	Error string `json:"error"`
	Code  string `json:"code"`
}

// abortJSON writes the error envelope and stops the handler chain.
func abortJSON(c *gin.Context, status int, code, msg string) {
	c.AbortWithStatusJSON(status, errorBody{Error: msg, Code: code})
}
