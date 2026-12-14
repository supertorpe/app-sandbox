#!/usr/bin/env python3
"""Sandbox monitor helper (stdlib-only).

Modes:
  start    --out DIR [--monitor 0|1] [--monitor-fs 0|1]
  finalize --out DIR --status exit --exit-code N

Best-effort: never raises uncaught exceptions; writes partial/final JSON report.
Network evidence is sampled from /proc/net (no NET_RAW/NET_BIND_SERVICE).
DNS/domain capture is deferred in v1.
"""
from __future__ import annotations

import argparse
import json
import os
import re
import signal
import socket
import struct
import sys
import time
from datetime import datetime, timezone
from typing import Any
from urllib.parse import parse_qsl, urlencode, urlsplit, urlunsplit

SCHEMA_VERSION = 1
SAMPLE_INTERVAL = 1.0

# Bounded cost caps (Decision 2 / Task 5)
MAX_PROCESSES = 512
MAX_PROCESS_EVENTS = 4096
MAX_CMDLINE_LEN = 4096
MAX_PATH_LEN = 1024
MAX_EXE_HASH_BYTES = 33554432
MAX_EXE_HASH_TIME_MS = 250
MAX_PROCESS_TIMELINE = 2048


def utc_now() -> str:
    return datetime.now(timezone.utc).isoformat().replace("+00:00", "Z")


def ensure_dir(path: str) -> None:
    os.makedirs(path, exist_ok=True)


def atomic_write_json(path: str, obj: Any) -> None:
    tmp = path + ".tmp"
    with open(tmp, "w", encoding="utf-8") as f:
        json.dump(obj, f, indent=2, sort_keys=False)
        f.write("\n")
    os.replace(tmp, path)


def append_jsonl(path: str, obj: Any) -> None:
    with open(path, "a", encoding="utf-8") as f:
        f.write(json.dumps(obj, sort_keys=False) + "\n")


def read_json(path: str) -> dict[str, Any] | None:
    try:
        with open(path, "r", encoding="utf-8") as f:
            return json.load(f)
    except Exception:
        return None


_SENSITIVE_FLAG_PREFIXES = ("--password", "--token", "--secret", "--api-key")
_SENSITIVE_ENV_SUFFIXES = ("_KEY", "_TOKEN", "_SECRET", "_PASSWORD")
_SENSITIVE_QUERY_RE = re.compile(r"(token|key|password|secret)", re.IGNORECASE)


def _is_sensitive_flag(name: str) -> bool:
    lower = name.lower()
    for p in _SENSITIVE_FLAG_PREFIXES:
        if lower == p or lower.startswith(p):
            return True
    return False


def _is_sensitive_env_assignment(arg: str) -> tuple[str, str] | None:
    eq = arg.find("=")
    if eq <= 0:
        return None
    name = arg[:eq]
    if not re.match(r"^[A-Za-z_][A-Za-z0-9_]*$", name):
        return None
    upper = name.upper()
    for suf in _SENSITIVE_ENV_SUFFIXES:
        if upper.endswith(suf):
            return name, arg[eq + 1:]
    return None


def _redact_url_string(s: str) -> tuple[str, bool]:
    try:
        parts = urlsplit(s)
    except Exception:
        return s, False
    if not parts.scheme or not parts.netloc:
        return s, False
    changed = False
    netloc = parts.netloc
    # redact userinfo
    if "@" in netloc:
        userinfo, hostpart = netloc.rsplit("@", 1)
        username = userinfo.split(":", 1)[0] if userinfo else ""
        if username:
            netloc = f"{username}:[REDACTED]@{hostpart}"
        else:
            netloc = f"[REDACTED]@{hostpart}"
        changed = True
    # redact query params
    query = parts.query
    if query:
        try:
            pairs = parse_qsl(query, keep_blank_values=True)
        except Exception:
            pairs = []
        new_pairs = []
        qchanged = False
        for k, v in pairs:
            if _SENSITIVE_QUERY_RE.search(k):
                new_pairs.append((k, "[REDACTED]"))
                qchanged = True
            else:
                new_pairs.append((k, v))
        if qchanged:
            # keep [REDACTED] readable (not percent-encoded)
            query = urlencode(new_pairs, doseq=True).replace("%5BREDACTED%5D", "[REDACTED]")
            changed = True
    if not changed:
        return s, False
    return urlunsplit((parts.scheme, netloc, parts.path, query, parts.fragment)), True


def _redact_arg(arg: str) -> tuple[str, bool]:
    lower = arg.lower()
    for p in _SENSITIVE_FLAG_PREFIXES:
        if lower.startswith(p + "="):
            eq = arg.find("=")
            return arg[:eq + 1] + "[REDACTED]", True
        if lower == p:
            return arg, True
        if lower.startswith(p):
            # --password* catch-all per spec
            eq = arg.find("=")
            if eq > 0:
                return arg[:eq + 1] + "[REDACTED]", True
            # No '=': prefix-matched sensitive flag (e.g. --password-file). Preserve the
            # flag name; caller should treat this as consuming the next arg.
            return arg, True
    env = _is_sensitive_env_assignment(arg)
    if env is not None:
        name, _value = env
        return name + "=[REDACTED]", True
    if "://" in arg:
        redacted, changed = _redact_url_string(arg)
        if changed:
            return redacted, True
    return arg, False


def redact_cmdline(args: list[str], max_len: int = MAX_CMDLINE_LEN) -> tuple[str, bool]:
    """Redact sensitive info from cmdline args. Returns (redacted_string, changed)."""
    if max_len <= 0:
        max_len = MAX_CMDLINE_LEN
    redacted: list[str] = []
    changed = False
    skip_next = False
    for i, arg in enumerate(args):
        if skip_next:
            skip_next = False
            redacted.append("[REDACTED]")
            changed = True
            continue
        lower = arg.lower()
        bare_sensitive = any(lower == p for p in _SENSITIVE_FLAG_PREFIXES)
        # Prefix-matched sensitive flag with no '=' (e.g. --password-file secret.txt).
        # Conservatively treat as consuming the next arg.
        if not bare_sensitive:
            for p in _SENSITIVE_FLAG_PREFIXES:
                if lower.startswith(p) and "=" not in arg:
                    bare_sensitive = True
                    break
        if bare_sensitive:
            redacted.append(arg)
            if i + 1 < len(args):
                skip_next = True
            changed = True
            continue
        ra, ch = _redact_arg(arg)
        if ch:
            changed = True
        redacted.append(ra)
    out = ""
    for i, a in enumerate(redacted):
        piece = a if i == 0 else (" " + a)
        if len(out) + len(piece) > max_len:
            remaining = max_len - len(out)
            if remaining > 0:
                out += piece[:remaining]
            out += "..."
            return out, True
        out += piece
    return out, changed


def _read_proc_start_id(stat_path: str) -> str | None:
    try:
        with open(stat_path, "r", encoding="utf-8", errors="replace") as f:
            data = f.read()
        # comm may contain spaces/parens; find last ')'
        rparen = data.rfind(")")
        if rparen < 0:
            return None
        rest = data[rparen + 2 :].split()  # after ") "
        # fields after comm: state(0) ppid(1) ... starttime(19) => index 19
        if len(rest) > 19:
            return rest[19]
    except Exception:
        return None
    return None


def _read_proc_status_ids(status_path: str) -> tuple[int | None, int | None]:
    uid = None
    gid = None
    try:
        with open(status_path, "r", encoding="utf-8", errors="replace") as f:
            for line in f:
                if line.startswith("Uid:"):
                    parts = line.split()
                    if len(parts) >= 2:
                        uid = int(parts[1])
                elif line.startswith("Gid:"):
                    parts = line.split()
                    if len(parts) >= 2:
                        gid = int(parts[1])
                if uid is not None and gid is not None:
                    break
    except Exception:
        pass
    return uid, gid


def _read_proc_stat_fields(stat_path: str) -> dict[str, Any]:
    out: dict[str, Any] = {}
    try:
        with open(stat_path, "r", encoding="utf-8", errors="replace") as f:
            data = f.read()
        rparen = data.rfind(")")
        if rparen < 0:
            return out
        comm = ""
        lparen = data.find("(")
        if lparen >= 0 and rparen > lparen:
            comm = data[lparen + 1 : rparen]
        rest = data[rparen + 2 :].split()
        if len(rest) > 0:
            out["state"] = rest[0]
        if len(rest) > 1:
            out["ppid"] = int(rest[1])
        if len(rest) > 19:
            out["start_id"] = rest[19]
        out["comm"] = comm
    except Exception:
        pass
    return out


def read_process_record(proc_dir: str, pid: int, now: str) -> dict[str, Any] | None:
    """Read a single process record from /proc/<pid>. Best-effort, returns None on failure."""
    base = os.path.join(proc_dir, str(pid))
    try:
        if not os.path.isdir(base):
            return None
    except Exception:
        return None

    stat = _read_proc_stat_fields(os.path.join(base, "stat"))
    start_id = stat.get("start_id")
    if start_id is None:
        start_id = _read_proc_start_id(os.path.join(base, "stat"))
    if start_id is None:
        # still produce a record but with unstable key
        start_id = "unknown"

    # cmdline
    cmdline = ""
    cmdline_redacted = False
    try:
        with open(os.path.join(base, "cmdline"), "rb") as f:
            raw = f.read(MAX_CMDLINE_LEN + 4096)
        if raw:
            args = [a.decode("utf-8", errors="replace") for a in raw.split(b"\x00") if a]
            cmdline, cmdline_redacted = redact_cmdline(args, MAX_CMDLINE_LEN)
        else:
            # kernel thread or empty cmdline; fall back to comm
            comm = stat.get("comm") or ""
            cmdline = f"[{comm}]" if comm else ""
    except Exception:
        cmdline = ""

    exe = ""
    try:
        exe_path = os.readlink(os.path.join(base, "exe"))
        if len(exe_path) > MAX_PATH_LEN:
            exe = exe_path[:MAX_PATH_LEN] + "..."
        else:
            exe = exe_path
    except Exception:
        exe = ""

    cwd = ""
    try:
        cwd_path = os.readlink(os.path.join(base, "cwd"))
        if len(cwd_path) > MAX_PATH_LEN:
            cwd = cwd_path[:MAX_PATH_LEN] + "..."
        else:
            cwd = cwd_path
    except Exception:
        cwd = ""

    uid, gid = _read_proc_status_ids(os.path.join(base, "status"))

    process_key = f"{pid}:{start_id}"
    return {
        "pid": pid,
        "ppid": int(stat.get("ppid") or 0),
        "startId": str(start_id),
        "processKey": process_key,
        "exe": exe,
        "cmdline": cmdline,
        "cmdlineRedacted": bool(cmdline_redacted),
        "uid": uid if uid is not None else -1,
        "gid": gid if gid is not None else -1,
        "cwd": cwd,
        "state": stat.get("state") or "",
        "firstSeen": now,
        "lastSeen": now,
    }


def append_process_events(events_path: str, events: list[dict[str, Any]], total: int = 0, truncated: bool = False, limit: int = MAX_PROCESS_EVENTS) -> tuple[int, bool]:
    """Append process events to JSONL, respecting a total cap. Returns (new_total, truncated)."""
    for ev in events:
        if total >= limit:
            truncated = True
            break
        try:
            append_jsonl(events_path, ev)
        except Exception:
            pass
        total += 1
    return total, truncated


def collect_processes(proc_dir: str = "/proc", now: str | None = None, limit: int = MAX_PROCESSES) -> tuple[dict[str, dict[str, Any]], bool]:
    """Collect process records keyed by processKey (pid:start_id). Returns (records, truncated)."""
    if now is None:
        now = utc_now()
    records: dict[str, dict[str, Any]] = {}
    truncated = False
    try:
        entries = os.listdir(proc_dir)
    except Exception:
        return records, truncated
    pids: list[int] = []
    for name in entries:
        if name.isdigit():
            try:
                pids.append(int(name))
            except Exception:
                continue
    pids.sort()
    for pid in pids:
        if len(records) >= limit:
            truncated = True
            break
        try:
            rec = read_process_record(proc_dir, pid, now)
        except Exception:
            rec = None
        if rec is None:
            continue
        key = rec.get("processKey")
        if not key:
            continue
        records[str(key)] = rec
    return records, truncated


def build_inode_pid_map(process_records: dict[str, dict[str, Any]], max_pids: int = MAX_PROCESSES, max_fds_per_pid: int = 256, max_ms: int = 250) -> dict[str, dict[str, Any]]:
    """Best-effort map of socket inode -> owning process. Never raises."""
    inode_owners: dict[str, list[dict[str, Any]]] = {}
    started = time.monotonic()
    try:
        items = list(process_records.items())[:max_pids]
    except Exception:
        items = []
    for _pkey, rec in items:
        try:
            if (time.monotonic() - started) * 1000 > max_ms:
                break
        except Exception:
            pass
        try:
            pid = int(rec.get("pid", 0))
        except Exception:
            continue
        if pid <= 0:
            continue
        fd_dir = f"/proc/{pid}/fd"
        try:
            names = os.listdir(fd_dir)
        except Exception:
            continue
        for name in names[:max_fds_per_pid]:
            try:
                target = os.readlink(os.path.join(fd_dir, name))
            except Exception:
                continue
            if not target.startswith("socket:[") or not target.endswith("]"):
                continue
            inode = target[len("socket:["):-1]
            if not inode or inode == "0":
                continue
            owners = inode_owners.setdefault(inode, [])
            # avoid duplicate same pid
            if any(int(o.get("pid", -1)) == pid for o in owners):
                continue
            owners.append({
                "pid": pid,
                "processKey": str(rec.get("processKey") or f"{pid}:unknown"),
            })
    out: dict[str, dict[str, Any]] = {}
    for inode, owners in inode_owners.items():
        if len(owners) == 1:
            o = owners[0]
            out[inode] = {
                "pid": o["pid"],
                "processKey": o["processKey"],
                "attributionConfidence": "high",
                "attributionNotes": "inode matched unique pid",
            }
        elif len(owners) > 1:
            # ambiguous; pick first deterministically but mark low confidence
            owners_sorted = sorted(owners, key=lambda x: (int(x.get("pid", 0)), str(x.get("processKey", ""))))
            o = owners_sorted[0]
            out[inode] = {
                "pid": o["pid"],
                "processKey": o["processKey"],
                "attributionConfidence": "low",
                "attributionNotes": f"ambiguous inode shared by {len(owners)} pids",
            }
    return out


def _attribute_connection(conn: dict[str, Any], inode_pid_map: dict[str, dict[str, Any]]) -> dict[str, Any]:
    """Attach attribution fields to a connection dict. Never raises."""
    inode = str(conn.get("inode") or "")
    if inode == "0":
        inode = ""
    attr = inode_pid_map.get(inode) if inode else None
    if attr:
        conn["pid"] = attr.get("pid")
        conn["processKey"] = attr.get("processKey")
        conn["attributionConfidence"] = attr.get("attributionConfidence", "unknown")
        conn["attributionNotes"] = attr.get("attributionNotes", "")
    else:
        conn["pid"] = None
        conn["processKey"] = ""
        conn["attributionConfidence"] = "unknown"
        if not inode:
            conn["attributionNotes"] = "missing socket inode"
        else:
            conn["attributionNotes"] = "no matching process fd for inode"
    return conn


def _hex_ip(hex_str: str) -> str | None:
    try:
        if len(hex_str) == 8:
            b = bytes.fromhex(hex_str)
            return socket.inet_ntoa(b[::-1])
        if len(hex_str) == 32:
            b = bytes.fromhex(hex_str)
            # /proc/net/tcp6 stores IPv6 as 4 little-endian 32-bit words
            parts = b"".join(b[i:i + 4][::-1] for i in range(0, 16, 4))
            addr = socket.inet_ntop(socket.AF_INET6, parts)
            # normalize IPv4-mapped IPv6
            if addr.startswith("::ffff:"):
                return addr
            return addr
    except Exception:
        return None
    return None


def _parse_proc_net(path: str, proto: str) -> list[dict[str, Any]]:
    out: list[dict[str, Any]] = []
    try:
        with open(path, "r", encoding="utf-8") as f:
            lines = f.read().splitlines()
    except Exception:
        return out
    for line in lines[1:]:
        parts = line.split()
        if len(parts) < 4:
            continue
        local_raw = parts[1]
        rem_raw = parts[2]
        st = parts[3]
        inode = ""
        # /proc/net/* whitespace-split fields: sl(0) local(1) rem(2) st(3)
        # tx_queue:rx_queue(4) tr:tm->when(5) retrnsmt(6) uid(7) timeout(8) inode(9) ...
        if len(parts) > 9:
            inode = str(parts[9])
        try:
            _lip, lport_s = local_raw.split(":")
            rip_hex, rport_s = rem_raw.split(":")
            lport = int(lport_s, 16)
            rport = int(rport_s, 16)
        except Exception:
            continue
        if rport == 0:
            continue
        rip = _hex_ip(rip_hex)
        if rip is None:
            continue
        # skip unspecified/loopback-noise? keep all non-zero remotes as evidence.
        if rip in ("0.0.0.0", "::"):
            continue
        # for TCP skip LISTEN (0A) just in case (rem already non-zero normally)
        if proto.startswith("tcp") and st.upper() == "0A":
            continue
        out.append({
            "proto": proto,
            "ip": rip,
            "port": rport,
            "local_port": lport,
            "state": st,
            "inode": inode,
        })
    return out


def sample_connections() -> list[dict[str, Any]]:
    conns: list[dict[str, Any]] = []
    for path, proto in (
        ("/proc/net/tcp", "tcp"),
        ("/proc/net/tcp6", "tcp6"),
        ("/proc/net/udp", "udp"),
        ("/proc/net/udp6", "udp6"),
    ):
        conns.extend(_parse_proc_net(path, proto))
    return conns


def _strace_missing(out: str, monitor_fs: bool) -> bool:
    if not monitor_fs:
        return False
    return os.path.exists(os.path.join(out, "strace_missing"))


def _empty_fs_summary() -> dict[str, Any]:
    return {
        "reads": {"count": 0, "paths": []},
        "writes": {"count": 0, "paths": []},
        "execs": {"count": 0, "paths": []},
        "denied": {"count": 0, "paths": []},
    }


def _collect_resource_snapshot() -> dict[str, Any] | None:
    """Best-effort cgroup resource snapshot (v1/v2 common paths)."""
    try:
        snap: dict[str, Any] = {"ts": utc_now()}
        # cgroup v2
        mem_cur = "/sys/fs/cgroup/memory.current"
        cpu_stat = "/sys/fs/cgroup/cpu.stat"
        if os.path.exists(mem_cur):
            try:
                snap["memoryCurrentBytes"] = int(open(mem_cur).read().strip())
            except Exception:
                pass
        if os.path.exists(cpu_stat):
            try:
                txt = open(cpu_stat).read()
                for line in txt.splitlines():
                    if line.startswith("usage_usec "):
                        snap["cpuUsageUsec"] = int(line.split()[1])
                        break
            except Exception:
                pass
        if len(snap) <= 1:
            return None
        return snap
    except Exception:
        return None


def summarize_fs_trace(out: str, limit: int = 200) -> tuple[dict[str, Any], list[dict[str, Any]], bool]:
    summary = _empty_fs_summary()
    seen: dict[str, set[str]] = {k: set() for k in summary.keys()}
    timeline: list[dict[str, Any]] = []
    truncated = False
    path = os.path.join(out, "fs.trace")
    try:
        f = open(path, "r", encoding="utf-8", errors="replace")
    except Exception:
        return summary, timeline, truncated

    def add(kind: str, value: str) -> bool:
        if not value:
            return False
        bucket = summary[kind]["paths"]
        if value in seen[kind]:
            return False
        if len(bucket) >= limit:
            return True  # would truncate
        seen[kind].add(value)
        bucket.append(value)
        return False

    try:
        for line in f:
            ts = None
            m_ts = re.match(r'^\s*(?:\d+\s+)?(\d{2}:\d{2}:\d{2}(?:\.\d+)?)', line)
            if m_ts:
                ts = m_ts.group(1)
            if "ENOENT" in line or "EACCES" in line or "EPERM" in line:
                m = re.search(r'"([^"]+)"', line)
                if m:
                    if add("denied", m.group(1)):
                        truncated = True
                    if len(timeline) < 500:
                        timeline.append({"ts": ts, "type": "fs_denied", "path": m.group(1)})
            m = re.search(r'\bexecve(?:at)?\("([^"]+)"', line)
            if m:
                if add("execs", m.group(1)):
                    truncated = True
                if len(timeline) < 500:
                    timeline.append({"ts": ts, "type": "exec", "path": m.group(1)})
            m = re.search(r'\b(?:openat|open|creat|readlink|statx?|lstat|newfstatat|access|faccessat2?)\([^)]*?"([^"]+)"', line)
            if m:
                if add("reads", m.group(1)):
                    truncated = True
            m = re.search(r'\b(?:openat|open|creat)\([^)]*?"([^"]+)"[^)]*?(O_WRONLY|O_RDWR|O_CREAT|O_APPEND|O_TRUNC)', line)
            if m:
                if add("writes", m.group(1)):
                    truncated = True
            m = re.search(r'\b(?:rename(?:at2?)?|unlink(?:at)?|mkdir(?:at)?|rmdir|chmod|fchmod(?:at)?|chown|lchown|fchown(?:at)?|truncate|ftruncate)\([^)]*?"([^"]+)"', line)
            if m:
                if add("writes", m.group(1)):
                    truncated = True
    except Exception:
        pass
    finally:
        try:
            f.close()
        except Exception:
            pass
    for kind in summary:
        summary[kind]["count"] = len(summary[kind]["paths"])
    return summary, timeline, truncated


def empty_report(monitor: bool, monitor_fs: bool, fs_available: bool | None = None) -> dict[str, Any]:
    if fs_available is None:
        fs_available = monitor_fs
    warnings: list[str] = []
    if monitor:
        warnings.append("dns_deferred (v1: no query-name capture; only /proc/net connection endpoints)")
    if monitor_fs and fs_available:
        warnings.append("fs_strace_best_effort: parsed from strace -tt -f (may miss some syscalls/noise filtered)")
    if monitor_fs and not fs_available:
        warnings.append("strace_missing")
    fs_status = "disabled"
    if monitor_fs and fs_available:
        fs_status = "active"
    elif monitor_fs and not fs_available:
        fs_status = "unavailable"
    return {
        "schemaVersion": SCHEMA_VERSION,
        "status": "running",
        "monitor": monitor,
        "monitorFs": monitor_fs,
        "startedAt": utc_now(),
        "finishedAt": None,
        "exitCode": None,
        "network": {
            "status": "active" if monitor else "disabled",
            "disabled": not monitor,
            "connections": [],
            "uniqueIps": [],
            "uniquePorts": [],
            "totalEvents": 0,
            "domains": [],
            "dnsDeferred": bool(monitor),
        },
        "filesystem": {
            "status": fs_status,
            "enabled": monitor_fs,
            "available": bool(monitor_fs and fs_available),
            "traceFile": "fs.trace" if (monitor_fs and fs_available) else None,
            **_empty_fs_summary(),
        },
        "processes": [],
        "processesTruncated": False,
        "processEventsTruncated": False,
        "processEventsTotal": 0,
        "timeline": [],
        "resources": {
            "available": False,
            "samples": [],
            "notes": ["resource sampling not yet implemented (cgroup/container stats)"],
        },
        "warnings": warnings,
    }


def summarize(conns_by_key: dict[tuple[str, str, int], dict[str, Any]]) -> dict[str, Any]:
    connections = list(conns_by_key.values())
    connections.sort(key=lambda c: (c["proto"], c["ip"], c["port"]))
    ips = sorted({c["ip"] for c in connections})
    ports = sorted({c["port"] for c in connections})
    total = sum(int(c.get("count", 0)) for c in connections)
    return {
        "connections": connections,
        "uniqueIps": ips,
        "uniquePorts": ports,
        "totalEvents": total,
        "domains": [],
    }


def sampler_loop(out: str, monitor: bool, monitor_fs: bool) -> None:
    os.umask(0o022)
    stop_file = os.path.join(out, "stop")
    events_path = os.path.join(out, "events.jsonl")
    report_path = os.path.join(out, "monitor-report.json")
    state_path = os.path.join(out, "state.json")

    conns_by_key: dict[tuple[str, str, int], dict[str, Any]] = {}
    processes_by_key: dict[str, dict[str, Any]] = {}
    process_events_total = 0
    process_events_truncated = False
    processes_truncated = False
    fs_available = not _strace_missing(out, monitor_fs)
    report = empty_report(monitor, monitor_fs, fs_available=fs_available)
    report["status"] = "running"
    warnings = list(report.get("warnings", []))
    timeline: list[dict[str, Any]] = []
    loop_i = 0

    def write_state() -> None:
        report["network"] = summarize(conns_by_key)
        report["warnings"] = warnings
        report["timeline"] = timeline[-MAX_PROCESS_TIMELINE:]
        # bounded process inventory snapshot
        try:
            procs = list(processes_by_key.values())
            procs.sort(key=lambda p: (int(p.get("pid", 0)), str(p.get("startId", ""))))
            if len(procs) > MAX_PROCESSES:
                procs = procs[:MAX_PROCESSES]
                report["processesTruncated"] = True
            report["processes"] = procs
        except Exception:
            pass
        report["processesTruncated"] = bool(report.get("processesTruncated")) or processes_truncated
        report["processEventsTruncated"] = bool(report.get("processEventsTruncated")) or process_events_truncated
        report["processEventsTotal"] = process_events_total
        try:
            atomic_write_json(state_path, report)
            atomic_write_json(report_path, report)
        except Exception:
            pass

    def emit_process_event(obj: dict[str, Any]) -> None:
        nonlocal process_events_total, process_events_truncated
        if process_events_total >= MAX_PROCESS_EVENTS:
            process_events_truncated = True
            return
        try:
            append_jsonl(events_path, obj)
            process_events_total += 1
        except Exception:
            # counting failure as an event attempt would be noisy; warn via caller
            process_events_total += 1

    write_state()
    while True:
        try:
            if os.path.exists(stop_file):
                break
            loop_i += 1
            now = utc_now()
            if monitor:
                # process inventory (best-effort, bounded)
                try:
                    collected, truncated = collect_processes("/proc", now=now, limit=MAX_PROCESSES)
                    if truncated:
                        processes_truncated = True
                        if "processes_truncated" not in warnings:
                            warnings.append("processes_truncated: process inventory capped")
                    for pkey, rec in collected.items():
                        existing = processes_by_key.get(pkey)
                        if existing is None:
                            if len(processes_by_key) >= MAX_PROCESSES:
                                processes_truncated = True
                                if "processes_truncated" not in warnings:
                                    warnings.append("processes_truncated: process inventory capped")
                                continue
                            processes_by_key[pkey] = rec
                            # emit process_seen event (bounded)
                            ev = {
                                "ts": now,
                                "type": "process_seen",
                                "pid": rec.get("pid"),
                                "ppid": rec.get("ppid"),
                                "processKey": rec.get("processKey"),
                                "startId": rec.get("startId"),
                                "exe": rec.get("exe"),
                                "cmdline": rec.get("cmdline"),
                                "uid": rec.get("uid"),
                                "gid": rec.get("gid"),
                                "cwd": rec.get("cwd"),
                                "state": rec.get("state"),
                            }
                            emit_process_event(ev)
                            if len(timeline) < MAX_PROCESS_TIMELINE:
                                timeline.append({
                                    "ts": now,
                                    "type": "process_seen",
                                    "pid": rec.get("pid"),
                                    "processKey": rec.get("processKey"),
                                    "exe": rec.get("exe"),
                                })
                        else:
                            # update mutable fields
                            existing["lastSeen"] = now
                            for k in ("ppid", "exe", "cmdline", "cmdlineRedacted", "uid", "gid", "cwd", "state"):
                                if rec.get(k) not in (None, ""):
                                    existing[k] = rec.get(k)
                    # lifecycle: mark processes not seen in this scan as gone (best-effort, no false positives when truncated)
                    if not truncated and collected:
                        seen_keys = set(collected.keys())
                        for pkey, existing in list(processes_by_key.items()):
                            if pkey not in seen_keys and not existing.get("gone"):
                                existing["gone"] = True
                                existing["lastSeen"] = now
                                ev = {
                                    "ts": now,
                                    "type": "process_gone",
                                    "pid": existing.get("pid"),
                                    "ppid": existing.get("ppid"),
                                    "processKey": existing.get("processKey"),
                                    "startId": existing.get("startId"),
                                }
                                emit_process_event(ev)
                except Exception as e:
                    msg = f"process_collect_error:{type(e).__name__}"
                    if msg not in warnings:
                        warnings.append(msg)

                inode_pid_map: dict[str, dict[str, Any]] = {}
                try:
                    inode_pid_map = build_inode_pid_map(processes_by_key, max_pids=MAX_PROCESSES)
                except Exception as e:
                    msg = f"attribution_error:{type(e).__name__}"
                    if msg not in warnings:
                        warnings.append(msg)
                    inode_pid_map = {}

                seen = sample_connections()
                for c in seen:
                    try:
                        c = dict(c)
                        _attribute_connection(c, inode_pid_map)
                    except Exception:
                        c = dict(c)
                        c["pid"] = None
                        c["processKey"] = ""
                        c["attributionConfidence"] = "unknown"
                        c["attributionNotes"] = "attribution error"
                    key = (c["proto"], c["ip"], c["port"])
                    entry = conns_by_key.get(key)
                    if entry is None:
                        entry = {
                            "proto": c["proto"],
                            "ip": c["ip"],
                            "port": c["port"],
                            "count": 0,
                            "firstSeen": now,
                            "lastSeen": now,
                        }
                        conns_by_key[key] = entry
                        timeline.append({"ts": now, "type": "net_connect_seen", "proto": c["proto"], "ip": c["ip"], "port": c["port"]})
                        try:
                            append_jsonl(events_path, {
                                "ts": now,
                                "type": "connect_seen",
                                "proto": c["proto"],
                                "ip": c["ip"],
                                "port": c["port"],
                                "localPort": c.get("local_port"),
                                "state": c.get("state"),
                                "pid": c.get("pid"),
                                "processKey": c.get("processKey", ""),
                                "attributionConfidence": c.get("attributionConfidence", "unknown"),
                                "attributionNotes": c.get("attributionNotes", ""),
                            })
                        except Exception:
                            pass
                    # always refresh attribution/count/timestamp on observed connection
                    entry["count"] = int(entry.get("count", 0)) + 1
                    entry["lastSeen"] = now
                    entry["pid"] = c.get("pid")
                    entry["processKey"] = c.get("processKey", "")
                    entry["attributionConfidence"] = c.get("attributionConfidence", "unknown")
                    entry["attributionNotes"] = c.get("attributionNotes", "")

                if process_events_truncated and "process_events_truncated" not in warnings:
                    warnings.append("process_events_truncated: process events capped")

            # periodic resource sampling every ~10s
            if loop_i % 10 == 0:
                try:
                    snap = _collect_resource_snapshot()
                    if snap is not None:
                        res = report.get("resources")
                        if not isinstance(res, dict):
                            res = {"available": False, "samples": [], "notes": []}
                        samples = res.get("samples")
                        if not isinstance(samples, list):
                            samples = []
                        samples.append(snap)
                        res["samples"] = samples[-120:]
                        res["available"] = True
                        report["resources"] = res
                except Exception:
                    pass
            write_state()
        except Exception as e:
            msg = f"sampler_error:{type(e).__name__}"
            if msg not in warnings:
                warnings.append(msg)
            report["status"] = "partial"
            try:
                write_state()
            except Exception:
                pass
        time.sleep(SAMPLE_INTERVAL)

    # final state write before exit
    try:
        if report.get("status") == "running":
            # still running until finalize; keep as running
            pass
        write_state()
    except Exception:
        pass


def cmd_start(args: argparse.Namespace) -> int:
    out = args.out
    monitor = str(args.monitor) == "1"
    monitor_fs = str(args.monitor_fs) == "1"
    try:
        ensure_dir(out)
    except Exception as e:
        print(f"[sandbox-monitor] cannot create out dir: {e}", file=sys.stderr)
        return 1
    # Persist requested flags for finalize fallback when state is missing.
    try:
        atomic_write_json(os.path.join(out, "monitor-meta.json"), {
            "schemaVersion": SCHEMA_VERSION,
            "monitor": monitor,
            "monitorFs": monitor_fs,
            "startedAt": utc_now(),
        })
    except Exception:
        pass

    pid_path = os.path.join(out, "sampler.pid")
    # If a sampler is already running, do not start another.
    try:
        if os.path.exists(pid_path):
            old = int(open(pid_path, "r", encoding="utf-8").read().strip() or "0")
            if old > 0 and os.path.exists(f"/proc/{old}"):
                return 0
    except Exception:
        pass

    try:
        pid = os.fork()
    except Exception as e:
        # Fork not available/failed: write a degraded report but do not fail app.
        try:
            report = empty_report(monitor, monitor_fs, fs_available=not _strace_missing(out, monitor_fs))
            report["status"] = "error"
            report["warnings"] = list(report.get("warnings", [])) + [f"start_failed:{type(e).__name__}"]
            atomic_write_json(os.path.join(out, "monitor-report.json"), report)
        except Exception:
            pass
        print(f"[sandbox-monitor] fork failed: {e}", file=sys.stderr)
        return 1

    if pid > 0:
        # parent: record child pid and return
        try:
            with open(pid_path, "w", encoding="utf-8") as f:
                f.write(str(pid) + "\n")
        except Exception:
            pass
        return 0

    # child: detach and run sampler
    try:
        os.setsid()
    except Exception:
        pass
    try:
        # second fork to avoid zombie / fully detach
        pid2 = os.fork()
        if pid2 > 0:
            os._exit(0)
    except Exception:
        pass
    try:
        # redirect stdio
        devnull = os.open(os.devnull, os.O_RDWR)
        os.dup2(devnull, 0)
        os.dup2(devnull, 1)
        os.dup2(devnull, 2)
        if devnull > 2:
            os.close(devnull)
    except Exception:
        pass
    try:
        with open(pid_path, "w", encoding="utf-8") as f:
            f.write(str(os.getpid()) + "\n")
    except Exception:
        pass

    try:
        sampler_loop(out, monitor, monitor_fs)
    except Exception:
        pass
    os._exit(0)


def _read_sampler_pid(out: str) -> int | None:
    try:
        with open(os.path.join(out, "sampler.pid"), "r", encoding="utf-8") as f:
            v = int(f.read().strip() or "0")
            return v if v > 0 else None
    except Exception:
        return None


def _load_meta(out: str) -> dict[str, Any]:
    meta = read_json(os.path.join(out, "monitor-meta.json"))
    return meta if isinstance(meta, dict) else {}


def _bool_arg(v: Any, default: bool) -> bool:
    if v is None:
        return default
    if isinstance(v, bool):
        return v
    s = str(v).strip().lower()
    if s in ("1", "true", "yes", "on"):
        return True
    if s in ("0", "false", "no", "off"):
        return False
    return default


def cmd_finalize(args: argparse.Namespace) -> int:
    out = args.out
    status = args.status or "exit"
    exit_code = args.exit_code
    try:
        exit_code_int = int(exit_code) if exit_code is not None else None
    except Exception:
        exit_code_int = None

    ensure_dir(out)
    stop_file = os.path.join(out, "stop")
    try:
        with open(stop_file, "w", encoding="utf-8") as f:
            f.write("stop\n")
    except Exception:
        pass

    # ask sampler to stop and wait briefly
    pid = _read_sampler_pid(out)
    if pid is not None:
        try:
            os.kill(pid, signal.SIGTERM)
        except Exception:
            pass
        for _ in range(20):
            if not os.path.exists(f"/proc/{pid}"):
                break
            time.sleep(0.05)

    state = read_json(os.path.join(out, "state.json")) or read_json(os.path.join(out, "monitor-report.json"))
    meta = _load_meta(out)
    monitor = _bool_arg(getattr(args, "monitor", None), _bool_arg(meta.get("monitor"), True))
    monitor_fs = _bool_arg(getattr(args, "monitor_fs", None), _bool_arg(meta.get("monitorFs"), False))
    if not isinstance(state, dict):
        # no prior state; produce minimal report using known flags
        state = empty_report(monitor, monitor_fs, fs_available=not _strace_missing(out, monitor_fs))
        state["warnings"] = list(state.get("warnings", [])) + ["no_sampler_state"]

    # Prefer explicit flags when provided, else keep recorded state/meta.
    if getattr(args, "monitor", None) is not None:
        state["monitor"] = monitor
    else:
        state["monitor"] = _bool_arg(state.get("monitor"), monitor)
    if getattr(args, "monitor_fs", None) is not None:
        state["monitorFs"] = monitor_fs
    else:
        state["monitorFs"] = _bool_arg(state.get("monitorFs"), monitor_fs)

    prior_status = str(state.get("status") or "")
    warnings = state.get("warnings")
    if not isinstance(warnings, list):
        warnings = []
    fatal_markers = ("start_failed:", "fatal_")
    has_fatal_marker = any(any(str(w).startswith(m) for m in fatal_markers) for w in warnings)

    state["schemaVersion"] = SCHEMA_VERSION
    # Preserve degraded monitor status; do not turn start/sampler failure into "exit".
    if prior_status == "error" or has_fatal_marker:
        state["status"] = "error"
    elif prior_status == "partial":
        state["status"] = "partial"
    elif "no_sampler_state" in warnings and status == "exit":
        state["status"] = "partial"
    else:
        state["status"] = status
    state["finishedAt"] = utc_now()
    state["exitCode"] = exit_code_int

    # normalize network keys
    net = state.get("network")
    if not isinstance(net, dict):
        net = summarize({})
        state["network"] = net
    net.setdefault("domains", [])
    net.setdefault("connections", [])
    net.setdefault("uniqueIps", [])
    net.setdefault("uniquePorts", [])
    net.setdefault("totalEvents", 0)
    if "dnsDeferred" not in net:
        net["dnsDeferred"] = bool(state.get("monitor"))

    # dns_deferred only when network monitoring is actually active
    if state.get("monitor"):
        if "dns_deferred" not in warnings:
            warnings.append("dns_deferred (domain names not captured in v1; only connection endpoints)")
        # flag DNS port activity
        try:
            has_dns = any(int(c.get("port", 0)) == 53 for c in (net.get("connections") or []))
            if has_dns and "dns_port_53_observed" not in warnings:
                warnings.append("dns_port_53_observed: connections to port 53 seen (resolver/DNS traffic likely)")
        except Exception:
            pass
    else:
        warnings = [w for w in warnings if w != "dns_deferred" and not str(w).startswith("dns_deferred") and w != "dns_port_53_observed"]
        net["status"] = "disabled"
        net["connections"] = []
        net["uniqueIps"] = []
        net["uniquePorts"] = []
        net["totalEvents"] = 0
        net["domains"] = []

    net["status"] = "active" if state.get("monitor") else "disabled"
    net["disabled"] = not bool(state.get("monitor"))

    monitor_fs = bool(state.get("monitorFs"))
    fs_available = monitor_fs and not _strace_missing(out, monitor_fs)
    fs = state.get("filesystem")
    if not isinstance(fs, dict):
        fs = {}
    fs["enabled"] = monitor_fs
    fs["available"] = fs_available
    if monitor_fs and fs_available:
        fs["status"] = "active"
        fs["traceFile"] = "fs.trace"
        fs_summary, fs_timeline, fs_truncated = summarize_fs_trace(out)
        fs["reads"] = fs_summary["reads"]
        fs["writes"] = fs_summary["writes"]
        fs["execs"] = fs_summary["execs"]
        fs["denied"] = fs_summary["denied"]
        if fs_truncated:
            warnings.append("fs_summary_truncated: some paths omitted (limit reached)")
        # merge timeline
        try:
            existing = state.get("timeline")
            if not isinstance(existing, list):
                existing = []
            state["timeline"] = existing + fs_timeline
        except Exception:
            state["timeline"] = fs_timeline
    elif monitor_fs and not fs_available:
        fs["status"] = "unavailable"
        fs["traceFile"] = None
        fs.setdefault("reads", _empty_fs_summary()["reads"])
        fs.setdefault("writes", _empty_fs_summary()["writes"])
        fs.setdefault("execs", _empty_fs_summary()["execs"])
        fs.setdefault("denied", _empty_fs_summary()["denied"])
        warnings[:] = [w for w in warnings if w != "fs_strace_best_effort"]
        if "strace_missing" not in warnings:
            warnings.append("strace_missing")
        if state.get("status") == "exit":
            state["status"] = "partial"
    else:
        fs["status"] = "disabled"
        fs["traceFile"] = None
        fs.setdefault("reads", _empty_fs_summary()["reads"])
        fs.setdefault("writes", _empty_fs_summary()["writes"])
        fs.setdefault("execs", _empty_fs_summary()["execs"])
        fs.setdefault("denied", _empty_fs_summary()["denied"])
    state["filesystem"] = fs
    # resources (best-effort)
    try:
        res = state.get("resources")
        if not isinstance(res, dict):
            res = {"available": False, "samples": [], "notes": []}
        snap = _collect_resource_snapshot()
        if snap is not None:
            samples = res.get("samples")
            if not isinstance(samples, list):
                samples = []
            samples.append(snap)
            res["samples"] = samples[-60:]
            res["available"] = True
            res.setdefault("notes", [])
        state["resources"] = res
    except Exception:
        state["resources"] = {"available": False, "samples": [], "notes": ["resource collection failed"]}
    # cap timeline
    try:
        tl = state.get("timeline")
        if isinstance(tl, list) and len(tl) > MAX_PROCESS_TIMELINE:
            state["timeline"] = tl[-MAX_PROCESS_TIMELINE:]
    except Exception:
        pass
    state["warnings"] = warnings

    atomic_write_json(os.path.join(out, "monitor-report.json"), state)
    return 0


def main(argv: list[str]) -> int:
    parser = argparse.ArgumentParser(prog="sandbox-monitor.py")
    sub = parser.add_subparsers(dest="cmd", required=True)

    p_start = sub.add_parser("start")
    p_start.add_argument("--out", required=True)
    p_start.add_argument("--monitor", default="0")
    p_start.add_argument("--monitor-fs", default="0")
    p_start.set_defaults(func=cmd_start)

    p_fin = sub.add_parser("finalize")
    p_fin.add_argument("--out", required=True)
    p_fin.add_argument("--status", default="exit")
    p_fin.add_argument("--exit-code", default=None)
    p_fin.add_argument("--monitor", default=None)
    p_fin.add_argument("--monitor-fs", default=None)
    p_fin.set_defaults(func=cmd_finalize)

    args = parser.parse_args(argv)
    return int(args.func(args))


if __name__ == "__main__":
    try:
        sys.exit(main(sys.argv[1:]))
    except Exception as e:
        # Never fail loudly; best-effort.
        print(f"[sandbox-monitor] error: {e}", file=sys.stderr)
        sys.exit(1)
