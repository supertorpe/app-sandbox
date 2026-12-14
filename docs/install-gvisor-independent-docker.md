# Install gVisor with an independent Docker daemon

This guide describes how to run gVisor (`runsc`) via a **separate, dedicated Docker daemon** so your existing Docker installation (daemon, containerd, images, containers, volumes, networks, default context) is **not** modified.

> **Important:** Read all steps before running anything. Review every command. This guide is a template — verify paths and flags against your Linux distribution, Docker/`containerd` versions, and the [official gVisor installation docs](https://gvisor.dev/docs/user_guide/install/).

## 0) Safety rules

- Do **not** modify `/etc/docker/daemon.json` of the existing Docker.
- Do **not** restart or reload the existing Docker daemon.
- Do **not** change the existing `containerd` service/config/state used by your current Docker.
- Do **not** change the default Docker context except by creating an additional context (optional) and being explicit.
- Do **not** share containerd state or Docker storage directories between the existing stack and the gVisor stack.
- Do **not** remove, recreate, migrate, or modify existing containers, images, networks, or volumes.
- Do **not** set the `runsc` runtime as the default runtime on the gVisor daemon unless you explicitly want that; prefer selecting it per run with `--runtime=runsc`.
- Make all changes reversible.

## 1) Inspect the existing system (do this first)

Record (do not change):

```bash
uname -a
cat /etc/os-release
docker --version
docker info | sed -n '1,60p'
containerd --version 2>&1 | sed -n '1,5p'
```

Confirm you know:

- Which `dockerd`/`containerd` packages and versions are installed.
- That your existing Docker is healthy and you have a way back to it (default context/socket unchanged).

gVisor notes (high level): `runsc` implements much of the Linux userland/kernel surface in userspace (Sentry) and talks to the host through a limited, filtered set of syscalls in typical setups. Unlike Kata, gVisor does **not** require KVM for its default operating modes on most setups, but you should still follow official docs for platform support and any performance/security tuning. It can still have compatibility gaps for some workloads.

## 2) Install gVisor (`runsc`) and the containerd shim (official method)

Follow the official guide: **https://gvisor.dev/docs/user_guide/install/**

Common outcomes you need:

- `runsc` installed at a known path (commonly `/usr/local/bin/runsc` or packaged under `/usr/bin/runsc` depending on method).
- The **containerd shim for runsc** installed/configured as required by your containerd/Docker integration path (some guides install packages that wire this up; verify paths).
- Optional but useful: verify `runsc` runs, e.g. `runsc --version` (exact command per docs).

Example checks (adjust paths):

```bash
command -v runsc
runsc --version 2>&1 | sed -n '1,5p'
```

If you use an alternative install path, record it (you will put it in the gVisor Docker’s `daemon.json`).

## 3) Recommended directory and socket layout (separate from existing Docker)

**Do not** reuse existing paths.

| Purpose | Suggested path |
|--------|-----------------|
| Docker config (gVisor daemon) | `/etc/docker-gvisor` |
| Docker data root (gVisor daemon) | `/var/lib/docker-gvisor` |
| Docker socket (gVisor daemon) | `/run/docker-gvisor.sock` |
| containerd config (gVisor) | `/etc/containerd-gvisor/config.toml` |
| containerd state (gVisor) | `/run/containerd-gvisor` |
| containerd root (gVisor) | `/var/lib/containerd-gvisor` |
| containerd socket (gVisor) | `/run/containerd-gvisor/containerd.sock` (common) |

Create directories:

```bash
sudo mkdir -p /etc/docker-gvisor /var/lib/docker-gvisor
sudo mkdir -p /etc/containerd-gvisor /var/lib/containerd-gvisor /run/containerd-gvisor
```

## 4) Create an independent containerd instance for the gVisor Docker daemon

### 4.1 Generate a base config (then edit carefully)

```bash
sudo containerd config default | sudo tee /etc/containerd-gvisor/config.toml >/dev/null
```

Edit `/etc/containerd-gvisor/config.toml` so **only this instance** uses gVisor paths:

- Set `root` to `/var/lib/containerd-gvisor` and `state` to `/run/containerd-gvisor` (confirm exact keys for your containerd version).
- Ensure the gRPC/socket address is configured for this instance (commonly resulting in `/run/containerd-gvisor/containerd.sock`) and does not conflict with the system containerd.
- Register/configure the **runsc** runtime/shim in this containerd config as required by gVisor’s documentation for your containerd version (the exact TOML differs across containerd releases). Apply changes **only** to `/etc/containerd-gvisor/config.toml`.
- Do **not** point at `/var/lib/containerd`, `/run/containerd`, or any paths used by the existing containerd/Docker.

### 4.2 Systemd unit for `containerd-gvisor` (example)

Create `/etc/systemd/system/containerd-gvisor.service` (adjust binary path if different):

```ini
[Unit]
Description=containerd (gVisor dedicated)
Documentation=https://containerd.io
After=network.target

[Service]
Type=notify
ExecStart=/usr/bin/containerd --config /etc/containerd-gvisor/config.toml
Restart=always
RestartSec=5
LimitNOFILE=1048576
LimitNPROC=infinity
LimitCORE=infinity
TasksMax=infinity
OOMScoreAdjust=-999

[Install]
WantedBy=multi-user.target
```

Then:

```bash
sudo systemctl daemon-reload
sudo systemctl enable --now containerd-gvisor.service
sudo systemctl status containerd-gvisor.service --no-pager
```

Verify the expected socket/path exists per your config. **Do not** modify or disable the existing `containerd.service`.

## 5) Configure an independent Docker daemon (`dockerd`) for gVisor

### 5.1 `daemon.json`

Create `/etc/docker-gvisor/daemon.json`. Example (adjust `path` to where `runsc` is installed):

```json
{
  "data-root": "/var/lib/docker-gvisor",
  "exec-root": "/run/docker-gvisor",
  "containerd": "/run/containerd-gvisor/containerd.sock",
  "runtimes": {
    "runsc": {
      "path": "/usr/local/bin/runsc"
    }
  }
}
```

Notes:

- If your `runsc` is at `/usr/bin/runsc`, set `"path": "/usr/bin/runsc"`.
- **Always set `exec-root` to a gVisor-specific directory.** It defaults to `/var/run/docker`, which the system daemon already uses. Both daemons would then bind the same `/var/run/docker/oci-hook.sock`; the one that starts last replaces the socket of the other, and `docker build` on the affected daemon fails with `error running prestart hook #0 ... no hook registered for container <id>`.
- Some setups require additional `runsc` flags via runtime options; follow gVisor/docs if you need non-default behavior (e.g. platform selection). Only add what you need.
- Do **not** edit the existing `/etc/docker/daemon.json`.
- Do **not** set `runsc` as default runtime unless intended; use `--runtime=runsc` explicitly.

### 5.2 Systemd unit for `docker-gvisor` (example)

Create `/etc/systemd/system/docker-gvisor.service` separately from `docker.service`. A common approach is to copy the distro’s `docker.service` as a template and edit carefully:

```bash
sudo cp /lib/systemd/system/docker.service /etc/systemd/system/docker-gvisor.service 2>/dev/null || true
sudo $EDITOR /etc/systemd/system/docker-gvisor.service
```

Key changes (conceptual):

- `Description=` e.g. `Docker Engine (gVisor dedicated)`.
- `ExecStart=` must use:
  - `--config-file=/etc/docker-gvisor/daemon.json`
  - `--pidfile /run/docker-gvisor.pid` (avoids conflicts with the default `/var/run/docker.pid` used by the system Docker)
  - `-H unix:///run/docker-gvisor.sock` (listen only on this socket; merge carefully with distro templates that may use `-H fd://`)
  - `--exec-root=/run/docker-gvisor` **only if** you did not set `"exec-root"` in `daemon.json`; do not set it in both places with different values
- Add ordering such as `After=containerd-gvisor.service` and `Requires=containerd-gvisor.service` (or `Wants=`) as appropriate.

Example `ExecStart` shape (verify against your system):

```
ExecStart=/usr/bin/dockerd --config-file=/etc/docker-gvisor/daemon.json --pidfile /run/docker-gvisor.pid -H unix:///run/docker-gvisor.sock
```

Then:

```bash
sudo systemctl daemon-reload
sudo systemctl enable --now docker-gvisor.service
sudo systemctl status docker-gvisor.service --no-pager
```

Verify:

```bash
ls -l /run/docker-gvisor.sock
ls -l /run/docker-gvisor/oci-hook.sock
```

With both daemons running, each must own a **different** hook socket:

```bash
sudo ss -xl | grep oci-hook
# /var/run/docker/oci-hook.sock        <- system docker
# /run/docker-gvisor/oci-hook.sock     <- docker-gvisor
```

If both listeners show `/var/run/docker/oci-hook.sock`, `exec-root` is not isolated and `docker build` will fail with `error running prestart hook #0 ... no hook registered for container <id>`.

**Do not** stop, disable, or reconfigure the existing `docker.service`.

## 6) Optional: separate Docker CLI context

```bash
docker context create gvisor --docker "host=unix:///run/docker-gvisor.sock"
docker context ls
```

Use explicitly:

```bash
docker --context gvisor info
# ...
# docker context use default
```

Or use `DOCKER_HOST=unix:///run/docker-gvisor.sock` per command/session.

## 7) Verification tests (gVisor daemon only)

1. **Daemon info:**

   ```bash
   docker --context gvisor version
   docker --context gvisor info | sed -n '1,120p'
   ```

2. **Run with gVisor runtime:**

   ```bash
   docker --context gvisor run --rm --runtime=runsc alpine uname -a
   docker --context gvisor run --rm --runtime=runsc alpine cat /etc/os-release | sed -n '1,5p'
   ```

   Compare behavior/strings to a normal `runc` run on your default Docker if helpful; `uname -a` output comes from the gVisor user/kernel emulation layer (not the same as the host kernel in the same way a VM guest does, but it is sandboxed differently than runc).

3. **Smoke test:**

   ```bash
   docker --context gvisor run --rm --runtime=runsc --memory=256m --cpus=1 alpine sh -c 'echo ok'
   ```

4. **Confirm existing Docker unchanged:**

   ```bash
   docker context use default
   docker ps
   docker info | sed -n '1,40p'
   ```

Logs if issues:

```bash
sudo journalctl -u containerd-gvisor -e --no-pager | tail -120
sudo journalctl -u docker-gvisor -e --no-pager | tail -120
```

## 8) Images (no shared storage dirs)

Do **not** share Docker data directories between daemons. Options:

- Pull separately into the gVisor daemon: `docker --context gvisor pull ...`
- `docker save <img> | docker --context gvisor load`
- Use a shared/private registry if frequent

## 9) Using this with app-sandbox

`app-sandbox` uses the `docker` CLI and respects the environment/context:

```bash
DOCKER_HOST=unix:///run/docker-gvisor.sock app-sandbox --runtime runsc ...
```

(or `DOCKER_CONTEXT=gvisor`). Ensure the runtime name (`runsc`) matches what you registered in `/etc/docker-gvisor/daemon.json`. Note gVisor compatibility/performance characteristics differ from runc and from Kata (see project docs).

## 10) Reversibility / cleanup

Disable and remove only the gVisor-specific units/files you created:

```bash
sudo systemctl disable --now docker-gvisor.service 2>&1 | sed -n '1,40p'
sudo systemctl disable --now containerd-gvisor.service 2>&1 | sed -n '1,40p'
sudo rm -f /etc/systemd/system/docker-gvisor.service /etc/systemd/system/containerd-gvisor.service
sudo systemctl daemon-reload
# Optional: remove gVisor-only data/config (destroys that daemon’s containers/images/volumes)
# sudo rm -rf /etc/docker-gvisor /var/lib/docker-gvisor /etc/containerd-gvisor /var/lib/containerd-gvisor /run/containerd-gvisor
docker context rm gvisor 2>&1 | sed -n '1,20p'
```

Do **not** remove or change your existing `/etc/docker`, `/var/lib/docker`, `docker.service`, or the system `containerd.service` used by your original Docker.

## 11) References

- gVisor: https://gvisor.dev/docs/
- Install guide: https://gvisor.dev/docs/user_guide/install/
