# Monitoring

app-sandbox can collect best-effort runtime evidence for a sandboxed run and
present a host-owned assessment report. Monitoring is designed to be
explainable and bounded: it never prevents app start, and collection/analysis
failures are reported as warnings/partial/error coverage rather than fatal
errors.

## Defaults and flags

- **Network/process monitoring is enabled by default** when a run is monitored.
  Disable it with `--no-monitor` (CLI) / `monitor: false` (spec). When
  `monitor` is disabled, process inventory, network attribution, and finding
  analysis do not run.
- **Process inventory is on when `monitor` is enabled.** The in-container
  collector samples `/proc` (best-effort, bounded) to record process context and
  to attribute observed network sockets to processes when possible.
- **Filesystem monitoring is opt-in.** Enable with `--monitor-fs`; disable with
  `--no-monitor-fs`. `monitor_fs` remains off by default.
- **No new capabilities for network-only monitoring.** Network/process
  observation uses `/proc` sampling and adds no extra Linux capabilities.
- **`SYS_PTRACE` is added only when both `monitor` and `monitor_fs` are
  enabled.** This is required for the `strace`-based filesystem trace and means
  reduced isolation; treat FS monitoring as an explicit opt-in diagnostic mode.
- **No `NET_RAW` / `NET_BIND_SERVICE`**, no host eBPF/Falco/Tracee default path,
  and no privileged container.

## Artifacts and ownership

Monitoring uses two artifact layers:

1. **Raw collector artifacts (container-writable, mounted monitor dir).** The
   in-container Python helper (`assets/monitor-helper.py`) writes best-effort raw
   evidence under the mounted monitor directory (for example
   `monitor-report.json`, `events.jsonl`, and `fs.trace`). These files are
   treated as collector input and may be incomplete or tampered with by the
   monitored workload.
2. **Host-owned enriched report (host-controlled).** A Go host-side finalizer
   (`internal/monitoranalysis`) reads the raw collector artifacts, normalizes
   events, computes coverage/status and deterministic findings, and atomically
   writes an enriched report to a host-controlled path **outside** the mounted
   monitor dir:
   `stateDir/monitor-reports/<containerName>.json`.

The web API serves the host-owned enriched report when present and falls back to
the legacy collector `monitor-report.json` only for pre-migration reads. Raw
endpoints continue to serve raw collector artifacts (`monitor-report.json`,
`events.jsonl`, `fs.trace`).

For active/detached runs, the host may perform a bounded refresh finalization so
the report is observable while the container is still running; exit-path
finalization is the final pass.

## Report schema and status semantics

- Enriched host-owned reports emit `schemaVersion: 2`. Raw collector reports may
  remain v1.
- Readers/UI tolerate v1 and missing v2 fields (`coverage`, `findings`,
  `processes`, `integrity`, etc.). Missing fields are rendered as unavailable /
  empty state, not as positive evidence.
- **Overall monitoring status is derived from coverage**, not from finding
  count. Precedence for enabled mechanisms is: `error` > `partial` > `disabled`
  > `complete` (with unavailable enabled mechanisms treated as partial for
  status).
- **“No findings observed” is not “safe/clean”.** A run can have no findings
  while monitoring is partial, unavailable, or errored; the coverage/status must
  be read alongside findings.

## Redaction, truncation, and bounds

Monitoring is bounded to limit overhead and to reduce accidental secret
exposure, but it is still best-effort.

- **Cmdline redaction is applied before persisting process context** to
  collector artifacts and again by Go analysis/finalization as defense in depth.
  Sensitive values are replaced with `[REDACTED]` for obvious secret carriers,
  including `--password*`, `--token*`, `--secret*`, `--api-key*` flags,
  secret-like env-style assignments (`*_KEY`, `*_TOKEN`, `*_SECRET`,
  `*_PASSWORD`), URL userinfo, and secret-like query params (`token`, `key`,
  `password`, `secret`). argv0 and non-sensitive arguments are preserved where
  possible.
- **Residual risk remains:** unknown secret forms may still appear; operators
  should review raw artifacts with care.
- **Truncation/caps are explicit.** The collector enforces bounded limits such as
  max processes/events/cmdline/path lengths, exe hash size/time budget, and max
  process timeline contributions. When limits are hit or data is skipped, the
  report records truncation/skip counters and warnings (no silent drop).

Current collector caps (see `assets/monitor-helper.py`):

| Limit | Value |
|---|---:|
| `MAX_PROCESSES` | 512 |
| `MAX_PROCESS_EVENTS` | 4096 |
| `MAX_CMDLINE_LEN` | 4096 chars |
| `MAX_PATH_LEN` | 1024 chars |
| `MAX_EXE_HASH_BYTES` | 33554432 (32 MiB) |
| `MAX_EXE_HASH_TIME_MS` | 250 ms |
| `MAX_PROCESS_TIMELINE` | 2048 |

## Limitations

- Process/network observation is polling/sampling based; short-lived
  processes/connections can be missed.
- Socket-to-process attribution is best-effort and may be `unknown`/low
  confidence; missing attribution is reported as a limitation, not as proof of
  absence.
- Filesystem monitoring is best-effort (`strace`) and only covers runs where it
  was explicitly enabled.
- DNS visibility is limited/deferred (see `dns_deferred` warnings and the
  monitoring improvement spec); port-53 observation is not full DNS query/name
  capture.
- Reports are evidence for operator review, not a definitive malware verdict.

## Related

- `docs/monitoring-improvement-spec.md` — design/spec for monitoring
  improvements and deferred milestones (DNS visibility, retention/quotas/exports).
- `docs/superpowers/plans/2026-12-11-monitoring-improvement.md` — implementation
  plan.
