package docker

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"app-sandbox/internal/domain"
)

// repoAsset reads a build asset from the repository's assets/ directory —
// the same bytes Rust's include_str! and go:embed embed at build time.
func repoAsset(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "assets", name))
	if err != nil {
		t.Fatalf("reading repo asset %s: %v", name, err)
	}
	return data
}

// rustAssetHash mirrors Rust's EmbeddedAssets::hash: SHA-256 over the
// Dockerfile, entrypoint.sh and system.jwmrc bytes concatenated in that
// order, first 12 hex characters.
func rustAssetHash(parts ...[]byte) string {
	h := sha256.New()
	for _, p := range parts {
		h.Write(p)
	}
	return hex.EncodeToString(h.Sum(nil))[:12]
}

// TestAssetHashIsTwelveHexChars pins the output format of AssetHash.
func TestAssetHashIsTwelveHexChars(t *testing.T) {
	hash := AssetHash()
	if len(hash) != 12 {
		t.Errorf("AssetHash() = %q (%d chars), want 12 chars", hash, len(hash))
	}
	if !regexp.MustCompile(`^[0-9a-f]{12}$`).MatchString(hash) {
		t.Errorf("AssetHash() = %q, want 12 lowercase hex chars", hash)
	}
}

// TestAssetHashStableAcrossCalls asserts repeated calls agree and pins the
// golden hash of the current assets.
func TestAssetHashStableAcrossCalls(t *testing.T) {
	dockerfile := repoAsset(t, "Dockerfile")
	entrypoint := repoAsset(t, "entrypoint.sh")
	jwmrc := repoAsset(t, "system.jwmrc")
	monitorHelper := repoAsset(t, "monitor-helper.py")
	golden := rustAssetHash(dockerfile, entrypoint, jwmrc, monitorHelper)
	first := AssetHash()
	for i := 0; i < 3; i++ {
		if got := AssetHash(); got != first {
			t.Fatalf("AssetHash() call %d = %q, want %q (stable)", i+2, got, first)
		}
	}
	if first != golden {
		t.Errorf("AssetHash() = %q, want golden %q", first, golden)
	}
}

// TestAssetHashMatchesDiskBytesAndChangesOnTweak asserts the embedded hash
// equals the hash of the on-disk asset bytes computed in the embed order, and
// that the algorithm changes when asset content changes (temp copy + tweak).
func TestAssetHashMatchesDiskBytesAndChangesOnTweak(t *testing.T) {
	dockerfile := repoAsset(t, "Dockerfile")
	entrypoint := repoAsset(t, "entrypoint.sh")
	jwmrc := repoAsset(t, "system.jwmrc")
	monitorHelper := repoAsset(t, "monitor-helper.py")

	if got, want := AssetHash(), rustAssetHash(dockerfile, entrypoint, jwmrc, monitorHelper); got != want {
		t.Errorf("AssetHash() = %q, want %q (hash of on-disk assets in embed order)", got, want)
	}

	tweaked := append([]byte{}, entrypoint...)
	tweaked = append(tweaked, []byte("\n# tweaked by test\n")...)
	if got := rustAssetHash(dockerfile, tweaked, jwmrc, monitorHelper); got == AssetHash() {
		t.Errorf("hash %q unchanged after tweaking entrypoint content", got)
	}
}

// TestMaterializeBuildContextWritesAssetsWithModes asserts the build context
// lands at cacheDir/build/<hash>/ with modes 0644/0755/0644 and byte-exact
// content, and that re-running corrects stale modes.
func TestMaterializeBuildContextWritesAssetsWithModes(t *testing.T) {
	cacheDir := filepath.Join(t.TempDir(), "nested", "cache") // parents created

	dir, err := MaterializeBuildContext(cacheDir)
	if err != nil {
		t.Fatalf("MaterializeBuildContext: %v", err)
	}
	wantDir := filepath.Join(cacheDir, "build", AssetHash())
	if dir != wantDir {
		t.Errorf("dir = %q, want %q", dir, wantDir)
	}

	cases := []struct {
		name string
		mode os.FileMode
	}{
		{"Dockerfile", 0o644},
		{"entrypoint.sh", 0o755},
		{"system.jwmrc", 0o644},
	}
	for _, c := range cases {
		path := filepath.Join(dir, c.name)
		info, err := os.Stat(path)
		if err != nil {
			t.Fatalf("stat %s: %v", path, err)
		}
		if got := info.Mode().Perm(); got != c.mode {
			t.Errorf("%s mode = %#o, want %#o", c.name, got, c.mode)
		}
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		if want := repoAsset(t, c.name); !bytes.Equal(got, want) {
			t.Errorf("%s content differs from repo asset (%d bytes, want %d)", c.name, len(got), len(want))
		}
	}

	// A stale mode from an earlier run is corrected on re-materialize
	// (Rust always calls set_permissions after writing).
	stale := filepath.Join(dir, "entrypoint.sh")
	if err := os.Chmod(stale, 0o644); err != nil {
		t.Fatalf("chmod stale: %v", err)
	}
	if _, err := MaterializeBuildContext(cacheDir); err != nil {
		t.Fatalf("second MaterializeBuildContext: %v", err)
	}
	info, err := os.Stat(stale)
	if err != nil {
		t.Fatalf("stat after re-run: %v", err)
	}
	if got := info.Mode().Perm(); got != 0o755 {
		t.Errorf("stale entrypoint.sh mode = %#o, want 0755 restored", got)
	}
}

// TestImageTag covers both tag shapes: plain and nono-suffixed.
func TestImageTag(t *testing.T) {
	hash := AssetHash()
	cases := []struct {
		inner string
		want  string
	}{
		{"none", "app-sandbox:" + hash},
		{"nono", "app-sandbox:" + hash + "-nono"},
		{"", "app-sandbox:" + hash}, // zero-value spec has no suffix
	}
	for _, c := range cases {
		if got := ImageTag(c.inner); got != c.want {
			t.Errorf("ImageTag(%q) = %q, want %q", c.inner, got, c.want)
		}
	}
}

// fakeBuild records one BuildImage invocation.
type fakeBuild struct {
	contextDir string
	tag        string
	buildArgs  map[string]string
}

// fakeAdapter records EnsureImage interactions with the Adapter surface.
type fakeAdapter struct {
	exists          map[string]bool
	existsErr       error
	buildErr        error
	buildCaptureOut string
	builds          []fakeBuild
	tags            [][2]string
	entrypoint      string
	entrypointErr   error
}

func (f *fakeAdapter) Version() error { return nil }
func (f *fakeAdapter) Info() error    { return nil }

func (f *fakeAdapter) ImageExists(tag string) (bool, error) {
	if f.existsErr != nil {
		return false, f.existsErr
	}
	return f.exists[tag], nil
}

func (f *fakeAdapter) BuildImage(contextDir, tag string, buildArgs map[string]string) error {
	if f.buildErr != nil {
		return f.buildErr
	}
	f.builds = append(f.builds, fakeBuild{contextDir: contextDir, tag: tag, buildArgs: buildArgs})
	return nil
}

func (f *fakeAdapter) BuildImageCapture(contextDir, tag string, buildArgs map[string]string, limitBytes int64) (string, error) {
	if f.buildErr != nil {
		return f.buildCaptureOut, f.buildErr
	}
	f.builds = append(f.builds, fakeBuild{contextDir: contextDir, tag: tag, buildArgs: buildArgs})
	return f.buildCaptureOut, nil
}

func (f *fakeAdapter) BuildImageStream(contextDir, tag string, buildArgs map[string]string, w io.Writer) error {
	if f.buildErr != nil {
		if w != nil && f.buildCaptureOut != "" {
			_, _ = w.Write([]byte(f.buildCaptureOut))
		}
		return f.buildErr
	}
	if w != nil && f.buildCaptureOut != "" {
		_, _ = w.Write([]byte(f.buildCaptureOut))
	}
	f.builds = append(f.builds, fakeBuild{contextDir: contextDir, tag: tag, buildArgs: buildArgs})
	return nil
}

func (f *fakeAdapter) ImageEntrypoint(tag string) (string, error) {
	if f.entrypointErr != nil {
		return "", f.entrypointErr
	}
	return f.entrypoint, nil
}

func (f *fakeAdapter) TagImage(src, dst string) error {
	f.tags = append(f.tags, [2]string{src, dst})
	return nil
}

// Remaining Adapter methods are unused by EnsureImage.
func (f *fakeAdapter) RunDetached(args []string) (string, error)         { return "", nil }
func (f *fakeAdapter) Port(id string, containerPort int) (string, error) { return "", nil }
func (f *fakeAdapter) Inspect(id string) (string, error)                 { return "", nil }
func (f *fakeAdapter) Running(id string) (bool, error)                   { return false, nil }
func (f *fakeAdapter) LogsStream(ctx context.Context, id string, tail int, follow bool, w io.Writer) error {
	return nil
}
func (f *fakeAdapter) Stop(id string) error                    { return nil }
func (f *fakeAdapter) Rm(id string, force bool) error          { return nil }
func (f *fakeAdapter) Wait(id string) (int, error)             { return 0, nil }
func (f *fakeAdapter) PsManaged(format string) (string, error) { return "", nil }

// The fake must satisfy the interface EnsureImage consumes.
var _ Adapter = (*fakeAdapter)(nil)

func TestEnsureImage_ReportsBuild(t *testing.T) {
	spec := domain.DefaultRunSpec()
	fake := &fakeAdapter{exists: map[string]bool{}}
	var started string
	var buf bytes.Buffer
	rep := &BuildReporter{Started: func(tag string) { started = tag }, Output: &buf}
	fake.buildCaptureOut = "build line\n"
	got, err := EnsureImage(fake, &spec, t.TempDir(), rep)
	if err != nil {
		t.Fatalf("EnsureImage: %v", err)
	}
	want := ImageTag(spec.InnerSandbox)
	if got != want {
		t.Fatalf("tag=%q want %q", got, want)
	}
	if started != want {
		t.Fatalf("started=%q want %q", started, want)
	}
	if !strings.Contains(buf.String(), "build line") {
		t.Fatalf("streamed=%q", buf.String())
	}
	if len(fake.builds) != 1 {
		t.Fatalf("expected 1 build, got %+v", fake.builds)
	}
}

// TestEnsureImageExistingTagSkipsBuild: an existing image with Build=false
// must not rebuild or re-tag.
func TestEnsureImageExistingTagSkipsBuild(t *testing.T) {
	tag := "app-sandbox:" + AssetHash()
	fake := &fakeAdapter{exists: map[string]bool{tag: true}}
	spec := domain.DefaultRunSpec()

	got, err := EnsureImage(fake, &spec, t.TempDir(), nil)
	if err != nil {
		t.Fatalf("EnsureImage: %v", err)
	}
	if got != tag {
		t.Errorf("tag = %q, want %q", got, tag)
	}
	if len(fake.builds) != 0 {
		t.Errorf("unexpected builds: %+v", fake.builds)
	}
	if len(fake.tags) != 0 {
		t.Errorf("unexpected tags: %v", fake.tags)
	}
}

// TestEnsureImageMissingBuildsWithInstallNonoZero: a missing image is built
// from the materialized context with INSTALL_NONO=0 and tagged latest.
func TestEnsureImageMissingBuildsWithInstallNonoZero(t *testing.T) {
	fake := &fakeAdapter{exists: map[string]bool{}}
	spec := domain.DefaultRunSpec() // InnerSandbox "none"
	cacheDir := t.TempDir()

	got, err := EnsureImage(fake, &spec, cacheDir, nil)
	if err != nil {
		t.Fatalf("EnsureImage: %v", err)
	}
	want := "app-sandbox:" + AssetHash()
	if got != want {
		t.Errorf("tag = %q, want %q", got, want)
	}
	if len(fake.builds) != 1 {
		t.Fatalf("builds = %d, want 1: %+v", len(fake.builds), fake.builds)
	}
	b := fake.builds[0]
	if b.tag != want {
		t.Errorf("built tag = %q, want %q", b.tag, want)
	}
	wantCtx := filepath.Join(cacheDir, "build", AssetHash())
	if b.contextDir != wantCtx {
		t.Errorf("contextDir = %q, want %q", b.contextDir, wantCtx)
	}
	if _, err := os.Stat(filepath.Join(wantCtx, "Dockerfile")); err != nil {
		t.Errorf("materialized context missing Dockerfile: %v", err)
	}
	if len(b.buildArgs) != 1 || b.buildArgs["INSTALL_NONO"] != "0" {
		t.Errorf("buildArgs = %v, want INSTALL_NONO=0 only", b.buildArgs)
	}
	if len(fake.tags) != 1 || fake.tags[0][0] != want || fake.tags[0][1] != "app-sandbox:latest" {
		t.Errorf("tags = %v, want [[%q app-sandbox:latest]]", fake.tags, want)
	}
}

// TestEnsureImageNonoUsesSuffixAndInstallNonoOne: nono inner sandbox gets the
// -nono tag suffix, INSTALL_NONO=1, and the latest-nono convenience tag.
func TestEnsureImageNonoUsesSuffixAndInstallNonoOne(t *testing.T) {
	spec := domain.DefaultRunSpec()
	spec.InnerSandbox = "nono"
	fake := &fakeAdapter{exists: map[string]bool{}}
	cacheDir := t.TempDir()

	got, err := EnsureImage(fake, &spec, cacheDir, nil)
	if err != nil {
		t.Fatalf("EnsureImage: %v", err)
	}
	want := "app-sandbox:" + AssetHash() + "-nono"
	if got != want {
		t.Errorf("tag = %q, want %q", got, want)
	}
	if len(fake.builds) != 1 {
		t.Fatalf("builds = %d, want 1: %+v", len(fake.builds), fake.builds)
	}
	if args := fake.builds[0].buildArgs; len(args) != 1 || args["INSTALL_NONO"] != "1" {
		t.Errorf("buildArgs = %v, want INSTALL_NONO=1 only", args)
	}
	if len(fake.tags) != 1 || fake.tags[0][1] != "app-sandbox:latest-nono" {
		t.Errorf("tags = %v, want [[%q app-sandbox:latest-nono]]", fake.tags, want)
	}
}

// TestEnsureImageBuildFlagForcesRebuild: spec.Build rebuilds even when the
// image already exists.
func TestEnsureImageBuildFlagForcesRebuild(t *testing.T) {
	tag := "app-sandbox:" + AssetHash()
	spec := domain.DefaultRunSpec()
	spec.Build = true
	fake := &fakeAdapter{exists: map[string]bool{tag: true}}

	got, err := EnsureImage(fake, &spec, t.TempDir(), nil)
	if err != nil {
		t.Fatalf("EnsureImage: %v", err)
	}
	if got != tag {
		t.Errorf("tag = %q, want %q", got, tag)
	}
	if len(fake.builds) != 1 {
		t.Errorf("builds = %d, want 1 (forced)", len(fake.builds))
	}
}

// TestEnsureImagePropagatesErrors: adapter failures surface to the caller,
// and a failed build never applies the latest tag.
func TestEnsureImagePropagatesErrors(t *testing.T) {
	boom := errors.New("boom")

	existing := &fakeAdapter{existsErr: boom}
	spec := domain.DefaultRunSpec()
	if _, err := EnsureImage(existing, &spec, t.TempDir(), nil); !errors.Is(err, boom) {
		t.Errorf("ImageExists error not propagated: %v", err)
	}

	building := &fakeAdapter{exists: map[string]bool{}, buildErr: boom}
	if _, err := EnsureImage(building, &spec, t.TempDir(), nil); !errors.Is(err, boom) {
		t.Errorf("BuildImage error not propagated: %v", err)
	}
	if len(building.tags) != 0 {
		t.Errorf("must not tag after failed build: %v", building.tags)
	}
}
