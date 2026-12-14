package webserver

import (
	"bytes"
	"io/fs"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

// spaRoutes are the client-side routes the dashboard owns (web/src/App.tsx:
// /, /launcher, /sessions, /sessions/:name, /doctor), keyed by the path's
// first segment. A path under one of them is always a deep link — even when
// its last segment looks like a file ("/sessions/my.app": "." is legal in
// session names, domain.isValidName) — so it falls back to index.html
// regardless of extension. Everything else keeps the extension guard.
var spaRoutes = map[string]bool{
	"":         true, // root
	"launcher": true,
	"sessions": true,
	"doctor":   true,
	"runs":     true,
}

// registerSPA wires the non-/api fallback (spec §7.4): static dashboard
// files from deps.FS, with index.html served for every extension-less path
// that has no file so deep links (/sessions, /doctor) render the app shell,
// and for any path under a client route (spaRoutes) regardless of extension.
// A missing path outside the client routes that names a file (it has an
// extension) answers JSON 404 instead of the shell (missing hashed assets
// must fail loudly). When no UI is embedded (deps.FS() returns nil — plain
// `go build`/`go test`), every non-API path answers the JSON 404
// cogni-route's noembed behavior gives. The guard never applies here: it
// only guards /api.
func registerSPA(e *gin.Engine, deps Deps) {
	e.NoRoute(func(c *gin.Context) {
		if isAPIPath(c.Request.URL.Path) {
			abortJSON(c, http.StatusNotFound, "not_found", "unknown api path")
			return
		}
		if c.Request.Method != http.MethodGet && c.Request.Method != http.MethodHead {
			// The shell is read-only: POST/PUT/DELETE never render it.
			abortJSON(c, http.StatusNotFound, "not_found", "web UI serves GET only")
			return
		}
		fsys := deps.FS()
		if fsys == nil {
			abortJSON(c, http.StatusNotFound, "not_found", "web UI not embedded")
			return
		}
		// path.Clean keeps traversal attempts inside the FS (".." elements
		// are rejected by fs.ReadFile anyway).
		name := strings.TrimPrefix(path.Clean(c.Request.URL.Path), "/")
		if name == "" || name == "." {
			name = "index.html"
		}
		data, err := fs.ReadFile(fsys, name)
		if err != nil {
			// A missing path outside the client routes that names a file
			// (it has an extension) is never an SPA route: a missing hashed
			// asset must answer JSON 404, not index.html — otherwise a
			// typo'd/busted <script src> silently gets HTML with a 200 and
			// the browser reports a MIME error. Paths under a client route
			// (spaRoutes) skip this: /sessions/my.app is a deep link.
			seg, _, _ := strings.Cut(name, "/")
			if !spaRoutes[seg] && path.Ext(name) != "" {
				abortJSON(c, http.StatusNotFound, "not_found", "asset not found")
				return
			}
			// SPA fallback: unknown non-asset paths render the shell.
			name = "index.html"
			data, err = fs.ReadFile(fsys, name)
			if err != nil {
				abortJSON(c, http.StatusNotFound, "not_found", "web UI not embedded")
				return
			}
		}
		// ServeContent derives the Content-Type from the name and handles
		// HEAD (no body) for free.
		http.ServeContent(c.Writer, c.Request, name, time.Time{}, bytes.NewReader(data))
	})
}
