package docker

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"app-sandbox/assets"
	"app-sandbox/internal/domain"
	"app-sandbox/internal/imageprofile"
)

const profileImageRepo = "app-sandbox-img"

// BuildReporter is optional build instrumentation. Nil means "no live
// reporting"; the previous capture/stdout behavior applies.
type BuildReporter struct {
	// Started is called once, immediately before docker build.
	Started func(imageTag string)
	// Output receives live combined build output; nil is treated as io.Discard.
	Output io.Writer
}

// ValidateDockerfileContract checks that a profile Dockerfile preserves the
// sandbox runtime contract. It is a guard against accidental breakage, not a
// security boundary.
func ValidateDockerfileContract(dockerfile string) error {
	var hasCopyEntrypoint, hasCopyJwmrc, hasEntrypoint, hasUserSandbox bool
	for _, raw := range strings.Split(dockerfile, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		upper := strings.ToUpper(line)
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		inst := strings.ToUpper(fields[0])
		switch inst {
		case "COPY", "ADD":
			// Accept COPY entrypoint.sh ... and COPY --chown=... entrypoint.sh ...
			if containsArgToken(fields, "entrypoint.sh") {
				hasCopyEntrypoint = true
			}
			if containsArgToken(fields, "system.jwmrc") {
				hasCopyJwmrc = true
			}
		case "ENTRYPOINT":
			if strings.Contains(line, "sandbox-entrypoint.sh") {
				hasEntrypoint = true
			} else {
				// ENTRYPOINT present but not invoking the sandbox entrypoint.
				// Mark seen so we can emit a specific error.
				hasEntrypoint = false
				// detect any ENTRYPOINT at all
				if strings.HasPrefix(upper, "ENTRYPOINT") {
					// keep hasEntrypoint false but remember there was one; handled below
				}
			}
		case "USER":
			if len(fields) >= 2 && fields[1] == "sandbox" {
				hasUserSandbox = true
			}
		}
	}
	// Second pass for ENTRYPOINT presence (any) to give a clearer error.
	hasAnyEntrypoint := false
	for _, raw := range strings.Split(dockerfile, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if strings.ToUpper(fields[0]) == "ENTRYPOINT" {
			hasAnyEntrypoint = true
			if strings.Contains(line, "sandbox-entrypoint.sh") {
				hasEntrypoint = true
			}
		}
	}

	if !hasCopyEntrypoint {
		return fmt.Errorf("dockerfile contract: missing required COPY of entrypoint.sh")
	}
	if !hasCopyJwmrc {
		return fmt.Errorf("dockerfile contract: missing required COPY of system.jwmrc")
	}
	if !hasAnyEntrypoint {
		return fmt.Errorf("dockerfile contract: missing required ENTRYPOINT invoking sandbox-entrypoint.sh")
	}
	if !hasEntrypoint {
		return fmt.Errorf("dockerfile contract: ENTRYPOINT must invoke sandbox-entrypoint.sh")
	}
	if !hasUserSandbox {
		return fmt.Errorf("dockerfile contract: missing required USER sandbox")
	}
	return nil
}

func containsArgToken(fields []string, needle string) bool {
	for _, f := range fields[1:] {
		tok := strings.Trim(strings.TrimSpace(f), "\"'")
		if tok == "" {
			continue
		}
		if tok == needle || filepath.Base(tok) == needle {
			return true
		}
	}
	return false
}

// ProfileImageTag returns the content-addressed image tag for a named profile.
// The hash covers the profile Dockerfile plus the embedded entrypoint and
// system.jwmrc bytes. Name is normalized to lower-case.
func ProfileImageTag(name, dockerfile, innerSandbox string) string {
	safe := strings.ToLower(strings.TrimSpace(name))
	sum := profileHash(dockerfile)
	suffix := ""
	if innerSandbox == "nono" {
		suffix = "-nono"
	}
	return profileImageRepo + ":" + safe + "-" + sum + suffix
}

func profileHash(dockerfile string) string {
	h := sha256.New()
	h.Write([]byte(dockerfile))
	h.Write([]byte(assets.Entrypoint))
	h.Write([]byte(assets.SystemJWMRC))
	h.Write([]byte(assets.MonitorHelper))
	return hex.EncodeToString(h.Sum(nil))[:12]
}

// ProfileBuildContextDir returns the deterministic build context directory for a
// profile image (under cacheDir). It is content-addressed so edits produce a new
// context without clobbering an older one.
func ProfileBuildContextDir(cacheDir, name, dockerfile string) string {
	safe := strings.ToLower(strings.TrimSpace(name))
	return filepath.Join(cacheDir, "image-build", safe+"-"+profileHash(dockerfile))
}

// MaterializeProfileBuildContext writes the profile Dockerfile and the embedded
// entrypoint/system.jwmrc into a content-addressed directory under cacheDir and
// returns that directory.
func MaterializeProfileBuildContext(cacheDir, name, dockerfile string) (string, error) {
	dir := ProfileBuildContextDir(cacheDir, name, dockerfile)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("creating %s: %w", dir, err)
	}
	files := []struct {
		name string
		data string
		mode os.FileMode
	}{
		{"Dockerfile", dockerfile, 0o644},
		{"entrypoint.sh", assets.Entrypoint, 0o755},
		{"system.jwmrc", assets.SystemJWMRC, 0o644},
		{"monitor-helper.py", assets.MonitorHelper, 0o755},
	}
	for _, f := range files {
		path := filepath.Join(dir, f.name)
		if err := os.WriteFile(path, []byte(f.data), f.mode); err != nil {
			return "", fmt.Errorf("writing %s: %w", path, err)
		}
		if err := os.Chmod(path, f.mode); err != nil {
			return "", fmt.Errorf("chmod %#o %s: %w", f.mode, path, err)
		}
	}
	return dir, nil
}

// EnsureProfileImage ensures the named image profile is built and returns its
// tag and any captured build output. When the image already exists and
// forceBuild is false, no build is performed and output is empty.
func EnsureProfileImage(a Adapter, store *imageprofile.Store, cacheDir, name, innerSandbox string, forceBuild bool, rep *BuildReporter) (string, string, error) {
	prof, err := store.Load(name)
	if err != nil {
		return "", "", err
	}
	if err := ValidateDockerfileContract(prof.Dockerfile); err != nil {
		return "", "", err
	}
	tag := ProfileImageTag(prof.Name, prof.Dockerfile, innerSandbox)
	exists, err := a.ImageExists(tag)
	if err != nil {
		return "", "", err
	}
	var output string
	if forceBuild || !exists {
		contextDir, err := MaterializeProfileBuildContext(cacheDir, prof.Name, prof.Dockerfile)
		if err != nil {
			return "", "", err
		}
		installNono := "0"
		if innerSandbox == "nono" {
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
			var tail bytes.Buffer
			mw := io.MultiWriter(outW, &tail)
			err = a.BuildImageStream(contextDir, tag, buildArgs, mw)
			output = tailString(tail.String(), 256*1024)
		} else {
			out, buildErr := a.BuildImageCapture(contextDir, tag, buildArgs, 256*1024)
			output = out
			err = buildErr
		}
		if err != nil {
			return "", output, err
		}
		// Best-effort convenience tag.
		_ = a.TagImage(tag, profileImageRepo+":"+strings.ToLower(strings.TrimSpace(prof.Name))+"-latest"+nonoSuffix(innerSandbox))

		// Post-build contract check: the built image must expose the sandbox entrypoint.
		ep, err := a.ImageEntrypoint(tag)
		if err != nil {
			return "", output, fmt.Errorf("verifying built image entrypoint: %w", err)
		}
		if !strings.Contains(ep, "sandbox-entrypoint.sh") {
			return "", output, fmt.Errorf("built image entrypoint does not invoke sandbox-entrypoint.sh: %s", ep)
		}
	}
	return tag, output, nil
}

// ResolveImage resolves the docker image tag for the given run spec. When the
// spec has no custom image, it delegates to the built-in EnsureImage.
func ResolveImage(a Adapter, store *imageprofile.Store, spec *domain.RunSpec, cacheDir string, rep *BuildReporter) (string, error) {
	name := domain.NormalizeImageName(spec.Image)
	if name == nil {
		return EnsureImage(a, spec, cacheDir, rep)
	}
	tag, out, err := EnsureProfileImage(a, store, cacheDir, *name, spec.InnerSandbox, spec.Build, rep)
	if err != nil {
		if strings.TrimSpace(out) != "" {
			return "", fmt.Errorf("%w\n%s", err, out)
		}
		return "", err
	}
	return tag, nil
}
