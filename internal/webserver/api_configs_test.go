package webserver

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"app-sandbox/internal/config"
	"app-sandbox/internal/domain"
)

// ---------------------------------------------------------------------------
// helpers
// ---------------------------------------------------------------------------

// seedDemo saves a config carrying secrets in both places redaction must
// cover: Env.Vars (map form) and Options.EnvVars ("K=V" list form).
func seedDemo(t *testing.T, deps Deps, name string) {
	t.Helper()
	spec := domain.DefaultRunSpec()
	spec.EnvVars = []string{"DB_PASSWORD=hunter2"}
	desc := "demo config"
	cfg := &config.NamedConfig{
		Version:     1,
		Name:        name,
		Description: &desc,
		Target:      config.ConfigTarget{Kind: "app", Path: "/tmp/my.AppImage", Args: []string{"--old"}},
		Options:     spec,
		Env:         config.ConfigEnv{Vars: map[string]string{"API_TOKEN": "s3cr3t-value"}, Files: []string{}},
	}
	if err := deps.Store.Save(cfg); err != nil {
		t.Fatalf("seeding config %q: %v", name, err)
	}
}

// envelope is the {error, code} shape abortJSON writes.
type envelope struct {
	Error string `json:"error"`
	Code  string `json:"code"`
}

func decodeEnvelope(t *testing.T, w *httptest.ResponseRecorder) envelope {
	t.Helper()
	var e envelope
	if err := json.Unmarshal(w.Body.Bytes(), &e); err != nil || e.Code == "" {
		t.Fatalf("body %q is not the {error, code} envelope: %v", w.Body.String(), err)
	}
	return e
}

// detail is the GET /api/configs/:name response shape: NamedConfig's
// default Go field names (Task 4's struct has no json tags) with RunSpec's
// snake_case keys underneath.
type detail struct {
	Name    string `json:"Name"`
	Options struct {
		Resolution string   `json:"resolution"`
		EnvVars    []string `json:"env_vars"`
	} `json:"Options"`
	Env struct {
		Vars map[string]string `json:"Vars"`
	} `json:"Env"`
}

// getDetail GETs target and decodes the config JSON when the status is 200.
func getDetail(t *testing.T, e *gin.Engine, target string) (int, detail, string) {
	t.Helper()
	w := do(e, apiReq(http.MethodGet, target, nil))
	var d detail
	if w.Code == http.StatusOK {
		if err := json.Unmarshal(w.Body.Bytes(), &d); err != nil {
			t.Fatalf("decoding %q: %v", w.Body.String(), err)
		}
	}
	return w.Code, d, w.Body.String()
}

// ---------------------------------------------------------------------------
// list
// ---------------------------------------------------------------------------

// TestConfigsList: GET /api/configs → [{"name": ...}], sorted; an empty
// (or missing) config dir is [] — never null.
func TestConfigsList(t *testing.T) {
	t.Run("empty list is [] not null", func(t *testing.T) {
		e, _ := newEngine(t, &fakeAdapter{})
		w := do(e, apiReq(http.MethodGet, "/api/configs", nil))
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (%q)", w.Code, w.Body.String())
		}
		if got := strings.TrimSpace(w.Body.String()); got != "[]" {
			t.Fatalf("body = %s, want []", got)
		}
	})

	t.Run("lists seeded names sorted", func(t *testing.T) {
		e, deps := newEngine(t, &fakeAdapter{})
		seedDemo(t, deps, "beta")
		seedDemo(t, deps, "alpha")
		w := do(e, apiReq(http.MethodGet, "/api/configs", nil))
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (%q)", w.Code, w.Body.String())
		}
		var items []struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &items); err != nil {
			t.Fatalf("decoding %q: %v", w.Body.String(), err)
		}
		var got []string
		for _, it := range items {
			got = append(got, it.Name)
		}
		want := []string{"alpha", "beta"}
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Errorf("names = %v, want %v", got, want)
		}
	})
}

// ---------------------------------------------------------------------------
// read + redaction
// ---------------------------------------------------------------------------

// TestConfigsGetRedactsByDefault: without ?reveal=1 both secret stores come
// back as "<redacted>" — Env.Vars values and Options.EnvVars "K=V" pairs —
// and no real value appears anywhere in the response body.
func TestConfigsGetRedactsByDefault(t *testing.T) {
	e, deps := newEngine(t, &fakeAdapter{})
	seedDemo(t, deps, "demo")

	code, d, raw := getDetail(t, e, "/api/configs/demo")
	if code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%q)", code, raw)
	}
	if strings.Contains(raw, "s3cr3t-value") || strings.Contains(raw, "hunter2") {
		t.Fatalf("secret value leaked in non-reveal response: %s", raw)
	}
	if got := d.Env.Vars["API_TOKEN"]; got != "<redacted>" {
		t.Errorf("Env.Vars[API_TOKEN] = %q, want %q", got, "<redacted>")
	}
	if len(d.Options.EnvVars) != 1 || d.Options.EnvVars[0] != "DB_PASSWORD=<redacted>" {
		t.Errorf("Options.EnvVars = %v, want [DB_PASSWORD=<redacted>]", d.Options.EnvVars)
	}
	if d.Name != "demo" {
		t.Errorf("Name = %q, want %q", d.Name, "demo")
	}
}

// TestConfigsGetReveal: ?reveal=1 is the sole exception — real values.
func TestConfigsGetReveal(t *testing.T) {
	e, deps := newEngine(t, &fakeAdapter{})
	seedDemo(t, deps, "demo")

	code, d, raw := getDetail(t, e, "/api/configs/demo?reveal=1")
	if code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%q)", code, raw)
	}
	if got := d.Env.Vars["API_TOKEN"]; got != "s3cr3t-value" {
		t.Errorf("Env.Vars[API_TOKEN] = %q, want the real value", got)
	}
	if len(d.Options.EnvVars) != 1 || d.Options.EnvVars[0] != "DB_PASSWORD=hunter2" {
		t.Errorf("Options.EnvVars = %v, want the real value", d.Options.EnvVars)
	}
}

// ---------------------------------------------------------------------------
// errors
// ---------------------------------------------------------------------------

// TestConfigsUnknownName404: GET an unknown config → 404 config_not_found.
func TestConfigsUnknownName404(t *testing.T) {
	e, _ := newEngine(t, &fakeAdapter{})
	w := do(e, apiReq(http.MethodGet, "/api/configs/nope", nil))
	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 (%q)", w.Code, w.Body.String())
	}
	if got := decodeEnvelope(t, w).Code; got != "config_not_found" {
		t.Errorf("code = %q, want config_not_found", got)
	}
}

// TestConfigsInvalidName400: an invalid name in the path is 400 on every
// verb, before any store access.
func TestConfigsInvalidName400(t *testing.T) {
	e, _ := newEngine(t, &fakeAdapter{})

	cases := []struct {
		method string
		target string
		body   io.Reader
	}{
		{http.MethodGet, "/api/configs/.hidden", nil},
		{http.MethodPut, "/api/configs/.hidden", strings.NewReader("{}")},
		{http.MethodDelete, "/api/configs/.hidden", nil},
		{http.MethodGet, "/api/configs/bad..name", nil},
	}
	for _, tc := range cases {
		w := do(e, apiReq(tc.method, tc.target, tc.body))
		if w.Code != http.StatusBadRequest {
			t.Errorf("%s %s: status = %d, want 400 (%q)", tc.method, tc.target, w.Code, w.Body.String())
			continue
		}
		if got := decodeEnvelope(t, w).Code; got != "invalid_config_name" {
			t.Errorf("%s %s: code = %q, want invalid_config_name", tc.method, tc.target, got)
		}
	}
}

// TestConfigsPutMalformedBody400: unparseable body → 400 and nothing is
// written.
func TestConfigsPutMalformedBody400(t *testing.T) {
	e, deps := newEngine(t, &fakeAdapter{})

	w := do(e, apiReq(http.MethodPut, "/api/configs/broken", strings.NewReader(`{"Version":"oops"}`)))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 (%q)", w.Code, w.Body.String())
	}
	if got := decodeEnvelope(t, w).Code; got != "invalid_body" {
		t.Errorf("code = %q, want invalid_body", got)
	}
	if _, err := os.Stat(filepath.Join(deps.Paths.ConfigDir(), "broken.toml")); !os.IsNotExist(err) {
		t.Errorf("malformed PUT wrote a file (err %v)", err)
	}
}

// ---------------------------------------------------------------------------
// put
// ---------------------------------------------------------------------------

// TestConfigsPutValidatesNameOnly pins the post-review amendment: PUT
// validates the NAME ONLY (parity with Rust Store::save) — a body whose
// RunSpec fails domain validation must still be SAVED, because full
// validation happens at launch/preview (Save As must work for configs
// whose app file has moved). The path name is authoritative; a stale body
// Name is ignored.
func TestConfigsPutValidatesNameOnly(t *testing.T) {
	e, deps := newEngine(t, &fakeAdapter{})

	appPath := "/nonexistent/AppImage"
	spec := domain.DefaultRunSpec()
	spec.AppPath = &appPath
	cfg := &config.NamedConfig{
		Version: 1,
		Name:    "stale-name", // must NOT win over the URL name
		Target:  config.ConfigTarget{Kind: "app", Path: appPath},
		Options: spec,
		Env:     config.ConfigEnv{Vars: map[string]string{"A": "b"}, Files: []string{}},
	}
	if _, err := spec.Validate(); err == nil {
		t.Fatal("fixture RunSpec should be invalid (app file has moved)")
	}
	body, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("marshaling fixture: %v", err)
	}

	w := do(e, apiReq(http.MethodPut, "/api/configs/moved-app", bytes.NewReader(body)))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 — name-only validation (%q)", w.Code, w.Body.String())
	}

	// saved under the path name, body Name ignored
	code, d, raw := getDetail(t, e, "/api/configs/moved-app")
	if code != http.StatusOK {
		t.Fatalf("GET after PUT: status = %d, want 200 (%q)", code, raw)
	}
	if d.Name != "moved-app" {
		t.Errorf("saved Name = %q, want moved-app (path is authoritative)", d.Name)
	}
	if _, err := os.Stat(filepath.Join(deps.Paths.ConfigDir(), "moved-app.toml")); err != nil {
		t.Errorf("config file not written: %v", err)
	}
}

// TestConfigsPutWrites0600: the file a PUT creates is 0600, and the
// response is {"ok":true}.
func TestConfigsPutWrites0600(t *testing.T) {
	e, deps := newEngine(t, &fakeAdapter{})

	cfg := &config.NamedConfig{
		Version: 1,
		Name:    "perm",
		Target:  config.ConfigTarget{Kind: "shell"},
		Options: domain.DefaultRunSpec(),
		Env:     config.ConfigEnv{Vars: map[string]string{}, Files: []string{}},
	}
	body, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("marshaling fixture: %v", err)
	}
	w := do(e, apiReq(http.MethodPut, "/api/configs/perm", bytes.NewReader(body)))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%q)", w.Code, w.Body.String())
	}
	var ok struct {
		OK bool `json:"ok"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &ok); err != nil || !ok.OK {
		t.Fatalf("PUT body = %q, want {\"ok\":true}", w.Body.String())
	}

	fi, err := os.Stat(filepath.Join(deps.Paths.ConfigDir(), "perm.toml"))
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if got := fi.Mode().Perm(); got != 0o600 {
		t.Errorf("file mode = %o, want 600", got)
	}
}

// ---------------------------------------------------------------------------
// delete
// ---------------------------------------------------------------------------

// TestConfigsDeleteThenGet404: DELETE → {"ok":true}; the config is gone
// (GET → 404 config_not_found) and a second DELETE → 404 too.
func TestConfigsDeleteThenGet404(t *testing.T) {
	e, deps := newEngine(t, &fakeAdapter{})
	seedDemo(t, deps, "gone")

	w := do(e, apiReq(http.MethodDelete, "/api/configs/gone", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("DELETE status = %d, want 200 (%q)", w.Code, w.Body.String())
	}
	var ok struct {
		OK bool `json:"ok"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &ok); err != nil || !ok.OK {
		t.Fatalf("DELETE body = %q, want {\"ok\":true}", w.Body.String())
	}

	code, _, raw := getDetail(t, e, "/api/configs/gone")
	if code != http.StatusNotFound {
		t.Fatalf("GET after DELETE: status = %d, want 404 (%q)", code, raw)
	}

	w = do(e, apiReq(http.MethodDelete, "/api/configs/gone", nil))
	if w.Code != http.StatusNotFound {
		t.Fatalf("second DELETE: status = %d, want 404 (%q)", w.Code, w.Body.String())
	}
	if got := decodeEnvelope(t, w).Code; got != "config_not_found" {
		t.Errorf("second DELETE code = %q, want config_not_found", got)
	}
}

// ---------------------------------------------------------------------------
// guard
// ---------------------------------------------------------------------------

// TestConfigsGuardEvilOrigin403: the /api guard covers the configs routes —
// a drive-by page's Origin is refused before any handler runs.
func TestConfigsGuardEvilOrigin403(t *testing.T) {
	e, _ := newEngine(t, &fakeAdapter{})

	for _, target := range []string{"/api/configs", "/api/configs/demo"} {
		req := apiReq(http.MethodGet, target, nil)
		req.Header.Set("Origin", "http://evil.com")
		w := do(e, req)
		if w.Code != http.StatusForbidden {
			t.Errorf("GET %s: status = %d, want 403 (%q)", target, w.Code, w.Body.String())
			continue
		}
		if got := decodeEnvelope(t, w).Code; got != "origin_mismatch" {
			t.Errorf("GET %s: code = %q, want origin_mismatch", target, got)
		}
	}
}
