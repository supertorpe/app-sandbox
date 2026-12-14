// Package assets embeds the sandbox image build assets — Dockerfile,
// entrypoint.sh and system.jwmrc — and exposes them for hashing, tagging and
// build-context materialization.
//
// This file is the repository's only go:embed site for these files: embed
// patterns cannot contain "..", so internal packages re-export through this
// package instead of embedding repo-root assets themselves.
package assets

import (
	"crypto/sha256"
	_ "embed" // go:embed requires the import even for string variables
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
)

//go:embed Dockerfile
var Dockerfile string

//go:embed entrypoint.sh
var Entrypoint string

//go:embed system.jwmrc
var SystemJWMRC string

//go:embed monitor-helper.py
var MonitorHelper string

// ImageRepo is the docker repository name for sandbox images.
const ImageRepo = "app-sandbox"

// AssetHash returns the first 12 hex characters of the SHA-256 over the
// embedded build assets concatenated in a fixed order (Dockerfile, entrypoint,
// system.jwmrc, monitor-helper.py).
func AssetHash() string {
	h := sha256.New()
	h.Write([]byte(Dockerfile))
	h.Write([]byte(Entrypoint))
	h.Write([]byte(SystemJWMRC))
	h.Write([]byte(MonitorHelper))
	return hex.EncodeToString(h.Sum(nil))[:12]
}

// ImageTag returns the image tag for the given inner sandbox:
// "app-sandbox:<hash>" or "app-sandbox:<hash>-nono".
func ImageTag(innerSandbox string) string {
	suffix := ""
	if innerSandbox == "nono" {
		suffix = "-nono"
	}
	return ImageRepo + ":" + AssetHash() + suffix
}

// MaterializeBuildContext writes the embedded build assets under
// cacheDir/build/<hash>/ and returns that directory. Dockerfile/system.jwmrc/monitor-helper.py
// are written 0644, entrypoint.sh and monitor-helper.py executable bits as noted.
func MaterializeBuildContext(cacheDir string) (string, error) {
	dir := filepath.Join(cacheDir, "build", AssetHash())
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("creating %s: %w", dir, err)
	}
	files := []struct {
		name string
		data string
		mode os.FileMode
	}{
		{"Dockerfile", Dockerfile, 0o644},
		{"entrypoint.sh", Entrypoint, 0o755},
		{"system.jwmrc", SystemJWMRC, 0o644},
		{"monitor-helper.py", MonitorHelper, 0o755},
	}
	for _, f := range files {
		path := filepath.Join(dir, f.name)
		if err := os.WriteFile(path, []byte(f.data), f.mode); err != nil {
			return "", fmt.Errorf("writing %s: %w", path, err)
		}
		// Re-chmod: WriteFile keeps an existing file's old mode and umask can
		// strip bits at creation — Rust always calls set_permissions.
		if err := os.Chmod(path, f.mode); err != nil {
			return "", fmt.Errorf("chmod %#o %s: %w", f.mode, path, err)
		}
	}
	return dir, nil
}
