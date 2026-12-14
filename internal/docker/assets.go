// Package docker ports the Rust docker module: embedded build assets and
// hashing, build-context materialization, the docker CLI adapter, and image
// lifecycle helpers.
package docker

import (
	"app-sandbox/assets"
	"app-sandbox/internal/domain"
	"io"
)

// AssetHash returns the first 12 hex characters of the SHA-256 over the
// embedded build assets. See assets.AssetHash.
func AssetHash() string { return assets.AssetHash() }

// ImageTag returns the image tag for the inner sandbox: "app-sandbox:<hash>"
// or "app-sandbox:<hash>-nono". See assets.ImageTag.
func ImageTag(innerSandbox string) string { return assets.ImageTag(innerSandbox) }

// MaterializeBuildContext writes the embedded build assets under
// cacheDir/build/<hash>/ and returns that directory. See
// assets.MaterializeBuildContext.
func MaterializeBuildContext(cacheDir string) (string, error) {
	return assets.MaterializeBuildContext(cacheDir)
}

// nonoSuffix returns the "-nono" tag suffix for the nono inner sandbox.
func nonoSuffix(innerSandbox string) string {
	if innerSandbox == "nono" {
		return "-nono"
	}
	return ""
}

// EnsureImage makes sure the image for spec exists, building it from the
// materialized context when it is missing or spec.Build forces a rebuild, and
// returns the image tag ("app-sandbox:<hash>[-nono]"). The "latest"
// convenience tag is applied best-effort after a build, matching Rust's
// ensure_image.
func EnsureImage(a Adapter, spec *domain.RunSpec, cacheDir string, rep *BuildReporter) (string, error) {
	tag := ImageTag(spec.InnerSandbox)
	exists, err := a.ImageExists(tag)
	if err != nil {
		return "", err
	}
	if spec.Build || !exists {
		contextDir, err := MaterializeBuildContext(cacheDir)
		if err != nil {
			return "", err
		}
		installNono := "0"
		if spec.InnerSandbox == "nono" {
			installNono = "1"
		}
		buildArgs := map[string]string{"INSTALL_NONO": installNono}
		if rep != nil {
			if rep.Started != nil {
				rep.Started(tag)
			}
			outW := rep.Output
			if outW == nil {
				outW = io.Discard
			}
			if err := a.BuildImageStream(contextDir, tag, buildArgs, outW); err != nil {
				return "", err
			}
		} else {
			if err := a.BuildImage(contextDir, tag, buildArgs); err != nil {
				return "", err
			}
		}
		// Best-effort convenience tag (Rust: let _ = docker.tag_image).
		_ = a.TagImage(tag, assets.ImageRepo+":latest"+nonoSuffix(spec.InnerSandbox))
	}
	return tag, nil
}
