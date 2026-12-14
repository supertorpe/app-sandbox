package webserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"app-sandbox/assets"
	"app-sandbox/internal/docker"
	"app-sandbox/internal/imageprofile"
)

type fakeImageAdapter struct {
	*fakeAdapter
	imageExists  func(tag string) (bool, error)
	buildCapture func(contextDir, tag string, buildArgs map[string]string, limitBytes int64) (string, error)
	imageEntry   func(tag string) (string, error)
	tagImage     func(src, dst string) error
}

func (f *fakeImageAdapter) ImageExists(tag string) (bool, error) {
	if f.imageExists != nil {
		return f.imageExists(tag)
	}
	return f.fakeAdapter.ImageExists(tag)
}
func (f *fakeImageAdapter) BuildImageCapture(contextDir, tag string, buildArgs map[string]string, limitBytes int64) (string, error) {
	if f.buildCapture != nil {
		return f.buildCapture(contextDir, tag, buildArgs, limitBytes)
	}
	return f.fakeAdapter.BuildImageCapture(contextDir, tag, buildArgs, limitBytes)
}

func (f *fakeImageAdapter) BuildImageStream(contextDir, tag string, buildArgs map[string]string, w io.Writer) error {
	return f.fakeAdapter.BuildImageStream(contextDir, tag, buildArgs, w)
}
func (f *fakeImageAdapter) ImageEntrypoint(tag string) (string, error) {
	if f.imageEntry != nil {
		return f.imageEntry(tag)
	}
	return f.fakeAdapter.ImageEntrypoint(tag)
}
func (f *fakeImageAdapter) TagImage(src, dst string) error {
	if f.tagImage != nil {
		return f.tagImage(src, dst)
	}
	return f.fakeAdapter.TagImage(src, dst)
}

// keep other methods from embedded fakeAdapter; ensure interface satisfied
var _ docker.Adapter = (*fakeImageAdapter)(nil)

func newImageEngine(t *testing.T, a docker.Adapter) (*gin.Engine, Deps) {
	t.Helper()
	e, deps := newEngine(t, &fakeAdapter{})
	_ = e
	if a == nil {
		a = &fakeAdapter{}
	}
	deps.Adapter = a
	deps.ImageStore = imageprofile.NewStore(deps.Paths)
	return New(deps), deps
}

func seedImageProfile(t *testing.T, deps Deps, name, dockerfile string) {
	t.Helper()
	if err := deps.ImageStore.Save(&imageprofile.Profile{Name: name, Dockerfile: dockerfile}); err != nil {
		t.Fatalf("seeding image profile %q: %v", name, err)
	}
}

func validDockerfile() string {
	// minimal dockerfile satisfying the contract validator
	return "FROM ubuntu:24.04\nCOPY entrypoint.sh /usr/local/bin/sandbox-entrypoint.sh\nCOPY system.jwmrc /etc/jwm/system.jwmrc\nENTRYPOINT [\"/usr/local/bin/sandbox-entrypoint.sh\"]\nUSER sandbox\n"
}

func TestImagesListEmpty(t *testing.T) {
	e, _ := newImageEngine(t, &fakeImageAdapter{})
	w := do(e, apiReq(http.MethodGet, "/api/images", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%q)", w.Code, w.Body.String())
	}
	if got := strings.TrimSpace(w.Body.String()); got != "[]" {
		t.Fatalf("body = %s, want []", got)
	}
}

func TestImagesPutThenGetRoundTrip(t *testing.T) {
	e, deps := newImageEngine(t, &fakeImageAdapter{imageExists: func(tag string) (bool, error) {
		return true, nil
	}})
	body := `{"dockerfile":"FROM ubuntu:24.04\nRUN echo hi\n"}`
	w := do(e, apiReq(http.MethodPut, "/api/images/myimg", strings.NewReader(body)))
	if w.Code != http.StatusOK {
		t.Fatalf("PUT status = %d, want 200 (%q)", w.Code, w.Body.String())
	}
	var ok struct {
		OK bool `json:"ok"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &ok); err != nil || !ok.OK {
		t.Fatalf("PUT body = %q, want {\"ok\":true}", w.Body.String())
	}

	w = do(e, apiReq(http.MethodGet, "/api/images/myimg", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET status = %d, want 200 (%q)", w.Code, w.Body.String())
	}
	var got struct {
		Name       string `json:"name"`
		Dockerfile string `json:"dockerfile"`
		Tag        string `json:"tag"`
		Built      bool   `json:"built"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v (%q)", err, w.Body.String())
	}
	if got.Name != "myimg" {
		t.Errorf("name = %q, want myimg", got.Name)
	}
	if got.Dockerfile != "FROM ubuntu:24.04\nRUN echo hi\n" {
		t.Errorf("dockerfile = %q", got.Dockerfile)
	}
	wantTag := docker.ProfileImageTag("myimg", got.Dockerfile, "none")
	if got.Tag != wantTag {
		t.Errorf("tag = %q, want %q", got.Tag, wantTag)
	}
	if !got.Built {
		t.Errorf("built = false, want true")
	}
	_ = deps
}

func TestImagesGetMissing404(t *testing.T) {
	e, _ := newImageEngine(t, &fakeImageAdapter{})
	w := do(e, apiReq(http.MethodGet, "/api/images/nope", nil))
	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 (%q)", w.Code, w.Body.String())
	}
	if got := decodeEnvelope(t, w).Code; got != "image_not_found" {
		t.Errorf("code = %q, want image_not_found", got)
	}
}

func TestImagesPutInvalidNameOrBody400(t *testing.T) {
	e, _ := newImageEngine(t, &fakeImageAdapter{})

	cases := []struct {
		name   string
		target string
		body   string
		want   string
	}{
		{"invalid name dot", "/api/images/.hidden", `{"dockerfile":"FROM x"}`, "invalid_image_name"},
		{"invalid name dots", "/api/images/bad..name", `{"dockerfile":"FROM x"}`, "invalid_image_name"},
		{"empty dockerfile", "/api/images/okname", `{"dockerfile":""}`, "invalid_body"},
		{"missing dockerfile", "/api/images/okname", `{}`, "invalid_body"},
		{"malformed json", "/api/images/okname", `{"dockerfile":`, "invalid_body"},
		{"wrong type", "/api/images/okname", `{"dockerfile":123}`, "invalid_body"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := do(e, apiReq(http.MethodPut, tc.target, strings.NewReader(tc.body)))
			if w.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400 (%q)", w.Code, w.Body.String())
			}
			if got := decodeEnvelope(t, w).Code; got != tc.want {
				t.Errorf("code = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestImagesDeleteMissing404(t *testing.T) {
	e, _ := newImageEngine(t, &fakeImageAdapter{})
	w := do(e, apiReq(http.MethodDelete, "/api/images/nope", nil))
	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 (%q)", w.Code, w.Body.String())
	}
	if got := decodeEnvelope(t, w).Code; got != "image_not_found" {
		t.Errorf("code = %q, want image_not_found", got)
	}
}

func TestImagesDeleteThenGet404(t *testing.T) {
	e, deps := newImageEngine(t, &fakeImageAdapter{})
	seedImageProfile(t, deps, "gone", "FROM ubuntu:24.04\n")
	w := do(e, apiReq(http.MethodDelete, "/api/images/gone", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("DELETE status = %d, want 200 (%q)", w.Code, w.Body.String())
	}
	var ok struct {
		OK bool `json:"ok"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &ok); err != nil || !ok.OK {
		t.Fatalf("DELETE body = %q, want {\"ok\":true}", w.Body.String())
	}
	w = do(e, apiReq(http.MethodGet, "/api/images/gone", nil))
	if w.Code != http.StatusNotFound {
		t.Fatalf("GET after DELETE status = %d, want 404 (%q)", w.Code, w.Body.String())
	}
}

func TestImagesDefaultDockerfile(t *testing.T) {
	e, _ := newImageEngine(t, &fakeImageAdapter{})
	w := do(e, apiReq(http.MethodGet, "/api/images/default-dockerfile", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%q)", w.Code, w.Body.String())
	}
	var got struct {
		Dockerfile string `json:"dockerfile"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.Dockerfile != assets.Dockerfile {
		t.Errorf("default dockerfile mismatch")
	}
}

func TestImagesBuildMissingProfile404(t *testing.T) {
	e, _ := newImageEngine(t, &fakeImageAdapter{})
	w := do(e, apiReq(http.MethodPost, "/api/images/nope/build", strings.NewReader(`{}`)))
	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 (%q)", w.Code, w.Body.String())
	}
	if got := decodeEnvelope(t, w).Code; got != "image_not_found" {
		t.Errorf("code = %q, want image_not_found", got)
	}
}

func TestImagesBuildContractViolation400(t *testing.T) {
	e, deps := newImageEngine(t, &fakeImageAdapter{})
	// Missing required contract lines.
	seedImageProfile(t, deps, "bad", "FROM ubuntu:24.04\nRUN echo hi\n")

	w := do(e, apiReq(http.MethodPost, "/api/images/bad/build", strings.NewReader(`{}`)))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 (%q)", w.Code, w.Body.String())
	}
	env := decodeEnvelope(t, w)
	if env.Code != "image_contract_error" {
		t.Errorf("code = %q, want image_contract_error", env.Code)
	}
	if !strings.Contains(env.Error, "contract") {
		t.Errorf("error = %q, want contract mention", env.Error)
	}
}

func TestImagesBuildFailure502(t *testing.T) {
	fa := &fakeImageAdapter{
		imageExists: func(tag string) (bool, error) { return false, nil },
		buildCapture: func(contextDir, tag string, buildArgs map[string]string, limitBytes int64) (string, error) {
			return "apt-get failed\nE: Unable to locate package nope", errors.New("docker build failed: exit status 1")
		},
		imageEntry: func(tag string) (string, error) { return "[\"/usr/local/bin/sandbox-entrypoint.sh\"]", nil },
		tagImage:   func(src, dst string) error { return nil },
	}
	e, deps := newImageEngine(t, fa)
	seedImageProfile(t, deps, "badpkg", validDockerfile())

	w := do(e, apiReq(http.MethodPost, "/api/images/badpkg/build", strings.NewReader(`{"force":true}`)))
	if w.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502 (%q)", w.Code, w.Body.String())
	}
	var got struct {
		Error string `json:"error"`
		Code  string `json:"code"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.Code != "image_build_failed" {
		t.Errorf("code = %q, want image_build_failed", got.Code)
	}
	if !strings.Contains(got.Error, "Unable to locate package nope") {
		t.Errorf("error = %q, want output summary", got.Error)
	}
}

func TestImagesBuildSuccess(t *testing.T) {
	fa := &fakeImageAdapter{
		imageExists: func(tag string) (bool, error) { return false, nil },
		buildCapture: func(contextDir, tag string, buildArgs map[string]string, limitBytes int64) (string, error) {
			return "step 1/2\nok\n", nil
		},
		imageEntry: func(tag string) (string, error) { return "[\"/usr/local/bin/sandbox-entrypoint.sh\"]", nil },
		tagImage:   func(src, dst string) error { return nil },
	}
	e, deps := newImageEngine(t, fa)
	seedImageProfile(t, deps, "good", validDockerfile())

	w := do(e, apiReq(http.MethodPost, "/api/images/good/build", strings.NewReader(`{"force":true}`)))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%q)", w.Code, w.Body.String())
	}
	var got struct {
		OK     bool   `json:"ok"`
		Tag    string `json:"tag"`
		Output string `json:"output"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !got.OK {
		t.Errorf("ok = false")
	}
	wantTag := docker.ProfileImageTag("good", validDockerfile(), "none")
	if got.Tag != wantTag {
		t.Errorf("tag = %q, want %q", got.Tag, wantTag)
	}
	if !strings.Contains(got.Output, "step 1/2") {
		t.Errorf("output = %q, want build output", got.Output)
	}
}

func TestImagesListDegradesWhenDockerCheckFails(t *testing.T) {
	fa := &fakeImageAdapter{
		imageExists: func(tag string) (bool, error) {
			return false, errors.New("docker daemon down")
		},
	}
	e, deps := newImageEngine(t, fa)
	seedImageProfile(t, deps, "one", "FROM ubuntu:24.04\n")

	w := do(e, apiReq(http.MethodGet, "/api/images", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%q)", w.Code, w.Body.String())
	}
	var items []struct {
		Name  string `json:"name"`
		Built bool   `json:"built"`
		Tag   string `json:"tag"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &items); err != nil {
		t.Fatalf("decode: %v (%q)", err, w.Body.String())
	}
	if len(items) != 1 || items[0].Name != "one" {
		t.Fatalf("items = %+v, want one entry named one", items)
	}
	if items[0].Built {
		t.Errorf("built = true, want false on docker error")
	}
	if items[0].Tag != "" {
		t.Errorf("tag = %q, want empty on docker error degrade", items[0].Tag)
	}
}

func TestImagesPutEmptyBody400(t *testing.T) {
	e, _ := newImageEngine(t, &fakeImageAdapter{})
	w := do(e, apiReq(http.MethodPut, "/api/images/okname", bytes.NewReader(nil)))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 (%q)", w.Code, w.Body.String())
	}
}

// Guard: keep compile-time reference for context import in case not used.
var _ = context.Background
