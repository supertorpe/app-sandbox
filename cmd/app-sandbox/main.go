// Command app-sandbox is the main CLI entry point for the application.
package main

import (
	"fmt"
	"os"
)

// Stamped by the Makefile via -X main.version/commit/date; the defaults keep
// plain `go run` and tests useful without a build contract.
var (
	version = "dev"
	commit  = "none"
	date    = "unknown"
)

func versionLine(goVersion string) string {
	return fmt.Sprintf("app-sandbox %s commit=%s date=%s go=%s", version, commit, date, goVersion)
}

func main() {
	os.Exit(runCLI(os.Args[1:]))
}
