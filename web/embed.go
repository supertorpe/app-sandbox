//go:build embedui

// Package web exposes the built dashboard assets to the Go binary.
//
// The embedui build tag is set only by `make build` (the only tagged build
// target) and the root Dockerfile, after the dashboard has been built into
// web/dist. A plain `go build` or `go test` uses noembed.go instead, so no
// Node toolchain or generated assets are needed for the common case.
package web

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var distFS embed.FS

// FS returns the dashboard assets rooted at index.html and assets/.
func FS() fs.FS {
	sub, err := fs.Sub(distFS, "dist")
	if err != nil {
		panic("web: embedded dist: " + err.Error())
	}
	return sub
}
