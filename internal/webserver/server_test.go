package webserver

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"app-sandbox/internal/config"
	"app-sandbox/internal/desktop"
	"app-sandbox/internal/docker"
	"app-sandbox/internal/doctor"
	"app-sandbox/internal/state"
)

func TestMain(m *testing.M) {
	gin.SetMode(gin.TestMode)
	os.Exit(m.Run())
}

// ---------------------------------------------------------------------------
// fake adapter
// ---------------------------------------------------------------------------

// fakeAdapter is a canned docker.Adapter for the webserver tests: Version
// (status) and Info/ImageExists (doctor) are the calls the routes make.
type fakeAdapter struct {
	versionErr error
	infoErr    error
	images     map[string]bool
}

var _ docker.Adapter = (*fakeAdapter)(nil)

func (f *fakeAdapter) Version() error { return f.versionErr }
func (f *fakeAdapter) Info() error    { return f.infoErr }

func (f *fakeAdapter) ImageExists(tag string) (bool, error) {
	return f.images[tag], nil
}

func (f *fakeAdapter) BuildImage(string, string, map[string]string) error { return nil }
func (f *fakeAdapter) BuildImageCapture(string, string, map[string]string, int64) (string, error) {
	return "", nil
}
func (f *fakeAdapter) BuildImageStream(string, string, map[string]string, io.Writer) error {
	return nil
}
func (f *fakeAdapter) ImageEntrypoint(string) (string, error) { return "", nil }
func (f *fakeAdapter) TagImage(string, string) error          { return nil }
func (f *fakeAdapter) RunDetached([]string) (string, error)   { return "", nil }
func (f *fakeAdapter) Port(string, int) (string, error)       { return "", nil }
func (f *fakeAdapter) Inspect(string) (string, error)         { return "", nil }
func (f *fakeAdapter) Running(string) (bool, error)           { return false, nil }
func (f *fakeAdapter) LogsStream(context.Context, string, int, bool, io.Writer) error {
	return nil
}
func (f *fakeAdapter) Stop(string) error                { return nil }
func (f *fakeAdapter) Rm(string, bool) error            { return nil }
func (f *fakeAdapter) Wait(string) (int, error)         { return 0, nil }
func (f *fakeAdapter) PsManaged(string) (string, error) { return "", nil }

// ---------------------------------------------------------------------------
// helpers
// ---------------------------------------------------------------------------

// newEngine builds the production engine over deps rooted in a temp dir.
func newEngine(t *testing.T, a docker.Adapter) (*gin.Engine, Deps) {
	t.Helper()
	base := state.FromBaseDir(t.TempDir())
	deps := Deps{
		Paths:   base,
		Adapter: a,
		Store:   config.NewStore(base),
		Version: "v0.1.0",
		Commit:  "deadbeef",
		Date:    "2026-12-09T00:00:00Z",
	}
	return New(deps), deps
}

// apiReq builds a request with a loopback Host — the guard's baseline, so
// tests that are not about the guard itself isolate their own variable.
func apiReq(method, target string, body io.Reader) *http.Request {
	req := httptest.NewRequest(method, target, body)
	req.Host = "127.0.0.1:8080"
	return req
}

// do runs req against the engine and returns the recorder.
func do(e *gin.Engine, req *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	e.ServeHTTP(w, req)
	return w
}

// ---------------------------------------------------------------------------
// guard
// ---------------------------------------------------------------------------

// TestGuardMatrix pins spec §7.4: every /api request needs a loopback Host
// and, when Origin is present, an origin whose host equals the request Host
// verbatim (the Vite dev proxy forwards both unchanged).
func TestGuardMatrix(t *testing.T) {
	e, _ := newEngine(t, &fakeAdapter{})

	cases := []struct {
		name   string
		host   string
		origin string // "" = header absent
		want   int
	}{
		{"loopback no origin", "127.0.0.1:8080", "", http.StatusOK},
		{"loopback matching origin", "127.0.0.1:8080", "http://127.0.0.1:8080", http.StatusOK},
		{"localhost matching origin (vite proxy shape)", "localhost:5173", "http://localhost:5173", http.StatusOK},
		{"evil origin with loopback host", "127.0.0.1:8080", "http://evil.com", http.StatusForbidden},
		{"evil host (dns rebinding)", "evil.com:8080", "", http.StatusForbidden},
		{"ipv6 loopback", "[::1]:8080", "http://[::1]:8080", http.StatusOK},
		{"origin null", "127.0.0.1:8080", "null", http.StatusForbidden},
		{"hosts disagree", "localhost:8080", "http://127.0.0.1:8080", http.StatusForbidden},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := apiReq(http.MethodGet, "/api/status", nil)
			req.Host = tc.host
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}
			w := do(e, req)
			if w.Code != tc.want {
				t.Fatalf("status = %d, want %d (body %q)", w.Code, tc.want, w.Body.String())
			}
			if tc.want == http.StatusForbidden {
				var body struct {
					Error string `json:"error"`
					Code  string `json:"code"`
				}
				if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || body.Error == "" || body.Code == "" {
					t.Fatalf("403 body is not the {error, code} envelope: %s", w.Body.String())
				}
			}
		})
	}
}

// TestGuardCoversUnknownAPIPaths: the guard is engine middleware, so it
// protects paths no route handles either — an unknown /api path with a
// foreign Host answers the guard's 403 (never NoRoute's 404), while
// a lookalike prefix (/apix) is not an /api path and must pass through
// untouched. Also pins the JSON envelope on the unknown-API 404 (the
// Task 10 report's over-claimed coverage).
func TestGuardCoversUnknownAPIPaths(t *testing.T) {
	e, _ := newEngine(t, &fakeAdapter{})

	t.Run("unknown /api path with evil host is 403", func(t *testing.T) {
		req := apiReq(http.MethodGet, "/api/nope", nil)
		req.Host = "evil.com:8080"
		w := do(e, req)
		if w.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403 (guard must cover NoRoute) (body %q)", w.Code, w.Body.String())
		}
		var body struct {
			Error string `json:"error"`
			Code  string `json:"code"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || body.Code == "" {
			t.Fatalf("403 body is not the {error, code} envelope: %s", w.Body.String())
		}
	})

	t.Run("unknown /api path with loopback host is 404 envelope", func(t *testing.T) {
		w := do(e, apiReq(http.MethodGet, "/api/nope", nil))
		if w.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404 (%q)", w.Code, w.Body.String())
		}
		if got := decodeEnvelope(t, w).Code; got != "not_found" {
			t.Errorf("code = %q, want not_found", got)
		}
	})

	t.Run("/apix with evil host is not 403", func(t *testing.T) {
		req := apiReq(http.MethodGet, "/apix", nil)
		req.Host = "evil.com:8080"
		w := do(e, req)
		if w.Code == http.StatusForbidden {
			t.Fatalf("guard touched /apix (not an /api path): %d %q", w.Code, w.Body.String())
		}
		// Test builds embed no UI, so the SPA fallback answers its JSON 404;
		// the pin is simply "not the guard".
		if w.Code != http.StatusNotFound {
			t.Errorf("status = %d, want the SPA fallback's 404 (%q)", w.Code, w.Body.String())
		}
	})
}

// TestGuardDoesNotAffectNonAPIPaths: the guard only guards /api — a
// non-API request with a foreign Host/Origin reaches the SPA fallback.
func TestGuardDoesNotAffectNonAPIPaths(t *testing.T) {
	e, _ := newEngine(t, &fakeAdapter{})

	req := httptest.NewRequest(http.MethodGet, "/index.html", nil)
	req.Host = "evil.com"
	req.Header.Set("Origin", "http://evil.com")
	w := do(e, req)
	// The guard pin is "not 403" (Task 10 carry-note): whatever the SPA
	// fallback answers — 404 here, since test builds embed no UI — must not
	// be the guard's 403. The former ==404 pin was placeholder coupling,
	// dropped when Task 13 made the fallback real SPA serving.
	if w.Code == http.StatusForbidden {
		t.Fatalf("guard touched a non-/api path: %d %q", w.Code, w.Body.String())
	}
}

// ---------------------------------------------------------------------------
// status / doctor
// ---------------------------------------------------------------------------

// TestStatus: docker_ok mirrors Adapter.Version(), version fields come from
// Deps verbatim.
func TestStatus(t *testing.T) {
	type statusBody struct {
		Version  string `json:"version"`
		Commit   string `json:"commit"`
		Date     string `json:"date"`
		DockerOK bool   `json:"docker_ok"`
	}

	t.Run("docker ok", func(t *testing.T) {
		e, deps := newEngine(t, &fakeAdapter{})
		w := do(e, apiReq(http.MethodGet, "/api/status", nil))
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (%q)", w.Code, w.Body.String())
		}
		var body statusBody
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatalf("decoding %q: %v", w.Body.String(), err)
		}
		if !body.DockerOK {
			t.Error("docker_ok = false, want true")
		}
		if body.Version != deps.Version || body.Commit != deps.Commit || body.Date != deps.Date {
			t.Errorf("version fields = %+v, want deps %+v", body, deps)
		}
	})

	t.Run("docker down", func(t *testing.T) {
		e, _ := newEngine(t, &fakeAdapter{versionErr: errors.New("docker is required")})
		w := do(e, apiReq(http.MethodGet, "/api/status", nil))
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", w.Code)
		}
		var body statusBody
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatalf("decoding %q: %v", w.Body.String(), err)
		}
		if body.DockerOK {
			t.Error("docker_ok = true, want false")
		}
	})
}

// TestDoctorAPI: lines and ok are exactly doctor.Report over the same
// adapter and paths — same checks as the CLI.
func TestDoctorAPI(t *testing.T) {
	a := &fakeAdapter{images: map[string]bool{docker.ImageTag(""): true}}
	e, deps := newEngine(t, a)

	w := do(e, apiReq(http.MethodGet, "/api/doctor", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%q)", w.Code, w.Body.String())
	}
	var body struct {
		OK    bool     `json:"ok"`
		Lines []string `json:"lines"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("decoding %q: %v", w.Body.String(), err)
	}

	wantText, wantOK := doctor.Report(a, deps.Paths)
	wantLines := strings.Split(strings.TrimSuffix(wantText, "\n"), "\n")
	if !reflect.DeepEqual(body.Lines, wantLines) {
		t.Errorf("lines = %q\nwant %q", body.Lines, wantLines)
	}
	if body.OK != wantOK {
		t.Errorf("ok = %v, want %v", body.OK, wantOK)
	}
}

// ---------------------------------------------------------------------------
// desktop integration
// ---------------------------------------------------------------------------

// TestDesktopInstallUninstallAPI: same files as the CLI subcommands,
// idempotent in both directions, under a temp XDG_DATA_HOME.
func TestDesktopInstallUninstallAPI(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	e, _ := newEngine(t, &fakeAdapter{})

	// install → 200 + both files exist
	w := do(e, apiReq(http.MethodPost, "/api/desktop/install", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("install status = %d, want 200 (%q)", w.Code, w.Body.String())
	}
	var inst struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &inst); err != nil {
		t.Fatalf("decoding %q: %v", w.Body.String(), err)
	}
	if inst.Path != desktop.DesktopEntryPath() {
		t.Errorf("path = %q, want %q", inst.Path, desktop.DesktopEntryPath())
	}
	for _, f := range []string{desktop.LauncherPath(), desktop.DesktopEntryPath()} {
		if _, err := os.Stat(f); err != nil {
			t.Errorf("after install, %s: %v", f, err)
		}
	}

	// second install is idempotent
	w = do(e, apiReq(http.MethodPost, "/api/desktop/install", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("re-install status = %d, want 200 (%q)", w.Code, w.Body.String())
	}

	// uninstall → 200 {ok:true} + files gone
	w = do(e, apiReq(http.MethodPost, "/api/desktop/uninstall", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("uninstall status = %d, want 200 (%q)", w.Code, w.Body.String())
	}
	var un struct {
		OK bool `json:"ok"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &un); err != nil || !un.OK {
		t.Fatalf("uninstall body = %q, want {\"ok\":true}", w.Body.String())
	}
	for _, f := range []string{desktop.LauncherPath(), desktop.DesktopEntryPath()} {
		if _, err := os.Stat(f); !os.IsNotExist(err) {
			t.Errorf("after uninstall, %s still exists (err %v)", f, err)
		}
	}

	// uninstall with nothing installed is still idempotent
	w = do(e, apiReq(http.MethodPost, "/api/desktop/uninstall", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("re-uninstall status = %d, want 200", w.Code)
	}
}

// TestDesktopErrorEnvelope: a failing desktop install answers the 500
// {error, code} envelope — the coverage Task 10's report claimed (the
// desktop 500 path had no envelope assertion until this sweep).
func TestDesktopErrorEnvelope(t *testing.T) {
	// XDG_DATA_HOME pointing at a regular file makes MkdirAll fail, so the
	// install path errors without touching the developer's real XDG dirs.
	blocker := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(blocker, []byte("x"), 0o644); err != nil {
		t.Fatalf("writing blocker: %v", err)
	}
	t.Setenv("XDG_DATA_HOME", blocker)
	e, _ := newEngine(t, &fakeAdapter{})

	w := do(e, apiReq(http.MethodPost, "/api/desktop/install", nil))
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500 (%q)", w.Code, w.Body.String())
	}
	var body struct {
		Error string `json:"error"`
		Code  string `json:"code"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || body.Error == "" || body.Code != "desktop_install_failed" {
		t.Fatalf("500 body is not the {error, code} envelope: %s", w.Body.String())
	}
}
