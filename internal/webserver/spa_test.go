package webserver

import (
	"io/fs"
	"net/http"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/gin-gonic/gin"

	"app-sandbox/internal/config"
	"app-sandbox/internal/state"
)

// newEngineFS builds the engine with an injected dashboard FS — the
// Deps.FS seam the embedui build tag would otherwise occupy (web.FS is
// nil under plain `go test`).
func newEngineFS(t *testing.T, fsys fs.FS) *gin.Engine {
	t.Helper()
	base := state.FromBaseDir(t.TempDir())
	return New(Deps{
		Paths:   base,
		Adapter: &fakeAdapter{},
		Store:   config.NewStore(base),
		FS:      func() fs.FS { return fsys },
	})
}

// TestSPANilFSJSON404: with no dashboard embedded (web.FS() == nil in test
// builds) every non-/api path answers the cogni-route noembed JSON 404 —
// and non-GET never renders the shell either.
func TestSPANilFSJSON404(t *testing.T) {
	e, _ := newEngine(t, &fakeAdapter{})

	for _, tc := range []struct {
		method string
		target string
	}{
		{http.MethodGet, "/"},
		{http.MethodGet, "/index.html"},
		{http.MethodGet, "/sessions"},
		{http.MethodPost, "/"},
	} {
		w := do(e, apiReq(tc.method, tc.target, nil))
		if w.Code != http.StatusNotFound {
			t.Errorf("%s %s: status = %d, want 404 (%q)", tc.method, tc.target, w.Code, w.Body.String())
			continue
		}
		if got := decodeEnvelope(t, w).Code; got != "not_found" {
			t.Errorf("%s %s: code = %q, want not_found", tc.method, tc.target, got)
		}
	}

	// The API tree keeps its own JSON 404 regardless of the UI.
	w := do(e, apiReq(http.MethodGet, "/api/nope", nil))
	if w.Code != http.StatusNotFound {
		t.Fatalf("api status = %d, want 404", w.Code)
	}
	if got := decodeEnvelope(t, w).Code; got != "not_found" {
		t.Errorf("api code = %q, want not_found", got)
	}
}

// TestSPAInjectableFS: a non-nil FS serves real files, falls back to
// index.html for deep links (SPA routing), and never leaks into /api or
// non-GET requests.
func TestSPAInjectableFS(t *testing.T) {
	shell := "<!doctype html><title>app-sandbox</title><div id=root></div>"
	fsys := fstest.MapFS{
		"index.html":    &fstest.MapFile{Data: []byte(shell)},
		"assets/app.js": &fstest.MapFile{Data: []byte("console.log('app')")},
	}
	e := newEngineFS(t, fsys)

	t.Run("index at root and deep links", func(t *testing.T) {
		for _, target := range []string{"/", "/index.html", "/sessions", "/sessions/box", "/doctor"} {
			w := do(e, apiReq(http.MethodGet, target, nil))
			if w.Code != http.StatusOK {
				t.Errorf("%s: status = %d, want 200 (%q)", target, w.Code, w.Body.String())
				continue
			}
			if w.Body.String() != shell {
				t.Errorf("%s: body = %q, want index.html", target, w.Body.String())
			}
			if ct := w.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
				t.Errorf("%s: content-type = %q, want text/html", target, ct)
			}
		}
	})

	t.Run("dotted session names are deep links, not files", func(t *testing.T) {
		// Fix-round-1 regression pin: "." is legal in session names
		// (domain.isValidName), so a bookmark, typed URL or hard refresh of
		// /sessions/my.app must render the app shell. In-app navigation
		// masks this because the client router never hits the server.
		for _, target := range []string{"/sessions/my.app", "/sessions/my.app/logs"} {
			w := do(e, apiReq(http.MethodGet, target, nil))
			if w.Code != http.StatusOK {
				t.Errorf("%s: status = %d, want 200 (%q)", target, w.Code, w.Body.String())
				continue
			}
			if w.Body.String() != shell {
				t.Errorf("%s: body = %q, want index.html", target, w.Body.String())
			}
			if ct := w.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
				t.Errorf("%s: content-type = %q, want text/html", target, ct)
			}
		}
	})

	t.Run("real file served as-is", func(t *testing.T) {
		w := do(e, apiReq(http.MethodGet, "/assets/app.js", nil))
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (%q)", w.Code, w.Body.String())
		}
		if w.Body.String() != "console.log('app')" {
			t.Errorf("body = %q", w.Body.String())
		}
		if ct := w.Header().Get("Content-Type"); !strings.Contains(ct, "javascript") {
			t.Errorf("content-type = %q, want javascript", ct)
		}
	})

	t.Run("missing asset with an extension is JSON 404", func(t *testing.T) {
		// Extension-guard pin (MUST-FIX c): a path that names a file and
		// does not exist must never fall back to index.html — a missing
		// hashed .js would otherwise come back as HTML with a 200.
		for _, target := range []string{
			"/assets/missing.js",
			"/assets/app.js.map",
			"/favicon.ico",
			"/deep/path/app.css",
		} {
			w := do(e, apiReq(http.MethodGet, target, nil))
			if w.Code != http.StatusNotFound {
				t.Errorf("%s: status = %d, want 404 (%q)", target, w.Code, w.Body.String())
				continue
			}
			if got := decodeEnvelope(t, w).Code; got != "not_found" {
				t.Errorf("%s: code = %q, want not_found", target, got)
			}
			if strings.Contains(w.Body.String(), shell) {
				t.Errorf("%s: body fell back to index.html: %q", target, w.Body.String())
			}
		}
	})

	t.Run("extension-less deep links still fall back to the shell", func(t *testing.T) {
		w := do(e, apiReq(http.MethodGet, "/sessions/box", nil))
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (%q)", w.Code, w.Body.String())
		}
		if w.Body.String() != shell {
			t.Errorf("body = %q, want index.html", w.Body.String())
		}
	})

	t.Run("api paths untouched", func(t *testing.T) {
		w := do(e, apiReq(http.MethodGet, "/api/nope", nil))
		if w.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404 (%q)", w.Code, w.Body.String())
		}
		if got := decodeEnvelope(t, w).Code; got != "not_found" {
			t.Errorf("code = %q, want not_found", got)
		}
	})

	t.Run("non-get never renders the shell", func(t *testing.T) {
		w := do(e, apiReq(http.MethodPost, "/sessions", nil))
		if w.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404 (%q)", w.Code, w.Body.String())
		}
		if got := decodeEnvelope(t, w).Code; got != "not_found" {
			t.Errorf("code = %q, want not_found", got)
		}
	})
}
