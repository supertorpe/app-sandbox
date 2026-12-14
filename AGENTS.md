# AGENTS.md

## Build & test

- Use the Makefile targets; they run Go/Node inside Docker (`app-sandbox-build` / `app-sandbox-build-web`), no host toolchain required.
- `make build` builds the embedded UI + Go binary to `bin/app-sandbox`.
- `make web-test` runs the frontend tests (Vitest).
- `make ci` is the full gate: web build, web tests, gofmt check, vet, Go tests (`-race`), and binary build.

## Project layout

- `cmd/app-sandbox/` — CLI entrypoint/dispatch.
- `internal/` — Go packages (`docker` adapter + run args, `run` supervised execution, `domain` spec/validation, `webserver` API/run manager, `session`, `config`, `imageprofile`, etc.).
- `web/` — SolidJS dashboard (Vite); built assets are embedded via `web/embed.go`.
- `assets/` — container entrypoint/scripts baked into the runtime image.
- `docs/` — runtime/security/setup docs.

## Runtime / daemon notes

- `--docker-host` / spec `docker_host` selects the Docker daemon (empty = default daemon/env). `--runtime` selects the OCI runtime registered on that daemon.
- Kata: daemon socket is typically `unix:///run/docker-kata.sock`, runtime name `kata` (see `docs/install-kata-independent-docker.md`).
- gVisor: daemon socket is typically `unix:///run/docker-gvisor.sock`, runtime name is `runsc` (not `gvisor`) as registered in the gVisor daemon config (see `docs/install-gvisor-independent-docker.md`).
- The image must exist on the selected daemon; use the dashboard *Build image* option or build against that daemon.
- The Docker adapter must apply `DOCKER_HOST` to every docker invocation (build/run/inspect/port/logs/etc.); per-run execution uses the run’s selected daemon.
