#!/usr/bin/env bash
set -euo pipefail

# Some OCI runtimes (kata guests) default RLIMIT_NOFILE to ~1e9. Classic X
# tools such as x11vnc scan the soft fd limit before serving, which would
# leave noVNC stuck at "Connecting..." forever. Match runc's 1024 soft limit;
# the hard limit stays high so apps can still raise it if they need to.
ulimit -n 1024 2>/dev/null || true

X_DISPLAY=":99"
export DISPLAY="127.0.0.1:99"
SHELL_MODE="${SHELL_MODE:-0}"
APP_BASENAME="${APP_BASENAME:-}"
APP_ARGS_B64="${APP_ARGS_B64:-}"
INNER_SANDBOX="${INNER_SANDBOX:-none}"
NO_NETWORK="${NO_NETWORK:-0}"
HAS_SHARE="${HAS_SHARE:-0}"
SHARE_MODE="${SHARE_MODE:-rw}"
SANDBOX_RESOLUTION="${SANDBOX_RESOLUTION:-1280x800x24}"
SANDBOX_DPI="${SANDBOX_DPI:-}"
WORKDIR_INNER="${WORKDIR:-}"
SANDBOX_CLIPBOARD="${SANDBOX_CLIPBOARD:-on}"
HAS_OUTPUT="${HAS_OUTPUT:-0}"
HAS_INPUT="${HAS_INPUT:-0}"
MONITOR="${MONITOR:-0}"
MONITOR_FS="${MONITOR_FS:-0}"
MONITOR_DIR="${MONITOR_DIR:-/sandbox-monitor}"

mkdir -p /tmp/.X11-unix "${HOME:-/dev/shm/app-home}" /dev/shm/sandbox-nono-home "${XDG_RUNTIME_DIR:-/dev/shm/sandbox-runtime}" /sandbox-profile /sandbox-input /sandbox-output 2>/dev/null || true
chmod 1777 /tmp/.X11-unix 2>/dev/null || true
# Disable MIT-SHM: Xvfb advertises it, but MESA clients in containers can
# fail XShmAttach (IPC/shm quirks) and spam "Failed to attach to x11 shm".
XVFB_ARGS=("$X_DISPLAY" -screen 0 "$SANDBOX_RESOLUTION" -ac +extension GLX +render -noreset -listen tcp -extension MIT-SHM)
if [ -n "$SANDBOX_DPI" ]; then XVFB_ARGS+=(-dpi "$SANDBOX_DPI"); fi
Xvfb "${XVFB_ARGS[@]}" &
for i in $(seq 1 100); do xdpyinfo -display "$DISPLAY" >/dev/null 2>&1 && break; sleep 0.1; done
jwm -display "$DISPLAY" >/tmp/jwm.log 2>&1 &
X11VNC_ARGS=(-display "$DISPLAY" -localhost -nopw -shared -forever -noshm -rfbport 5900)
if [ "$SANDBOX_CLIPBOARD" = "off" ]; then X11VNC_ARGS+=(-nosel -noprimary -noclipboard); fi
x11vnc "${X11VNC_ARGS[@]}" >/tmp/x11vnc.log 2>&1 &
websockify --web=/usr/share/novnc/ 6080 localhost:5900 >/tmp/websockify.log 2>&1 &

HOST_APP_DIR="${SANDBOX_HOST_APP_DIR:-/sandbox/host-app}"
APP_PATH=""
if [ "$SHELL_MODE" != "1" ]; then
  [ -n "$APP_BASENAME" ] || { echo "[sandbox] ERROR: APP_BASENAME required" >&2; exit 1; }
  APP_PATH="$HOST_APP_DIR/$APP_BASENAME"
  [ -e "$APP_PATH" ] || { echo "[sandbox] app not found: $APP_PATH" >&2; exit 1; }
fi

decode_app_args() {
  APP_ARGS=()
  if [ -n "$APP_ARGS_B64" ]; then
    while IFS= read -r -d '' arg; do APP_ARGS+=("$arg"); done < <(printf '%s' "$APP_ARGS_B64" | base64 -d)
  fi
}

is_terminal_app() {
  local p="$1"
  local ldd_out
  ldd_out="$(ldd "$p" 2>&1 || true)"
  if printf '%s\n' "$ldd_out" | grep -Eq 'not a dynamic executable|statically linked'; then
    return 0
  fi
  if printf '%s\n' "$ldd_out" | grep -Eq 'libX11\.so|libxcb\.so|libgtk|libgdk|libQt[0-9]|libwayland|libSDL|libGL\.so|libEGL\.so|libwebkit|libcairo\.so'; then
    return 1
  fi
  return 0
}

run_with_nono() {
  local -a cmd=("$@")
  command -v nono >/dev/null 2>&1 || { echo "[sandbox] ERROR: nono requested but not installed in image" >&2; exit 1; }
  local installed_version
  installed_version="$(nono --version 2>&1 || true)"
  echo "[sandbox] nono version: $installed_version" >&2
  local pinned_version="0.82.0"
  if [[ "$installed_version" != *"$pinned_version"* ]]; then
    echo "[sandbox] ERROR: nono adapter not verified for installed nono version ($installed_version); refusing to guess invocation. Verify pinned nono CLI/profile contract before enabling --inner-sandbox nono." >&2
    exit 1
  fi
  # Adapter for pinned nono 0.82.0 (Linux, Landlock+seccomp). Verified against `nono run --help`.
  # Contract: read host app dir + system libs/etc/proc/dev; RW /tmp; RW /sandbox-share when HAS_SHARE=1;
  # block network when NO_NETWORK=1. linux-host-compat provides system read/runtime/sysfs/tmp-read; system_write_linux adds RW /tmp.
  local app_home="${HOME:-/dev/shm/app-home}"
  local -a nono_cmd=(nono run --profile linux-host-compat --read "$HOST_APP_DIR" --allow /tmp --allow "$app_home" --allow "${XDG_RUNTIME_DIR:-/dev/shm/sandbox-runtime}")
  if [ -d /sandbox-profile ]; then nono_cmd+=(--allow /sandbox-profile); fi
  if [ "$HAS_INPUT" = "1" ] && [ -d /sandbox-input ]; then nono_cmd+=(--read /sandbox-input); fi
  if [ "$HAS_OUTPUT" = "1" ] && [ -d /sandbox-output ]; then nono_cmd+=(--allow /sandbox-output); fi
  if [ "$HAS_SHARE" = "1" ]; then
    if [ "$SHARE_MODE" = "ro" ]; then
      nono_cmd+=(--read /sandbox-share)
    else
      nono_cmd+=(--allow /sandbox-share)
    fi
  fi
  # FS monitor runs strace inside nono and writes the trace to MONITOR_DIR.
  if [ "$MONITOR_FS" = "1" ] && [ -n "$MONITOR_DIR" ]; then
    nono_cmd+=(--allow "$MONITOR_DIR")
  fi
  if [ "$NO_NETWORK" = "1" ]; then
    nono_cmd+=(--block-net --open-port 6099)
  fi
  local -a inner_env=(env HOME="$app_home" XDG_RUNTIME_DIR="${XDG_RUNTIME_DIR:-/dev/shm/sandbox-runtime}" LANG="${LANG:-C.UTF-8}" LC_ALL="${LC_ALL:-C.UTF-8}" "${cmd[@]}")
  if [ "${MONITOR_ACTIVE:-0}" = "1" ]; then
    echo "[sandbox] run (nono, monitored): ${nono_cmd[*]} -- ${FS_WRAP[*]} ${inner_env[*]}" >&2
    HOME=/dev/shm/sandbox-nono-home "${nono_cmd[@]}" -- "${FS_WRAP[@]}" "${inner_env[@]}"
    return $?
  fi
  echo "[sandbox] exec (nono): ${nono_cmd[*]} -- ${inner_env[*]}" >&2
  HOME=/dev/shm/sandbox-nono-home exec "${nono_cmd[@]}" -- "${inner_env[@]}"
}

run_app() {
  local -a cmd=()
  local is_appimage=0
  decode_app_args
  if [ "$SHELL_MODE" = "1" ]; then
    if [ -n "$WORKDIR_INNER" ]; then
      cd "$WORKDIR_INNER" || { echo "[sandbox] ERROR: --workdir not found/accessible in container: $WORKDIR_INNER" >&2; exit 1; }
    elif [ "$HAS_SHARE" = "1" ] && [ -d /sandbox-share ]; then
      cd /sandbox-share || true
    fi
    cmd=(xterm -geometry 120x36+0+0 -bg black -fg white -fa 'DejaVu Sans Mono' -fs 13 -e bash)
  else
    if [[ "$APP_BASENAME" == *.AppImage ]]; then
      is_appimage=1
    elif [ -f "$APP_PATH" ] && [ "$(od -An -tx1 -j8 -N3 "$APP_PATH" 2>/dev/null | tr -d ' \n')" = "414902" ]; then
      is_appimage=1
    fi
    if [ "$is_appimage" = "1" ]; then
      local appimage="$APP_PATH"
      if [ ! -x "$appimage" ]; then
        cp "$appimage" /tmp/app.AppImage
        chmod +x /tmp/app.AppImage
        appimage=/tmp/app.AppImage
      fi
      local extract_dir="/tmp/appimage-extracted"
      rm -rf "$extract_dir" /tmp/squashfs-root
      (cd /tmp && "$appimage" --appimage-extract >/tmp/appimage-extract.log 2>&1) || {
        echo "[sandbox] ERROR: failed to extract AppImage; see /tmp/appimage-extract.log" >&2
        tail -n 200 /tmp/appimage-extract.log >&2 || true
        exit 1
      }
      # --appimage-extract creates squashfs-root in CWD (/tmp here)
      if [ -d /tmp/squashfs-root ]; then
        mv /tmp/squashfs-root "$extract_dir"
      else
        echo "[sandbox] ERROR: AppImage extraction did not produce squashfs-root" >&2
        exit 1
      fi
      chmod +x "$extract_dir/AppRun" 2>/dev/null || true
      cmd=("$extract_dir/AppRun" "${APP_ARGS[@]}")
    elif [ -x "$APP_PATH" ]; then
      cmd=("$APP_PATH" "${APP_ARGS[@]}")
    else
      cp "$APP_PATH" /tmp/app.bin
      chmod +x /tmp/app.bin
      echo "[sandbox] WARNING: copied non-executable file to /tmp; sibling relative paths may break" >&2
      cmd=(/tmp/app.bin "${APP_ARGS[@]}")
    fi

    if [ "$is_appimage" != "1" ] && is_terminal_app "${cmd[0]}"; then
      if [ -n "$WORKDIR_INNER" ]; then
        cd "$WORKDIR_INNER" || { echo "[sandbox] ERROR: --workdir not found/accessible in container: $WORKDIR_INNER" >&2; exit 1; }
      elif [ "$HAS_SHARE" = "1" ] && [ -d /sandbox-share ]; then
        cd /sandbox-share || true
      fi
      cmd=(xterm -geometry 120x36+0+0 -bg black -fg white -fa 'DejaVu Sans Mono' -fs 13 -e "${cmd[@]}")
    fi
  fi
  if [ "$INNER_SANDBOX" = "nono" ]; then
    run_with_nono "${cmd[@]}"
    return $?
  fi
  if [ "${MONITOR_ACTIVE:-0}" = "1" ]; then
    echo "[sandbox] run (monitored): ${FS_WRAP[*]} ${cmd[*]}" >&2
    "${FS_WRAP[@]}" "${cmd[@]}"
    return $?
  fi
  exec "${cmd[@]}"
}

run_app_exec() {
  run_app
}

build_fs_wrapper() {
  FS_WRAP=()
  STRACE_MISSING=0
  if [ "$MONITOR_FS" = "1" ]; then
    if command -v strace >/dev/null 2>&1; then
      mkdir -p "$MONITOR_DIR" 2>/dev/null || true
      FS_WRAP=(strace -f -qq -tt -e trace=%file,%process -o "$MONITOR_DIR/fs.trace" --)
    else
      STRACE_MISSING=1
      mkdir -p "$MONITOR_DIR" 2>/dev/null || true
      printf 'strace_missing\n' > "$MONITOR_DIR/strace_missing" 2>/dev/null || true
      echo "[sandbox] WARNING: strace not found; filesystem monitor degraded" >&2
    fi
  fi
}

monitor_write_fallback_report() {
  local exit_code="${1:-}"
  local reason="${2:-python3_missing}"
  mkdir -p "$MONITOR_DIR" 2>/dev/null || true
  local report="$MONITOR_DIR/monitor-report.json"
  local mon="false" monfs="false" net_disabled="true" net_status="disabled"
  local fs_status="disabled" fs_enabled="false" fs_available="false" fs_trace="null"
  if [ "$MONITOR" = "1" ]; then mon="true"; net_disabled="false"; net_status="unavailable"; fi
  if [ "$MONITOR_FS" = "1" ]; then monfs="true"; fs_enabled="true"; fs_status="unavailable"; fi
  local ec_json="null"
  if [ -n "$exit_code" ]; then ec_json="$exit_code"; fi
  local ts
  ts="$(date -u +%Y-%m-%dT%H:%M:%SZ 2>/dev/null || true)"
  [ -n "$ts" ] || ts="1970-01-01T00:00:00Z"
  cat > "$report.tmp.$$" <<JSON
{
  "schemaVersion": 1,
  "status": "error",
  "monitor": $mon,
  "monitorFs": $monfs,
  "startedAt": "$ts",
  "finishedAt": "$ts",
  "exitCode": $ec_json,
  "network": {
    "status": "$net_status",
    "disabled": $net_disabled,
    "connections": [],
    "uniqueIps": [],
    "uniquePorts": [],
    "totalEvents": 0,
    "domains": []
  },
  "filesystem": {
    "status": "$fs_status",
    "enabled": $fs_enabled,
    "available": $fs_available,
    "traceFile": $fs_trace,
    "reads": {"count": 0, "paths": []},
    "writes": {"count": 0, "paths": []},
    "execs": {"count": 0, "paths": []},
    "denied": {"count": 0, "paths": []}
  },
  "warnings": ["$reason"]
}
JSON
  mv "$report.tmp.$$" "$report" 2>/dev/null || true
}

monitor_finalize() {
  local exit_code="${1:-0}"
  if ! command -v python3 >/dev/null 2>&1; then
    echo "[sandbox] WARNING: python3 not found; writing degraded monitor report" >&2
    monitor_write_fallback_report "$exit_code" "python3_missing"
    return 0
  fi
  python3 /usr/local/bin/sandbox-monitor.py finalize --out "$MONITOR_DIR" --status exit --exit-code "$exit_code" --monitor "$MONITOR" --monitor-fs "$MONITOR_FS" >/tmp/sandbox-monitor-finalize.log 2>&1 || \
    echo "[sandbox] WARNING: failed to finalize monitor report (see /tmp/sandbox-monitor-finalize.log)" >&2
}

run_app_monitored() {
  MONITOR_ACTIVE=1
  build_fs_wrapper
  if command -v python3 >/dev/null 2>&1; then
    python3 /usr/local/bin/sandbox-monitor.py start --out "$MONITOR_DIR" --monitor "$MONITOR" --monitor-fs "$MONITOR_FS" >/tmp/sandbox-monitor-start.log 2>&1 || \
      echo "[sandbox] WARNING: failed to start monitor (see /tmp/sandbox-monitor-start.log)" >&2
  else
    echo "[sandbox] WARNING: python3 not found; monitor degraded (no report helper)" >&2
    monitor_write_fallback_report "" "python3_missing"
  fi

  _MONITOR_FINALIZED=0
  _monitor_exit_trap() {
    local ec=$?
    if [ "${_MONITOR_FINALIZED:-0}" = "0" ]; then
      _MONITOR_FINALIZED=1
      monitor_finalize "$ec" || true
    fi
  }
  trap _monitor_exit_trap EXIT

  local app_exit=0
  set +e
  run_app
  app_exit=$?
  set -e

  if [ "${_MONITOR_FINALIZED:-0}" = "0" ]; then
    _MONITOR_FINALIZED=1
    trap - EXIT
    monitor_finalize "$app_exit" || true
  fi
  exit "$app_exit"
}

if [ "$MONITOR" = "1" ] || [ "$MONITOR_FS" = "1" ]; then
  run_app_monitored
else
  run_app_exec
fi
