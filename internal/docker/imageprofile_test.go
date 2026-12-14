package docker

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"app-sandbox/assets"
	"app-sandbox/internal/domain"
	"app-sandbox/internal/imageprofile"
	"app-sandbox/internal/state"
)

func TestValidateDockerfileContract(t *testing.T) {
	cases := []struct {
		name    string
		df      string
		wantErr string
	}{
		{name: "builtin ok", df: assets.Dockerfile, wantErr: ""},
		{name: "missing copy entrypoint", df: "FROM debian:bookworm-slim\nCOPY system.jwmrc /etc/jwm/system.jwmrc\nENTRYPOINT [\"/usr/local/bin/sandbox-entrypoint.sh\"]\nUSER sandbox\n", wantErr: "entrypoint.sh"},
		{name: "misnamed entrypoint copy not accepted", df: "FROM debian:bookworm-slim\nCOPY entrypoint.sh.bak /usr/local/bin/sandbox-entrypoint.sh\nCOPY system.jwmrc /etc/jwm/system.jwmrc\nENTRYPOINT [\"/usr/local/bin/sandbox-entrypoint.sh\"]\nUSER sandbox\n", wantErr: "entrypoint.sh"},
		{name: "missing copy jwmrc", df: "FROM debian:bookworm-slim\nCOPY entrypoint.sh /usr/local/bin/sandbox-entrypoint.sh\nENTRYPOINT [\"/usr/local/bin/sandbox-entrypoint.sh\"]\nUSER sandbox\n", wantErr: "system.jwmrc"},
		{name: "missing entrypoint", df: "FROM debian:bookworm-slim\nCOPY entrypoint.sh /usr/local/bin/sandbox-entrypoint.sh\nCOPY system.jwmrc /etc/jwm/system.jwmrc\nUSER sandbox\n", wantErr: "ENTRYPOINT"},
		{name: "entrypoint not sandbox", df: "FROM debian:bookworm-slim\nCOPY entrypoint.sh /usr/local/bin/sandbox-entrypoint.sh\nCOPY system.jwmrc /etc/jwm/system.jwmrc\nENTRYPOINT [\"/bin/bash\"]\nUSER sandbox\n", wantErr: "sandbox-entrypoint.sh"},
		{name: "missing user sandbox", df: "FROM debian:bookworm-slim\nCOPY entrypoint.sh /usr/local/bin/sandbox-entrypoint.sh\nCOPY system.jwmrc /etc/jwm/system.jwmrc\nENTRYPOINT [\"/usr/local/bin/sandbox-entrypoint.sh\"]\nUSER root\n", wantErr: "USER sandbox"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateDockerfileContract(tc.df)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error %q does not contain %q", err.Error(), tc.wantErr)
			}
		})
	}
}

func TestProfileImageTag(t *testing.T) {
	base := ProfileImageTag("My-Image", "FROM x\n", "none")
	same := ProfileImageTag("my-image", "FROM x\n", "none")
	if base != same {
		t.Fatalf("expected case-insensitive name normalization, got %q vs %q", base, same)
	}
	if !strings.HasPrefix(base, "app-sandbox-img:my-image-") {
		t.Fatalf("unexpected tag prefix: %q", base)
	}
	// hash is 12 hex chars after name-
	parts := strings.Split(base, "-")
	last := parts[len(parts)-1]
	if len(last) != 12 {
		t.Fatalf("expected 12-char hash suffix, got %q (%d)", last, len(last))
	}

	changed := ProfileImageTag("my-image", "FROM y\n", "none")
	if changed == base {
		t.Fatalf("tag should change when dockerfile changes: %q", changed)
	}

	nono := ProfileImageTag("my-image", "FROM x\n", "nono")
	if !strings.HasSuffix(nono, "-nono") {
		t.Fatalf("expected -nono suffix, got %q", nono)
	}
	if strings.HasSuffix(base, "-nono") {
		t.Fatalf("plain tag should not end with -nono: %q", base)
	}
}

func TestMaterializeProfileBuildContext(t *testing.T) {
	cacheDir := t.TempDir()
	dockerfile := "FROM debian:bookworm-slim\n# custom\n"
	dir, err := MaterializeProfileBuildContext(cacheDir, "myimg", dockerfile)
	if err != nil {
		t.Fatalf("MaterializeProfileBuildContext: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(dir, "Dockerfile"))
	if err != nil {
		t.Fatalf("read Dockerfile: %v", err)
	}
	if string(got) != dockerfile {
		t.Fatalf("dockerfile mismatch: %q", string(got))
	}
	entry, err := os.ReadFile(filepath.Join(dir, "entrypoint.sh"))
	if err != nil {
		t.Fatalf("read entrypoint: %v", err)
	}
	if string(entry) != assets.Entrypoint {
		t.Fatalf("entrypoint mismatch")
	}
	jwm, err := os.ReadFile(filepath.Join(dir, "system.jwmrc"))
	if err != nil {
		t.Fatalf("read system.jwmrc: %v", err)
	}
	if string(jwm) != assets.SystemJWMRC {
		t.Fatalf("jwmrc mismatch")
	}
}

func newTestImageStore(t *testing.T) *imageprofile.Store {
	t.Helper()
	base := t.TempDir()
	p := state.FromBaseDir(base)
	return imageprofile.NewStore(p)
}

func TestEnsureProfileImage_MissingProfile(t *testing.T) {
	store := newTestImageStore(t)
	fake := &fakeAdapter{exists: map[string]bool{}}
	_, _, err := EnsureProfileImage(fake, store, t.TempDir(), "nope", "none", false, nil)
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "not found") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestEnsureProfileImage_ContractViolation(t *testing.T) {
	store := newTestImageStore(t)
	if err := store.Save(&imageprofile.Profile{Name: "bad", Dockerfile: "FROM debian:bookworm-slim\nRUN echo hi\n"}); err != nil {
		t.Fatalf("save: %v", err)
	}
	fake := &fakeAdapter{exists: map[string]bool{}}
	_, _, err := EnsureProfileImage(fake, store, t.TempDir(), "bad", "none", false, nil)
	if err == nil {
		t.Fatal("expected contract error")
	}
	if !strings.Contains(err.Error(), "entrypoint.sh") {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(fake.builds) != 0 {
		t.Fatalf("should not build on contract violation: %+v", fake.builds)
	}
}

func validProfileDockerfile() string {
	return "FROM " + "debian:bookworm-slim\n" +
		"COPY entrypoint.sh /usr/local/bin/sandbox-entrypoint.sh\n" +
		"COPY system.jwmrc /etc/jwm/system.jwmrc\n" +
		"RUN chmod +x /usr/local/bin/sandbox-entrypoint.sh\n" +
		"ENTRYPOINT [\"/usr/local/bin/sandbox-entrypoint.sh\"]\n" +
		"USER sandbox\n"
}

func TestEnsureProfileImage_BuildsWhenMissing(t *testing.T) {
	store := newTestImageStore(t)
	df := validProfileDockerfile()
	if err := store.Save(&imageprofile.Profile{Name: "myimg", Dockerfile: df}); err != nil {
		t.Fatalf("save: %v", err)
	}
	fake := &fakeAdapter{exists: map[string]bool{}, buildCaptureOut: "build ok\n", entrypoint: `["/usr/local/bin/sandbox-entrypoint.sh"]`}
	cacheDir := t.TempDir()
	tag, out, err := EnsureProfileImage(fake, store, cacheDir, "myimg", "none", false, nil)
	if err != nil {
		t.Fatalf("EnsureProfileImage: %v", err)
	}
	wantTag := ProfileImageTag("myimg", df, "none")
	if tag != wantTag {
		t.Fatalf("tag=%q want %q", tag, wantTag)
	}
	if out != "build ok\n" {
		t.Fatalf("output=%q", out)
	}
	if len(fake.builds) != 1 {
		t.Fatalf("builds=%d", len(fake.builds))
	}
	b := fake.builds[0]
	if b.tag != wantTag {
		t.Fatalf("build tag=%q", b.tag)
	}
	if b.buildArgs["INSTALL_NONO"] != "0" {
		t.Fatalf("build args=%v", b.buildArgs)
	}
	// context contains profile dockerfile + embedded assets
	gotDF, err := os.ReadFile(filepath.Join(b.contextDir, "Dockerfile"))
	if err != nil {
		t.Fatal(err)
	}
	if string(gotDF) != df {
		t.Fatalf("context Dockerfile mismatch")
	}
	if _, err := os.Stat(filepath.Join(b.contextDir, "entrypoint.sh")); err != nil {
		t.Fatalf("missing entrypoint in context: %v", err)
	}
}

func TestEnsureProfileImage_SkipsWhenExists(t *testing.T) {
	store := newTestImageStore(t)
	df := validProfileDockerfile()
	if err := store.Save(&imageprofile.Profile{Name: "myimg", Dockerfile: df}); err != nil {
		t.Fatalf("save: %v", err)
	}
	tag := ProfileImageTag("myimg", df, "none")
	fake := &fakeAdapter{exists: map[string]bool{tag: true}, entrypoint: `["/usr/local/bin/sandbox-entrypoint.sh"]`}
	got, out, err := EnsureProfileImage(fake, store, t.TempDir(), "myimg", "none", false, nil)
	if err != nil {
		t.Fatalf("EnsureProfileImage: %v", err)
	}
	if got != tag {
		t.Fatalf("tag=%q want %q", got, tag)
	}
	if out != "" {
		t.Fatalf("expected empty output on skip, got %q", out)
	}
	if len(fake.builds) != 0 {
		t.Fatalf("unexpected builds: %+v", fake.builds)
	}
}

func TestEnsureProfileImage_ForceBuilds(t *testing.T) {
	store := newTestImageStore(t)
	df := validProfileDockerfile()
	if err := store.Save(&imageprofile.Profile{Name: "myimg", Dockerfile: df}); err != nil {
		t.Fatalf("save: %v", err)
	}
	tag := ProfileImageTag("myimg", df, "none")
	fake := &fakeAdapter{exists: map[string]bool{tag: true}, buildCaptureOut: "forced\n", entrypoint: `["/usr/local/bin/sandbox-entrypoint.sh"]`}
	got, out, err := EnsureProfileImage(fake, store, t.TempDir(), "myimg", "none", true, nil)
	if err != nil {
		t.Fatalf("EnsureProfileImage: %v", err)
	}
	if got != tag || out != "forced\n" {
		t.Fatalf("got tag=%q out=%q", got, out)
	}
	if len(fake.builds) != 1 {
		t.Fatalf("builds=%d", len(fake.builds))
	}
}

func TestEnsureProfileImage_PassesInstallNono(t *testing.T) {
	store := newTestImageStore(t)
	df := validProfileDockerfile()
	if err := store.Save(&imageprofile.Profile{Name: "myimg", Dockerfile: df}); err != nil {
		t.Fatalf("save: %v", err)
	}
	fake := &fakeAdapter{exists: map[string]bool{}, buildCaptureOut: "ok", entrypoint: `["/usr/local/bin/sandbox-entrypoint.sh"]`}
	tag, _, err := EnsureProfileImage(fake, store, t.TempDir(), "myimg", "nono", false, nil)
	if err != nil {
		t.Fatalf("EnsureProfileImage: %v", err)
	}
	wantTag := ProfileImageTag("myimg", df, "nono")
	if tag != wantTag {
		t.Fatalf("tag=%q want %q", tag, wantTag)
	}
	if len(fake.builds) != 1 || fake.builds[0].buildArgs["INSTALL_NONO"] != "1" {
		t.Fatalf("builds=%+v", fake.builds)
	}
}

func TestEnsureProfileImage_PostBuildEntrypointCheck(t *testing.T) {
	store := newTestImageStore(t)
	df := validProfileDockerfile()
	if err := store.Save(&imageprofile.Profile{Name: "myimg", Dockerfile: df}); err != nil {
		t.Fatalf("save: %v", err)
	}
	fake := &fakeAdapter{exists: map[string]bool{}, buildCaptureOut: "built", entrypoint: `["/bin/bash"]`}
	_, _, err := EnsureProfileImage(fake, store, t.TempDir(), "myimg", "none", false, nil)
	if err == nil {
		t.Fatal("expected post-build entrypoint error")
	}
	if !strings.Contains(err.Error(), "sandbox-entrypoint.sh") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestResolveImage_BuiltinWhenUnsetOrEmpty(t *testing.T) {
	store := newTestImageStore(t)
	cacheDir := t.TempDir()
	cases := []struct {
		name string
		img  *string
	}{
		{name: "nil", img: nil},
		{name: "empty", img: strPtr("")},
		{name: "whitespace", img: strPtr("   ")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := &fakeAdapter{exists: map[string]bool{}}
			spec := domain.DefaultRunSpec()
			spec.Image = tc.img
			tag, err := ResolveImage(fake, store, &spec, cacheDir, nil)
			if err != nil {
				t.Fatalf("ResolveImage: %v", err)
			}
			want := ImageTag(spec.InnerSandbox)
			if tag != want {
				t.Fatalf("tag=%q want %q", tag, want)
			}
			// should have used the normal built-in build path (BuildImage), not BuildImageCapture
			if len(fake.builds) != 1 {
				t.Fatalf("expected 1 built-in build, got %+v", fake.builds)
			}
		})
	}
}

func TestResolveImage_Profile(t *testing.T) {
	store := newTestImageStore(t)
	df := validProfileDockerfile()
	if err := store.Save(&imageprofile.Profile{Name: "myimg", Dockerfile: df}); err != nil {
		t.Fatalf("save: %v", err)
	}
	fake := &fakeAdapter{exists: map[string]bool{}, buildCaptureOut: "ok", entrypoint: `["/usr/local/bin/sandbox-entrypoint.sh"]`}
	spec := domain.DefaultRunSpec()
	spec.Image = strPtr("myimg")
	tag, err := ResolveImage(fake, store, &spec, t.TempDir(), nil)
	if err != nil {
		t.Fatalf("ResolveImage: %v", err)
	}
	if tag != ProfileImageTag("myimg", df, "none") {
		t.Fatalf("tag=%q", tag)
	}
}

func TestResolveImage_ProfileMissing(t *testing.T) {
	store := newTestImageStore(t)
	fake := &fakeAdapter{exists: map[string]bool{}}
	spec := domain.DefaultRunSpec()
	spec.Image = strPtr("ghost")
	_, err := ResolveImage(fake, store, &spec, t.TempDir(), nil)
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "not found") {
		t.Fatalf("unexpected error: %v", err)
	}
}

// strPtr/intPtr helpers are defined in runargs_test.go.

func TestMaterializeProfileBuildContext_HasMonitorHelper(t *testing.T) {
	dir, err := MaterializeProfileBuildContext(t.TempDir(), "myimg", validProfileDockerfile())
	if err != nil {
		t.Fatalf("MaterializeProfileBuildContext: %v", err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "monitor-helper.py"))
	if err != nil {
		t.Fatalf("monitor-helper.py missing: %v", err)
	}
	if string(b) != assets.MonitorHelper {
		t.Fatal("monitor-helper.py content mismatch")
	}
	info, err := os.Stat(filepath.Join(dir, "monitor-helper.py"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o755 {
		t.Fatalf("mode=%v want 0755", info.Mode().Perm())
	}
}

func TestProfileHashChangesWhenMonitorHelperChanges(t *testing.T) {
	// The hash must include monitor-helper.py so a changed embedded helper
	// invalidates stale cached contexts and image tags.
	h1 := profileHash(validProfileDockerfile())
	// Simulate a different helper by hashing with an extra byte; since
	// profileHash reads assets.MonitorHelper directly we assert the actual
	// hash includes it by recomputing the expected value.
	h := sha256.New()
	h.Write([]byte(validProfileDockerfile()))
	h.Write([]byte(assets.Entrypoint))
	h.Write([]byte(assets.SystemJWMRC))
	h.Write([]byte(assets.MonitorHelper))
	want := hex.EncodeToString(h.Sum(nil))[:12]
	if h1 != want {
		t.Fatalf("profileHash=%q want %q (must include monitor helper)", h1, want)
	}
	// also ensure it's different from a hash without the helper
	h2 := sha256.New()
	h2.Write([]byte(validProfileDockerfile()))
	h2.Write([]byte(assets.Entrypoint))
	h2.Write([]byte(assets.SystemJWMRC))
	without := hex.EncodeToString(h2.Sum(nil))[:12]
	if h1 == without {
		t.Fatalf("profileHash should change when monitor helper is included; got same %q", h1)
	}
}

func TestEnsureProfileImage_ReportsBuild(t *testing.T) {
	store := newTestImageStore(t)
	df := validProfileDockerfile()
	if err := store.Save(&imageprofile.Profile{Name: "myimg", Dockerfile: df}); err != nil {
		t.Fatalf("save: %v", err)
	}
	fake := &fakeAdapter{exists: map[string]bool{}, buildCaptureOut: "hello\n", entrypoint: `["/usr/local/bin/sandbox-entrypoint.sh"]`}
	var started string
	var buf bytes.Buffer
	rep := &BuildReporter{Started: func(tag string) { started = tag }, Output: &buf}
	tag, out, err := EnsureProfileImage(fake, store, t.TempDir(), "myimg", "none", false, rep)
	if err != nil {
		t.Fatalf("EnsureProfileImage: %v", err)
	}
	want := ProfileImageTag("myimg", df, "none")
	if tag != want {
		t.Fatalf("tag=%q want %q", tag, want)
	}
	if started != want {
		t.Fatalf("started=%q want %q", started, want)
	}
	if !strings.Contains(out, "hello") {
		t.Fatalf("out=%q", out)
	}
	if !strings.Contains(buf.String(), "hello") {
		t.Fatalf("streamed=%q", buf.String())
	}
}
