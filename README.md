# app-sandbox

Run untrusted desktop applications (AppImage or generic Linux executables)
inside an isolated Docker container and view their GUI in your browser via
noVNC. No VNC client required.

It can monitor sandboxed process, file, and network activity and produce reports
to help inspect what an app did. It can also run with an inner `nono` sandbox
and with
alternative container runtimes (Kata / gVisor); see
[Alternative runtimes (Kata / gVisor)](#alternative-runtimes-kata--gvisor) for
details.

`app-sandbox` is a single Go binary with the dashboard UI embedded at build
time (`-tags embedui`).

![Screenshot](assets/screen.png)

## Quick start

Requirements:

- Docker (daemon running, current user able to run `docker`)
- A web browser
- Linux is the primary tested host; macOS/Windows release binaries are also
  built, but runtime behavior there depends on your Docker setup. When
  available, `xdg-open`/`gio open`/`open` is used to auto-open the URL.

```bash
make build                                   # Dockerized: web UI + Go binary
./bin/app-sandbox ./thirdpartyapp.AppImage
# [sandbox] Waiting for noVNC at http://127.0.0.1:<port>/
# Open: http://127.0.0.1:<port>/vnc.html?autoconnect=true&resize=remote&path=websockify
```

The browser opens automatically when a desktop opener is available; the
`Open:` line on stdout always carries the URL for headless sessions.

With no arguments — or with the explicit `gui` subcommand — the web
dashboard starts:

```bash
./bin/app-sandbox
# app-sandbox dashboard: http://127.0.0.1:43123/
```

Point a browser (or an SSH tunnel) at the printed URL; it is always printed
on stdout.

## CLI reference

```
Usage: app-sandbox [run] [options] <app> [-- <app-args...>]
       app-sandbox [run] [options] --shell
       app-sandbox list|ps
       app-sandbox logs <name> [--follow] [--tail N]
       app-sandbox open <name>
       app-sandbox stop <name>
       app-sandbox rm <name> [--force]
       app-sandbox inspect <name>
       app-sandbox doctor
       app-sandbox desktop-entry --print
       app-sandbox install-desktop|uninstall-desktop
```

Additional subcommands (same parser, same exit-code rules):

- `app-sandbox launch <config-name> [-- <app-args...>]` — run a named config
- `app-sandbox config list|show <name>|rm <name>` — named configs
- `app-sandbox gui` — explicit dashboard start, identical to no arguments
- `app-sandbox --help` / `--version`

**Exit codes:** `0` success, `1` runtime error, `2` usage/parse error
(validation failures print `[sandbox] <message>` and exit `1` unless the
message is usage-ish, in which case usage is printed and the exit code is `2`).

**`-web-addr host:port`** is a *leading* flag (before any subcommand) and is
valid only in dashboard mode — no arguments or `gui`. With any other
subcommand (or after one) it is a usage error (exit 2) naming the conflict,
so a typo'd flag never silently does nothing. Default is `127.0.0.1:0`
(loopback, ephemeral port).

Run options include: `--no-network`, `--network on|off`, `--share`,
`--share-ro`, `--share-mode`, `--input`, `--output`, `--profile`,
`--resolution`, `--dpi`, `--shm-size`, `--tmp-size`, `--memory`, `--cpus`,
`--pids-limit`, `--env`, `--env-file`, `--workdir`, `--docker-host`,
`--runtime`, `--inner-sandbox`, `--preset`, `--keep`, `--keep-on-failure`,
`--audit`, `--audit-report`, `--clipboard`, `--audio`, `--gpu` (warning only),
`--verbose`/`--diagnose`, `--build`, `--no-build`, `--port`, `--bind`,
`--name`, `--shell`.

Known subcommands are reserved. To run an app whose filename collides with a
subcommand, pass an explicit path such as `./list`.

### Named configs

```bash
app-sandbox config list
app-sandbox config show myapp
app-sandbox launch myapp
app-sandbox launch myapp -- --file /sandbox-input/sample.pdf
```

- Config name: `^[A-Za-z0-9][A-Za-z0-9._-]*$`, resolved only inside the
  configs directory.
- Saved as a resolved options snapshot; `preset` is provenance metadata, not
  re-applied at launch.
- `launch` accepts only `<config-name>` and optional trailing
  `-- <app-args...>` (no run-flag overrides).
- Trailing `--` args replace saved app args; shell targets reject trailing
  args.

### Presets

Presets are convenience shortcuts; explicit flags override them.

- `inspect`: `--no-network --keep-on-failure --pids-limit 256 --memory 2g --audit --shm-size 512m`
- `shell`: `--shell --keep-on-failure --shm-size 512m`
- `trusted`: `--shm-size 1g` (keeps baseline container hardening)

### Secrets / env vars

Configs may store env vars. Treat config files as sensitive:

- Config files are written with mode `0600`.
- The dashboard masks secret env values by default with explicit reveal.
- `config show` and `GET /api/configs/:name` redact env values by default
  (`<redacted>`); `?reveal=1` is the only API exception and is never logged.
- Secret values are never printed in logs, audit records (keys only),
  diagnose output or errors.

## Dashboard

`./bin/app-sandbox` (or `gui`) serves a single-page dashboard on loopback:

- **Launcher** — pick a named config or compose a run (all run options),
  with a side-effect-free **preview** that reports validation errors and the
  dangerous-condition **warnings** (`POST /api/runs/preview`) before anything
  starts.
- **Sessions** — running and past sessions; stop, open the noVNC URL, view
  streamed logs, inspect and remove containers. Pages poll (2 s cadence)
  while anything is active, so status flips are picked up without a refresh.
- **Images** — manage sandbox image profiles used by runs.
- **Doctor** — the same checks and exit-code semantics as `app-sandbox
  doctor`, rendered per line.

Launching returns `202 {id}` immediately; the Launcher **polls**
`GET /api/runs/:id` every 500 ms through
`launching → ready → finished|failed|detached`. Closing the browser tab
never kills a run. A run detail offers **Stop** and **Detach** for the run
itself.

The API applies no presets: `POST /api/runs` treats `preset` as provenance
metadata only — preset effects are applied by the dashboard at selection
time, so API callers must send the fully-resolved spec.

## Monitoring

app-sandbox can collect best-effort runtime evidence for a run and show a
host-owned report. Monitoring is bounded and explainable: it never blocks app
startup, and collection/analysis problems are reported as
warnings/partial/error coverage (not as fatal run errors).

- **Processes:** when monitoring is enabled (default), an in-container helper
  samples `/proc` to record process context (best-effort, bounded) and to
  attribute observed sockets to processes when possible. Disable with
  `--no-monitor` / `monitor: false`.
- **Network:** network activity is observed from the same process/socket
  evidence (no `NET_RAW` / `NET_BIND_SERVICE`, no host eBPF/Falco/Tracee path).
  Attribution is best-effort; short-lived connections/processes can be missed.
- **Filesystem:** opt-in with `--monitor-fs` (off by default). FS tracing uses
  `strace` and is only enabled when both `monitor` and `monitor_fs` are on;
  that mode adds `SYS_PTRACE` (reduced isolation), so treat it as an explicit
  diagnostic option.

Raw collector artifacts are written to the mounted monitor directory
(container-writable). The host finalizes them into an enriched report under a
host-controlled state path (`stateDir/monitor-reports/<container>.json`); the
API serves the host-owned report when present. Cmdline/secret values are
redacted before persistence (defense in depth), with bounded caps/truncation.
“No findings observed” does **not** mean “safe/clean” — read findings together
with coverage/status. See `docs/monitoring.md` for limits and schema details.

## Security caveats

Unchanged from the original:

- **Plain Docker shares the host kernel.** A kernel exploit can enable
  container escape. For higher-risk untrusted apps, prefer a stronger outer
  runtime such as gVisor (`--runtime runsc`) or Kata (`--runtime kata`). See
  [Why Docker isn't an AI-safe sandbox anymore...](https://www.nijho.lt/post/kernels-containers-vms/) and the independent-daemon setup guides below.
- **Network is enabled by default.** Use `--no-network` to reduce
  exfiltration risk.
- **App parent directory is readable.** Mounts the app's resolved parent
  directory read-only at `/sandbox/host-app:ro`.
- **Shares/inputs/outputs/profiles are trust boundaries.** RW mounts and
  persistent profiles can be modified/read by the sandboxed app.
- **noVNC binds to localhost by default (`127.0.0.1`).** No VNC password by
  default; local machine users are trusted.
- **Inner sandbox is defense-in-depth.** `--inner-sandbox nono` does not
  replace a stronger outer runtime boundary.
- **Resource limits are guardrails, not a hard boundary.** (Note: unlike the
  old README wording, `--pids-limit 0` is *rejected* by validation — the
  code is authoritative.)
- **Running unknown binaries is risky.** This tool reduces risk; it does not
  guarantee safety.

Default container hardening (defense in depth): ephemeral container with
explicit cleanup on exit (or preserved with `--keep` / `--keep-on-failure`),
`--security-opt no-new-privileges:true`, `--cap-drop ALL`,
`--tmpfs /tmp:rw,exec,nosuid,nodev,size=1g` (default; configurable), `--shm-size 512m` by default,
default `--pids-limit 512`, no `docker.sock` mount, no host home mount, app
parent mounted `:ro`, optional `--share` at `/sandbox-share`, `--input` at
`/sandbox-input/<basename>`, `--output` at `/sandbox-output`, `--profile`
persists HOME at `/sandbox-profile/home`, optional `--runtime` and
`--docker-host` (see below), and `--inner-sandbox nono` (Landlock+seccomp
inside the container).

## Alternative runtimes (Kata / gVisor)

app-sandbox can run containers on a non-default Docker daemon and/or with an
alternate OCI runtime (CLI: `--docker-host` / `--runtime`; dashboard: *Docker
host* / *Runtime*).

- **Kata (VM isolation):** use the runtime name registered in your Kata daemon
  (commonly `kata`) and point to its socket, e.g.
  `DOCKER_HOST=unix:///run/docker-kata.sock app-sandbox --runtime kata ...`
- **gVisor (userspace kernel):** the runtime name is the one registered in the
  daemon config (commonly `runsc`, not `gvisor`), e.g.
  `DOCKER_HOST=unix:///run/docker-gvisor.sock app-sandbox --runtime runsc ...`

For both, prefer a dedicated Docker daemon so your default Docker install is
untouched; the image must exist on the selected daemon (use the dashboard
*Build image* option or build with that daemon selected). Setup guides:
`docs/install-kata-independent-docker.md`,
`docs/install-gvisor-independent-docker.md`.

Dashboard and API behavior:

- **Origin/Host guard on `/api`.** Every `/api/*` request must carry a
  loopback `Host` (`127.0.0.1`, `localhost`, `::1`) and, when an `Origin`
  header is present, an origin whose host equals the request `Host`
  verbatim; anything else gets `403`. This blocks drive-by CSRF from other
  websites and DNS rebinding while leaving curl (no `Origin`), the embedded
  SPA and the Vite dev proxy (which forwards both headers unchanged)
  unaffected. Non-`/api` routes are untouched.
- **Process-exit detach semantics.** SIGINT/SIGTERM stops only the HTTP
  side: containers started by the dashboard keep running, `finalize`
  (cleanup/audit) does not run for them — `--keep`/audit guarantees apply
  only to runs the process itself completes — and the process prints
  `still running: <names>` so you can `app-sandbox stop <name>` later.
- **No-arguments behavior change.** No args always starts the dashboard on
  loopback (ephemeral port by default); no `DISPLAY`/`WAYLAND_DISPLAY` is
  required. Headless sessions use the printed URL over SSH tunneling.
- **`-web-addr` grammar.** Leading-only, dashboard-mode-only (see CLI
  reference); anything else is exit 2 naming the conflict.
- **Launching-phase Stop/Detach limitation.** While a run is `launching`
  (image build / readiness probe) it has no container name yet, so it is not
  tied to a session: session-level stop/logs/rm and `app-sandbox stop
  <name>` only become available once the container exists. The run detail's
  Stop/Detach buttons are shown as soon as the run is listed and the control
  is queued safely (a Stop issued during `launching` is applied as soon as
  the run starts supervising); otherwise wait for `ready` and use the session
  view. There is also a brief pre-container window where `/sessions/<name>`
  answers not-found until `docker ps` lists the container.

## Development

No host Go/Node toolchain is assumed — every build/test target runs in
Docker:

```bash
make image image-web   # build the toolchain images
make web               # pnpm install --frozen-lockfile && pnpm build (web/dist)
make build             # web + `go build -tags embedui` → bin/app-sandbox
make test              # go test ./... -race
make web-test          # vitest suite for the dashboard (web/)
make vet  make fmt  make fmt-check  make lint
make ci                # web + web-test + fmt-check + vet + test + build
make docker            # runtime image (multi-stage: web → embedui binary → slim)
make shell             # shell inside the build image
make clean
```

```bash
docker run --rm app-sandbox:latest --version   # stamped version inside the image
```

`make build` stamps `main.version` from `git describe`, `main.commit` and
`main.date`; `./bin/app-sandbox --version` prints them.

Frontend-only dev loop (host Node/pnpm):

```bash
./bin/app-sandbox -web-addr 127.0.0.1:3002   # backend for the dev proxy
make dev                                     # Vite on :5173 with hot reload
```

Vite serves the dashboard on `:5173` and proxies `/api` to
`http://127.0.0.1:3002` (override with `APP_SANDBOX_API=host:port`). The
guard compares the forwarded `Origin`/`Host` pair verbatim, so the proxy
must keep `changeOrigin` off (it is, by default).

## Manual smoke checklist

Run on a machine with Docker and a display/browser; results are recorded in
the task commit message (or explicitly deferred when unavailable):

1. `./bin/app-sandbox ./app.AppImage` — `Open:` line printed, noVNC URL
   loads, app visible.
2. `./bin/app-sandbox` — dashboard URL printed, launch from the Launcher,
   poll reaches `ready` with a noVNC link.
3. Sessions page / CLI: `list` (URL column populated), `logs`, `stop`, `rm`.
4. `./bin/app-sandbox run --preset inspect ./app.AppImage` — audit JSON
   written with `schemaVersion: 1`.
5. `./bin/app-sandbox run --keep-on-failure ./crashing-app` — container
   preserved after a nonzero exit.

## Files

- `cmd/app-sandbox/` — Go entry point: CLI parsing/dispatch, dashboard
  bootstrap
- `internal/` — domain, cli, config, docker, run, session, doctor, desktop,
  state, webserver packages
- `assets/` — sandbox image assets (Dockerfile, entrypoint.sh, system.jwmrc),
  embedded via `go:embed`; the image tag is the first 12 hex chars of their
  sha256
- `web/` — SolidJS + Vite dashboard (built first by `make web`, embedded by
  `make build`)
- `Makefile`, `Dockerfile` (runtime image for `make docker`),
  `Dockerfile.build`, `Dockerfile.build.web` — Dockerized build contract
- `docs/` — specs, plans, background docs
