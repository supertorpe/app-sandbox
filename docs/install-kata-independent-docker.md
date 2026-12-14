# Install Kata Containers with an independent Docker daemon

This guide describes how to run Kata Containers via a **separate, dedicated Docker daemon** so your existing Docker installation (daemon, containerd, images, containers, volumes, networks, default context) is **not** modified.

> **Important:** Read all steps before running anything. Explain and review every command.

## Assumptions / observed baseline (example from a real setup)

The following was observed on a reference host (adjust to your machine):

- OS/kernel: `Linux ... 7.0.0-44-generic ... x86_64` (Ubuntu-like kernel string in that example).
- CPU: x86_64 with Intel VT-x (`vmx`), KVM present (`/dev/kvm`, group `kvm`), modules `kvm_intel`/`kvm` loaded.
- User running Docker/Kata operations may be in the `docker` group but **not** in `kvm` (add to `kvm` and re-login).
- Kata runtime-rs was installed under `/opt/kata` in that setup:
  - Shim: `/opt/kata/runtime-rs/bin/containerd-shim-kata-v2`
  - QEMU runtime-rs config (example): `/opt/kata/share/defaults/kata-containers/runtime-rs/configuration-qemu-runtime-rs.toml` (other variants like `configuration-qemu-se-runtime-rs.toml`, `configuration-qemu-snp-runtime-rs.toml`, etc. may also exist).

If you are inside a VM, you must have **nested virtualization / KVM passthrough** enabled by the hypervisor. Use Kata’s `kata-check` after installation.

## 0) Safety rules

- Do **not** modify `/etc/docker/daemon.json` of the existing Docker.
- Do **not** restart or reload the existing Docker daemon.
- Do **not** change the existing `containerd` service/config/state used by your current Docker.
- Do **not** change the default Docker context as part of “installing Kata” except by creating an additional context (optional) and being explicit.
- Do **not** share containerd state or Docker storage directories between the existing stack and the Kata stack.
- Do **not** remove, recreate, migrate, or modify existing containers/images/networks/volumes.
- Prefer **runtime-rs** (current recommended direction in the Kata ecosystem per the evaluation doc) with QEMU/KVM as the first hypervisor to validate, unless you have a specific reason otherwise.
- Make all changes reversible.

## 1) Prepare the environment

### 1.1 Verify virtualization and KVM

```bash
grep -E -o '(vmx|svm)' /proc/cpuinfo | sort -u
ls -l /dev/kvm
lsmod | grep kvm
uname -a
lscpu
```

You want CPU flags indicating VT-x/AMD-V, a usable `/dev/kvm`, and loaded KVM modules. If missing, fix BIOS/UEFI virtualization, kernel modules, or nested virt first (see Kata prerequisites).

### 1.2 Grant KVM access

Example (replace `johnsmith` with your user):

```bash
sudo usermod -aG kvm johnsmith
```

Log out and back in (or start a new login shell), then verify:

```bash
groups
```

Ensure `kvm` appears. Without this, Kata/QEMU typically cannot use `/dev/kvm` properly.

### 1.3 (Recommended) Use Kata diagnostics after install

After installing Kata, run Kata’s diagnostic tools (e.g. `kata-check`) per official docs to validate host readiness.

### 1.4 Recommended directory and socket layout (separate from existing Docker)

**Do not** reuse existing paths.

Existing (untouched): e.g. socket `/var/run/docker.sock`, storage `/var/lib/docker`, config `/etc/docker`, and the system containerd used by that Docker.

**Kata-dedicated (new), suggested:**

| Purpose | Suggested path |
|--------|-----------------|
| Docker config (Kata daemon) | `/etc/docker-kata` |
| Docker data root (Kata daemon) | `/var/lib/docker-kata` |
| Docker socket (Kata daemon) | `/run/docker-kata.sock` |
| containerd config (Kata) | `/etc/containerd-kata/config.toml` |
| containerd state (Kata) | `/run/containerd-kata` |
| containerd root (Kata) | `/var/lib/containerd-kata` |
| containerd socket (Kata) | `/run/containerd-kata/containerd.sock` (common) |

Adjust names/paths if needed, but they must not overlap with the existing installation.

## 2) Install Kata Containers (runtime-rs) in an independent location

Follow official documentation (authoritative for your distro):

- https://github.com/kata-containers/kata-containers/blob/main/docs/installation.md
- https://github.com/kata-containers/kata-containers/blob/main/docs/prerequisites.md
- https://github.com/kata-containers/kata-containers/blob/main/docs/hypervisors.md

Guidance:

- Prefer **runtime-rs** where supported by your chosen Kata release/install method.
- Install into an **independent location** (e.g. under `/opt/kata/...`) so you do not overwrite system Docker/containerd binaries used by the existing setup.
- Start with **QEMU/KVM** hypervisor integration unless you have a specific need.
- Record the installed paths you will need, for example:
  - `containerd-shim-kata-v2` (often under an install prefix such as `/opt/kata/.../bin/`)
  - runtime-rs QEMU configuration TOML (example pattern: `/opt/kata/share/defaults/kata-containers/runtime-rs/configuration-qemu-runtime-rs.toml` — verify on your system)

Example discovery (paths will vary):

```bash
ls -la /opt/kata/runtime-rs/bin/containerd-shim-kata-v2 2>&1 | sed -n '1,2p'
find /opt/kata -path "*runtime-rs*configuration*qemu*toml" 2>&1 | sed -n '1,20p'
```

## 3) Create an independent containerd instance for the Kata Docker daemon

### 3.1 Directories

```bash
sudo mkdir -p /etc/containerd-kata
sudo mkdir -p /var/lib/containerd-kata
sudo mkdir -p /run/containerd-kata
```

### 3.2 Generate a base config (then edit carefully)

```bash
sudo containerd config default | sudo tee /etc/containerd-kata/config.toml >/dev/null
```

Edit `/etc/containerd-kata/config.toml` so that **only this instance** uses Kata paths and does not touch existing containerd state:

- Set `root` to `/var/lib/containerd-kata` and `state` to `/run/containerd-kata` (confirm key names for your containerd version in the generated file).
- Set `[plugins.'io.containerd.server.v1.grpc'].address = '/run/containerd-kata/containerd.sock'` (common). **Important:** set `[plugins.'io.containerd.server.v1.ttrpc'].address` to a Kata-specific path such as `/run/containerd-kata/containerd.sock.ttrpc` (the default generated config may point to the system path `/run/containerd/containerd.sock.ttrpc`, which will conflict).
- The generated config may include `imports = ['/etc/containerd-kata/conf.d/*.toml']` while that directory does not exist; either create `/etc/containerd-kata/conf.d` or remove that `imports` line to avoid warnings. A worked example fix is in `docs/containerd-kata.config.toml.fixed` in this repo.
- **Register the Kata shim/runtime (runtime-rs)** for this containerd if required by your setup (exact TOML depends on containerd version and Kata packaging). Often the dedicated dockerd’s `daemon.json` `runtimes` entry (with `runtimeType` pointing to `containerd-shim-kata-v2` and `options.ConfigPath` to the runtime-rs QEMU TOML) is sufficient; still follow Kata’s current docs and apply changes **only** to `/etc/containerd-kata/config.toml`.
- Do **not** point this config at `/var/lib/containerd`, `/run/containerd`, or any paths used by the existing containerd.

### 3.3 Systemd unit for `containerd-kata` (example)

Create `/etc/systemd/system/containerd-kata.service`. Example skeleton (verify `ExecStart` path and options for your system):

```ini
[Unit]
Description=containerd (Kata dedicated)
Documentation=https://containerd.io
After=network.target

[Service]
Type=notify
ExecStart=/usr/bin/containerd --config /etc/containerd-kata/config.toml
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
sudo systemctl enable --now containerd-kata.service
sudo systemctl status containerd-kata.service --no-pager
```

Verify the expected socket/path exists according to your config (e.g. under `/run/containerd-kata/`). **Do not** modify or disable the existing `containerd.service`.

## 4) Configure an independent Docker daemon (`dockerd`) for Kata

### 4.1 Directories and config

```bash
sudo mkdir -p /etc/docker-kata
sudo mkdir -p /var/lib/docker-kata
```

Create `/etc/docker-kata/daemon.json`. Example (adapt paths to your Kata install and containerd socket):

```json
{
  "data-root": "/var/lib/docker-kata",
  "exec-root": "/run/docker-kata",
  "containerd": "/run/containerd-kata/containerd.sock",
  "runtimes": {
    "kata": {
      "runtimeType": "/opt/kata/runtime-rs/bin/containerd-shim-kata-v2",
      "options": {
        "ConfigPath": "/opt/kata/share/defaults/kata-containers/runtime-rs/configuration-qemu-runtime-rs.toml"
      }
    }
  }
}
```

Notes:

- Replace `runtimeType` and `ConfigPath` with the **actual** paths from your Kata installation (in the tested setup they were under `/opt/kata/...` as listed above).
- **Always set `exec-root` to a Kata-specific directory.** It defaults to `/var/run/docker`, which the system daemon already uses. Both daemons would then bind the same `/var/run/docker/oci-hook.sock`; the one that starts last replaces the socket of the other, and `docker build` on the affected daemon fails with `error running prestart hook #0 ... no hook registered for container <id>`. Isolating `exec-root` also isolates the per-daemon runtime state.
- If you are behind a proxy, mirror the relevant `proxies` (and any needed `insecure-registries`, logging, etc.) from your existing `/etc/docker/daemon.json` into this file so the Kata daemon can pull images.
- You may register additional runtime names if desired; do **not** set Kata as default unless you intend every container on this daemon to use it (prefer explicit `--runtime=kata`).
- Do **not** edit the existing `/etc/docker/daemon.json`.

### 4.2 Systemd unit for `docker-kata` (example)

Create `/etc/systemd/system/docker-kata.service` (separate from `docker.service`). A practical approach is to copy your distro’s `docker.service` as a starting point and modify carefully:

```bash
sudo cp /lib/systemd/system/docker.service /etc/systemd/system/docker-kata.service 2>/dev/null || true
sudo $EDITOR /etc/systemd/system/docker-kata.service
```

Required changes (conceptually):

- Set `Description=` to something like `Docker Engine (Kata dedicated)`.
- Set `ExecStart=` to run `dockerd` with at least:
  - `--config-file=/etc/docker-kata/daemon.json`
  - `--pidfile /run/docker-kata.pid` (avoids conflicts with the default `/var/run/docker.pid` used by the system Docker)
  - `-H unix:///run/docker-kata.sock` (listen only on the Kata socket; adjust if your distro template requires `-H fd://` in a specific way—merge carefully)
  - `--exec-root=/run/docker-kata` **only if** you did not set `"exec-root"` in `daemon.json`; do not set it in both places with different values
- Ensure it does **not** use the default config file or the default socket path in conflict with normal operation.
- Add ordering such as `After=containerd-kata.service` and `Requires=containerd-kata.service` (or `Wants=` as appropriate) if not present.

Example `ExecStart` shape (verify against your system’s flags/templates):

```
ExecStart=/usr/bin/dockerd --config-file=/etc/docker-kata/daemon.json --pidfile /run/docker-kata.pid -H unix:///run/docker-kata.sock
```

A working example unit is provided in this repo as `docs/docker-kata.service`.

Then:

```bash
sudo systemctl daemon-reload
sudo systemctl enable --now docker-kata.service
sudo systemctl status docker-kata.service --no-pager
```

Verify:

```bash
ls -l /run/docker-kata.sock
ls -l /run/docker-kata/oci-hook.sock
```

With both daemons running, each must own a **different** hook socket:

```bash
sudo ss -xl | grep oci-hook
# /var/run/docker/oci-hook.sock        <- system docker
# /run/docker-kata/oci-hook.sock       <- docker-kata
```

If both listeners show `/var/run/docker/oci-hook.sock`, `exec-root` is not isolated. Fix it before using either daemon for builds.

### 4.3 Troubleshooting: `no hook registered for container`

Symptom (from `docker build`, or from app-sandbox when it builds an image):

```
error running prestart hook #0: exit status 1, stderr: no hook registered for container <id>
```

Cause: two `dockerd` instances share the default `exec-root` (`/var/run/docker`), so the later daemon replaces the other's `oci-hook.sock`. Build containers register their hook with the daemon that created them, but the hook process connects to the socket path that now belongs to the other daemon.

Fix:

```bash
# 1. Stop both daemons and give docker-kata its own exec-root
sudo systemctl stop docker-kata docker
sudo install -d -m 0755 /run/docker-kata

# 2. Add this line to /etc/docker-kata/daemon.json
#    "exec-root": "/run/docker-kata",
sudo $EDITOR /etc/docker-kata/daemon.json
sudo dockerd --validate --config-file=/etc/docker-kata/daemon.json

# 3. Start them again (order does not matter once exec-root differs)
sudo systemctl start docker docker-kata

# 4. Confirm two distinct hook sockets
sudo ss -xl | grep oci-hook
```

**Do not** stop, disable, or reconfigure the existing `docker.service`.

## 5) Optional: separate Docker CLI context

```bash
docker context create kata --docker "host=unix:///run/docker-kata.sock"
docker context ls
```

Use explicitly:

```bash
docker --context kata info
# or: docker context use kata
# ...
# docker context use default
```

Alternatively use `-H unix:///run/docker-kata.sock` or set `DOCKER_HOST` per shell/session.

## 6) Verification tests (Kata daemon only)

1. **Daemon info (confirm Kata daemon / paths):**

   ```bash
   docker --context kata version
   docker --context kata info | sed -n '1,120p'
   ```

2. **Run with Kata runtime (guest kernel should differ from host in practice):**

   ```bash
   docker --context kata run --rm --runtime=kata ubuntu:24.04 uname -r
   docker --context kata run --rm --runtime=kata ubuntu:24.04 cat /etc/os-release | sed -n '1,5p'
   ```

3. **Basic resource/lifecycle smoke test:**

   ```bash
   docker --context kata run --rm --runtime=kata --memory=512m --cpus=1 ubuntu:24.04 sh -c 'echo ok; sleep 1'
   ```

4. **Confirm existing Docker unchanged:**

   ```bash
   docker context use default
   docker ps
   docker info | sed -n '1,40p'
   ```

If something fails, inspect logs:

```bash
sudo journalctl -u containerd-kata -e --no-pager | tail -120
sudo journalctl -u docker-kata -e --no-pager | tail -120
```

Run Kata diagnostics (e.g. `kata-check`) if installed.

## 7) Container images (no shared storage dirs)

Do **not** share Docker data directories between daemons. Options:

- Pull images into the Kata daemon: `docker --context kata pull ...`
- Export/import: `docker save <img> | docker --context kata load` (or files)
- Use a shared/private registry if this is frequent

Expect some duplication unless you use a registry.

## 8) Using this with app-sandbox

`app-sandbox` invokes the `docker` CLI and follows the process environment/context:

- Point it at the Kata daemon, for example:
  ```bash
  DOCKER_HOST=unix:///run/docker-kata.sock app-sandbox --runtime kata ...
  ```
  (or set `DOCKER_CONTEXT=kata` in the environment, depending on your workflow). Use the runtime name registered in `/etc/docker-kata/daemon.json` (e.g. `kata` or `io.containerd.kata.v2` if you registered that name).
- The independent daemon approach avoids touching your existing Docker; when pointed there, app-sandbox manages containers on that daemon only.
- Note Kata tradeoffs: longer startup, additional memory overhead per VM/workload characteristics differ from runc/gVisor.

## 9) Reversibility / cleanup

If you followed this layout, removal is mostly disabling/removing the new units and deleting the new paths (this deletes only Kata-daemon data under those paths):

```bash
sudo systemctl disable --now docker-kata.service 2>&1 | sed -n '1,40p'
sudo systemctl disable --now containerd-kata.service 2>&1 | sed -n '1,40p'
sudo rm -f /etc/systemd/system/docker-kata.service /etc/systemd/system/containerd-kata.service
sudo systemctl daemon-reload
# Optional: remove Kata-only data/config (destroys Kata daemon containers/images/volumes stored there)
# sudo rm -rf /etc/docker-kata /var/lib/docker-kata /etc/containerd-kata /var/lib/containerd-kata /run/containerd-kata
docker context rm kata 2>&1 | sed -n '1,20p'
```

Do **not** remove or change your existing `/etc/docker`, `/var/lib/docker`, `docker.service`, or the system `containerd.service` used by your original Docker.

## 10) Troubleshooting notes from a real setup

- **containerd-kata fails due to ttrpc address conflict:** generated `containerd` v4 configs may set `plugins...'io.containerd.server.v1.ttrpc'.address` to the default system path (e.g. `/run/containerd/containerd.sock.ttrpc`). Set it to `/run/containerd-kata/containerd.sock.ttrpc` (see `docs/containerd-kata.config.toml.fixed`).
- **`imports` points to missing dir:** default configs may include `imports = ['/etc/containerd-kata/conf.d/*.toml']` with no such directory; create it or remove the line.
- **docker-kata fails: “process with PID … is still running” / pidfile conflict:** add `--pidfile /run/docker-kata.pid` to `dockerd` in `docker-kata.service` (example in `docs/docker-kata.service`).
- **Image pulls fail behind a proxy:** copy `proxies` (and any needed `insecure-registries`, log options) from the existing `/etc/docker/daemon.json` into `/etc/docker-kata/daemon.json`, then restart `docker-kata.service`.
- **Verification example:** `docker --context kata run --rm --runtime=kata ubuntu:24.04 uname -r` returned `6.18.62` in a tested setup (guest kernel), confirming the VM path is used.
- **noVNC stays on “Connecting…” with Kata:** the Kata guest can default `RLIMIT_NOFILE` (soft) to ~1e9 instead of runc's 1024. Classic X tools such as `x11vnc` scan the soft fd limit before serving RFB, so they spin at 100% CPU and never answer websockify. app-sandbox always passes `--ulimit nofile=1024:524288` and the entrypoint also lowers the soft limit, so current builds are unaffected; if you run the image by hand, add `--ulimit nofile=1024:524288` (or `ulimit -n 1024` inside) and verify from the host with `curl -sI http://<host>:<port>/vnc.html` plus a websocket upgrade on `/websockify`.

## 11) References

- Kata Containers: https://github.com/kata-containers/kata-containers  
  - Installation: https://github.com/kata-containers/kata-containers/blob/main/docs/installation.md  
  - Prerequisites: https://github.com/kata-containers/kata-containers/blob/main/docs/prerequisites.md  
  - Hypervisors: https://github.com/kata-containers/kata-containers/blob/main/docs/hypervisors.md
