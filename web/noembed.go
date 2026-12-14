//go:build !embedui

package web

import "io/fs"

// FS reports that no dashboard was embedded into this binary. The gateway
// then keeps its API-only behavior (unknown paths return JSON 404s).
func FS() fs.FS { return nil }
