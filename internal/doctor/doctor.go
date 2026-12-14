// Package doctor ports the Rust doctor module: an environment report over the
// docker adapter and XDG paths, plus the CLI runner that prints it to stderr.
package doctor

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"app-sandbox/internal/docker"
	"app-sandbox/internal/state"
)

// Report runs every doctor check and returns the report text plus whether no
// issues were found. Image presence and /dev/kvm are informational only; only
// docker, the daemon, the cache and (implicitly) a clean run flip ok.
func Report(a docker.Adapter, p state.Paths) (string, bool) {
	ok := true
	var b strings.Builder
	line := func(s string) {
		b.WriteString(s)
		b.WriteByte('\n')
	}

	if commandExists("docker") {
		line("[sandbox] docker: ok")
		if err := a.Info(); err == nil {
			line("[sandbox] docker daemon: ok")
		} else {
			line("[sandbox] docker daemon: unreachable")
			ok = false
		}
	} else {
		line("[sandbox] docker: missing")
		ok = false
	}

	if commandExists("xdg-open") || commandExists("gio") || commandExists("open") {
		line("[sandbox] browser opener: ok")
	} else {
		line("[sandbox] browser opener: missing (URL will still be printed)")
	}

	cache := p.CacheDir()
	if err := os.MkdirAll(cache, 0o755); err == nil {
		test := filepath.Join(cache, ".write-test")
		if err := os.WriteFile(test, []byte("ok"), 0o644); err == nil {
			_ = os.Remove(test)
			line(fmt.Sprintf("[sandbox] cache writable: ok (%s)", cache))
		} else {
			line(fmt.Sprintf("[sandbox] cache writable: failed (%s)", cache))
			ok = false
		}
	} else {
		line(fmt.Sprintf("[sandbox] cache writable: failed (%s)", cache))
		ok = false
	}

	// Both suffixes: the plain image and the -nono inner sandbox (info only,
	// like Rust).
	for _, inner := range []string{"", "nono"} {
		tag := docker.ImageTag(inner)
		present, err := a.ImageExists(tag)
		if err != nil {
			present = false
		}
		if present {
			line(fmt.Sprintf("[sandbox] image: present (%s)", tag))
		} else {
			line(fmt.Sprintf("[sandbox] image: not present (%s)", tag))
		}
	}

	if _, err := os.Stat("/dev/kvm"); err == nil {
		line("[sandbox] kvm: present (info only)")
	} else {
		line("[sandbox] kvm: not present (info only)")
	}
	if !ok {
		b.WriteString("[sandbox] doctor: issues found\n")
	}
	return b.String(), ok
}

// Run prints the report to stderr and returns 0 (clean) or 1 (issues found).
func Run(a docker.Adapter, p state.Paths) int {
	text, _ := Report(a, p)
	fmt.Fprint(os.Stderr, text)
	if strings.Contains(text, "issues found") {
		return 1
	}
	return 0
}

// commandExists reports whether cmd is a regular file in PATH (Rust checks
// is_file, not the executable bit).
func commandExists(cmd string) bool {
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if fi, err := os.Stat(filepath.Join(dir, cmd)); err == nil && fi.Mode().IsRegular() {
			return true
		}
	}
	return false
}
