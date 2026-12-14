import { For, Show, createMemo, createSignal } from 'solid-js'
import { t } from '../i18n'
import type { CoverageEntry, Finding, MonitorReport, NormalizedEvent, ProcessRecord } from '../lib/api'

export interface MonitorRawLinks {
  events?: string
  fsTrace?: string
  report?: string
}

interface Props {
  report: MonitorReport | any
  rawLinks?: MonitorRawLinks
}

const STATUS_RANK: Record<string, number> = {
  error: 4,
  partial: 3,
  disabled: 2,
  complete: 1,
}

const KNOWN_COVERAGE_STATUSES = new Set(['error', 'partial', 'disabled', 'complete'])

function normalizeCoverageStatus(status: unknown): string {
  const s = String(status ?? '').trim().toLowerCase()
  if (KNOWN_COVERAGE_STATUSES.has(s)) return s
  // Unknown coverage status is treated conservatively as partial.
  return 'partial'
}

export function deriveOverallStatus(report: any): string {
  const coverage = Array.isArray(report?.coverage) ? (report.coverage as CoverageEntry[]) : []
  if (coverage.length === 0) {
    const s = String(report?.status ?? '').trim()
    return s || 'unknown'
  }
  const normalized = coverage.map((c) => normalizeCoverageStatus(c?.status))
  const hasEnabled = normalized.some((s) => s !== 'disabled')
  if (!hasEnabled) return 'disabled'
  // Precedence from spec: error > partial > disabled > complete for enabled mechanisms.
  // Only return complete when every enabled mechanism is explicitly complete.
  let worstEnabled = 'complete'
  for (const s of normalized) {
    if (s === 'disabled') continue
    if ((STATUS_RANK[s] ?? 0) > (STATUS_RANK[worstEnabled] ?? 0)) worstEnabled = s
  }
  return worstEnabled
}

function statusBadgeClass(status: string): string {
  const s = status.toLowerCase()
  if (s === 'error') return 'bg-red-100 text-red-800 dark:bg-red-900/40 dark:text-red-200'
  if (s === 'partial') return 'bg-amber-100 text-amber-800 dark:bg-amber-900/40 dark:text-amber-200'
  if (s === 'disabled') return 'bg-neutral-100 text-neutral-700 dark:bg-neutral-800 dark:text-neutral-300'
  if (s === 'complete') return 'bg-green-100 text-green-800 dark:bg-green-900/40 dark:text-green-200'
  return 'bg-neutral-100 text-neutral-700 dark:bg-neutral-800 dark:text-neutral-300'
}

function severityBadgeClass(sev: string): string {
  const s = sev.toLowerCase()
  if (s === 'high' || s === 'critical') return 'bg-red-100 text-red-800 dark:bg-red-900/40 dark:text-red-200'
  if (s === 'medium') return 'bg-amber-100 text-amber-800 dark:bg-amber-900/40 dark:text-amber-200'
  if (s === 'low') return 'bg-blue-100 text-blue-800 dark:bg-blue-900/40 dark:text-blue-200'
  return 'bg-neutral-100 text-neutral-700 dark:bg-neutral-800 dark:text-neutral-300'
}

function eventLabel(ev: NormalizedEvent | any): string {
  const ts = ev?.ts ? String(ev.ts) : ''
  const type = ev?.type ? String(ev.type) : ''
  const src = ev?.source ? String(ev.source) : ''
  const path = ev?.payload?.path ?? ev?.path
  const ip = ev?.payload?.ip ?? ev?.ip
  const port = ev?.payload?.port ?? ev?.port
  const extra = path ? String(path) : ip ? `${String(ip)}:${String(port ?? '')}` : ''
  return [ts, src ? `[${src}]` : '', type, extra].filter(Boolean).join(' ')
}

function findingEventIds(f: Finding): string[] {
  const ids = [...(Array.isArray(f.relatedEventIDs) ? f.relatedEventIDs : []), ...(Array.isArray(f.evidenceRefs) ? f.evidenceRefs : [])]
  return ids.map((x) => String(x)).filter(Boolean)
}

function eventSeverity(ev: any): string {
  const raw = ev?.severity ?? ev?.payload?.severity ?? ev?.payload?.level
  const s = String(raw ?? '').trim().toLowerCase()
  return s || 'unknown'
}

export default function MonitorReportView(props: Props) {
  const [timelineType, setTimelineType] = createSignal('all')
  const [timelineSeverity, setTimelineSeverity] = createSignal('all')
  const [severityFilter, setSeverityFilter] = createSignal('all')
  const [selectedFinding, setSelectedFinding] = createSignal<string | null>(null)
  const [highlightedEvent, setHighlightedEvent] = createSignal<string | null>(null)

  const r = () => props.report as any
  const net = () => r()?.network || {}
  const fs = () => r()?.filesystem || {}
  const res = () => r()?.resources || {}
  const timeline = () => (Array.isArray(r()?.timeline) ? r().timeline : []) as NormalizedEvent[]
  const warnings = () => (Array.isArray(r()?.warnings) ? r().warnings : []) as string[]
  const coverage = () => (Array.isArray(r()?.coverage) ? r().coverage : []) as CoverageEntry[]
  const findings = () => (Array.isArray(r()?.findings) ? r().findings : []) as Finding[]
  const processes = () => (Array.isArray(r()?.processes) ? r().processes : []) as ProcessRecord[]

  const overall = () => deriveOverallStatus(r())

  const timelineTypes = createMemo(() => {
    const set = new Set<string>()
    for (const ev of timeline()) {
      const type = String(ev?.type ?? '').trim()
      if (type) set.add(type)
    }
    return Array.from(set).sort()
  })

  const timelineSeverities = createMemo(() => {
    const set = new Set<string>()
    for (const ev of timeline()) {
      set.add(eventSeverity(ev))
    }
    return Array.from(set).sort()
  })

  const filteredTimeline = createMemo(() => {
    const type = timelineType()
    const sev = timelineSeverity()
    const all = timeline()
    let filtered = type === 'all' ? all : all.filter((ev) => String(ev?.type ?? '') === type)
    if (sev !== 'all') {
      filtered = filtered.filter((ev) => eventSeverity(ev) === sev)
    }
    return filtered.slice(-200)
  })

  const severities = createMemo(() => {
    const set = new Set<string>()
    for (const f of findings()) {
      const sev = String(f?.severity ?? '').trim()
      if (sev) set.add(sev)
    }
    return Array.from(set).sort()
  })

  const filteredFindings = createMemo(() => {
    const sev = severityFilter()
    const all = findings()
    if (sev === 'all') return all
    return all.filter((f) => String(f?.severity ?? '').toLowerCase() === sev.toLowerCase())
  })

  const processTree = createMemo(() => {
    const all = processes()
    const byPid = new Map<number, ProcessRecord[]>()
    const pids = new Set(all.map((p) => p.pid))
    for (const p of all) {
      const parent = p.ppid
      const key = pids.has(parent) && parent !== p.pid ? parent : 0
      const arr = byPid.get(key) ?? []
      arr.push(p)
      byPid.set(key, arr)
    }
    for (const arr of byPid.values()) arr.sort((a, b) => a.pid - b.pid)
    const out: { p: ProcessRecord; depth: number }[] = []
    const walk = (pid: number, depth: number) => {
      for (const child of byPid.get(pid) ?? []) {
        out.push({ p: child, depth })
        if (depth < 6) walk(child.pid, depth + 1)
      }
    }
    walk(0, 0)
    // include any orphans not reached (cycles/missing root)
    const seen = new Set(out.map((x) => x.p.pid))
    for (const p of all) {
      if (!seen.has(p.pid)) out.push({ p, depth: 0 })
    }
    return out
  })

  function jumpToEvent(eventId: string): void {
    if (!eventId) return
    setHighlightedEvent(eventId)
    requestAnimationFrame(() => {
      const esc = (globalThis as any).CSS?.escape ? (globalThis as any).CSS.escape(eventId) : eventId.replace(/[^a-zA-Z0-9_\-]/g, '\\$&'); const el = document.getElementById(`monitor-event-${esc}`)
      if (el) el.scrollIntoView({ block: 'center', behavior: 'smooth' })
    })
  }

  function jumpToFirstEvidence(f: Finding): void {
    const ids = findingEventIds(f)
    if (ids.length > 0) {
      // if timeline is filtered and target is hidden, reset filters so evidence jump works
      const target = ids[0]!
      const exists = timeline().some((ev) => String(ev?.eventID ?? '') === target)
      if (exists) {
        const ev = timeline().find((e) => String(e?.eventID ?? '') === target)
        if (ev) {
          if (timelineType() !== 'all' && String(ev?.type ?? '') !== timelineType()) {
            setTimelineType('all')
          }
          if (timelineSeverity() !== 'all' && eventSeverity(ev) !== timelineSeverity()) {
            setTimelineSeverity('all')
          }
        }
        requestAnimationFrame(() => jumpToEvent(target))
      } else {
        setHighlightedEvent(target)
      }
    }
  }

  return (
    <div class="min-h-0 flex-1 overflow-auto overflow-x-auto text-sm space-y-4">
      <div class="flex flex-wrap items-center gap-2">
        <span class="font-medium">{t('launcher.monitorOverallStatus')}:</span>
        <span class={`inline-flex rounded px-2 py-0.5 text-xs font-medium ${statusBadgeClass(overall())}`}>{overall()}</span>
        <span class="text-xs text-[#64666a] dark:text-neutral-400">({t('launcher.monitorStatus')}: {String(r()?.status ?? '-')})</span>
      </div>

      <div>
        <p class="font-medium">{t('launcher.monitorCoverage')}</p>
        <Show when={coverage().length > 0} fallback={<p class="text-xs text-[#64666a] dark:text-neutral-400">{t('launcher.monitorNotAvailable')}</p>}>
          <ul class="mt-1 space-y-1 text-xs">
            <For each={coverage()}>
              {(c) => (
                <li class="rounded border border-[#ebebec] dark:border-neutral-800 p-2">
                  <div class="flex flex-wrap items-center gap-2">
                    <span class="font-medium">{String(c.mechanism ?? '-')}</span>
                    <span class={`inline-flex rounded px-1.5 py-0.5 text-[11px] ${statusBadgeClass(String(c.status ?? ''))}`}>{String(c.status ?? '-')}</span>
                    <Show when={c.method}><span class="text-[#64666a] dark:text-neutral-400">{t('launcher.monitorMethod')}: {String(c.method)}</span></Show>
                  </div>
                  <Show when={Array.isArray(c.limitations) && c.limitations.length > 0}>
                    <p class="mt-1 text-[#64666a] dark:text-neutral-400">{t('launcher.monitorLimitations')}: {(c.limitations ?? []).join('; ')}</p>
                  </Show>
                  <Show when={Array.isArray(c.warnings) && c.warnings.length > 0}>
                    <p class="mt-1 text-[#64666a] dark:text-neutral-400">{t('launcher.monitorWarnings')}: {(c.warnings ?? []).join('; ')}</p>
                  </Show>
                </li>
              )}
            </For>
          </ul>
        </Show>
      </div>

      <div>
        <div class="flex flex-wrap items-center gap-2">
          <p class="font-medium">{t('launcher.monitorFindings')}</p>
          <Show when={findings().length > 0}>
            <label class="text-xs text-[#64666a] dark:text-neutral-400">
              {t('launcher.monitorSeverity')}:{' '}
              <select
                class="ml-1 rounded border border-[#d0d2d6] bg-white px-1 py-0.5 text-xs dark:border-neutral-700 dark:bg-neutral-900"
                value={severityFilter()}
                onChange={(e) => setSeverityFilter(e.currentTarget.value)}
              >
                <option value="all">{t('launcher.monitorTimelineAll')}</option>
                <For each={severities()}>{(s) => <option value={s.toLowerCase()}>{s}</option>}</For>
              </select>
            </label>
          </Show>
        </div>
        <Show when={filteredFindings().length > 0} fallback={<p class="text-xs text-[#64666a] dark:text-neutral-400">{t('launcher.monitorNoFindings')}</p>}>
          <ul class="mt-1 space-y-2 text-xs">
            <For each={filteredFindings()}>
              {(f, i) => {
                const fid = String(f.id ?? f.ruleID ?? f.title ?? `finding-${i()}`)
                const isOpen = () => selectedFinding() === fid
                const evIds = findingEventIds(f)
                return (
                  <li class="rounded border border-[#ebebec] dark:border-neutral-800 p-2">
                    <div class="flex flex-wrap items-center gap-2">
                      <span class={`inline-flex rounded px-1.5 py-0.5 text-[11px] ${severityBadgeClass(String(f.severity ?? ''))}`}>{String(f.severity ?? 'unknown')}</span>
                      <span class="font-medium">{String(f.title ?? f.ruleID ?? f.id ?? '-')}</span>
                      <Show when={f.ruleID}><span class="text-[#64666a] dark:text-neutral-400">{t('launcher.monitorRule')}: {String(f.ruleID)}</span></Show>
                      <Show when={f.confidence}><span class="text-[#64666a] dark:text-neutral-400">{t('launcher.monitorConfidence')}: {String(f.confidence)}</span></Show>
                      <button type="button" class="underline text-[#005fb9]" onClick={() => setSelectedFinding(isOpen() ? null : fid)}>
                        {isOpen() ? t('launcher.monitorHideDetails') : t('launcher.monitorShowDetails')}
                      </button>
                      <Show when={evIds.length > 0}>
                        <button type="button" class="underline text-[#005fb9]" onClick={() => { setSelectedFinding(fid); jumpToFirstEvidence(f) }}>
                          {t('launcher.monitorJumpToEvidence')}
                        </button>
                      </Show>
                    </div>
                    <Show when={isOpen()}>
                      <div class="mt-2 space-y-1 text-[#3d4045] dark:text-neutral-300">
                        <Show when={f.description}><p>{String(f.description)}</p></Show>
                        <Show when={f.affectedProcess}><p><span class="font-medium">{t('launcher.monitorAffectedProcess')}:</span> {String(f.affectedProcess)}</p></Show>
                        <Show when={f.firstSeen || f.lastSeen}>
                          <p>
                            <Show when={f.firstSeen}><span>{t('launcher.monitorFirstSeen')}: {String(f.firstSeen)} </span></Show>
                            <Show when={f.lastSeen}><span>{t('launcher.monitorLastSeen')}: {String(f.lastSeen)}</span></Show>
                          </p>
                        </Show>
                        <Show when={evIds.length > 0}>
                          <div>
                            <p class="font-medium">{t('launcher.monitorRelatedEvents')}:</p>
                            <ul class="mt-1 list-disc pl-5">
                              <For each={evIds}>
                                {(id) => (
                                  <li>
                                    <button type="button" class="underline text-[#005fb9] break-all" onClick={() => jumpToEvent(id)}>{id}</button>
                                  </li>
                                )}
                              </For>
                            </ul>
                          </div>
                        </Show>
                        <Show when={Array.isArray(f.suggestedNextSteps) && f.suggestedNextSteps.length > 0}>
                          <div>
                            <p class="font-medium">{t('launcher.monitorSuggestedNextSteps')}:</p>
                            <ul class="mt-1 list-disc pl-5">
                              <For each={f.suggestedNextSteps ?? []}>{(s) => <li>{s}</li>}</For>
                            </ul>
                          </div>
                        </Show>
                      </div>
                    </Show>
                  </li>
                )
              }}
            </For>
          </ul>
        </Show>
      </div>

      <div>
        <p class="font-medium">{t('launcher.monitorProcesses')}</p>
        <Show when={processes().length > 0} fallback={<p class="text-xs text-[#64666a] dark:text-neutral-400">{t('launcher.monitorNoProcesses')}</p>}>
          <ul class="mt-1 space-y-1 text-xs font-mono">
            <For each={processTree().slice(0, 200)}>
              {(item) => (
                <li style={{ 'padding-left': `${item.depth * 16}px` }} class="break-all">
                  <span class="text-[#64666a] dark:text-neutral-400">{item.depth > 0 ? '└ ' : ''}</span>
                  <span>pid {item.p.pid}</span>
                  <Show when={item.p.ppid !== undefined}><span class="text-[#64666a] dark:text-neutral-400"> ppid {item.p.ppid}</span></Show>
                  <Show when={item.p.exePath || item.p.cmdline}><span> — {String(item.p.exePath || item.p.cmdline)}</span></Show>
                </li>
              )}
            </For>
          </ul>
          <Show when={processTree().length > 200}>
            <p class="text-xs text-[#64666a] mt-1">… {processTree().length - 200} more</p>
          </Show>
        </Show>
      </div>

      <div>
        <div class="flex flex-wrap items-center gap-2">
          <p class="font-medium">{t('launcher.monitorTimeline')}</p>
          <label class="text-xs text-[#64666a] dark:text-neutral-400">
            {t('launcher.monitorTimelineFilter')}:{' '}
            <select
              class="ml-1 rounded border border-[#d0d2d6] bg-white px-1 py-0.5 text-xs dark:border-neutral-700 dark:bg-neutral-900"
              value={timelineType()}
              onChange={(e) => setTimelineType(e.currentTarget.value)}
            >
              <option value="all">{t('launcher.monitorTimelineAll')}</option>
              <For each={timelineTypes()}>{(type) => <option value={type}>{type}</option>}</For>
            </select>
          </label>
          <label class="text-xs text-[#64666a] dark:text-neutral-400">
            {t('launcher.monitorSeverity')}:{' '}
            <select
              class="ml-1 rounded border border-[#d0d2d6] bg-white px-1 py-0.5 text-xs dark:border-neutral-700 dark:bg-neutral-900"
              value={timelineSeverity()}
              onChange={(e) => setTimelineSeverity(e.currentTarget.value)}
            >
              <option value="all">{t('launcher.monitorTimelineAll')}</option>
              <For each={timelineSeverities()}>{(sev) => <option value={sev}>{sev}</option>}</For>
            </select>
          </label>
        </div>
        <Show when={filteredTimeline().length > 0} fallback={<p class="text-xs text-[#64666a] dark:text-neutral-400">{t('launcher.monitorNoTimeline')}</p>}>
          <ul class="mt-1 list-disc space-y-1 pl-5 text-xs">
            <For each={filteredTimeline()}>
              {(ev) => {
                const id = String(ev?.eventID ?? '')
                const isHighlighted = () => highlightedEvent() !== null && highlightedEvent() === id && id !== ''
                return (
                  <li
                    id={id ? `monitor-event-${id}` : undefined}
                    class={isHighlighted() ? 'rounded bg-yellow-100 dark:bg-yellow-900/40 px-1' : ''}
                  >
                    <span class="break-all">{eventLabel(ev)}</span>
                    <Show when={id}><span class="ml-1 text-[#64666a] dark:text-neutral-500">[{id}]</span></Show>
                  </li>
                )
              }}
            </For>
          </ul>
        </Show>
      </div>

      <div>
        <p class="font-medium">{t('launcher.monitorTotals')}</p>
        <p class="text-xs text-[#64666a] dark:text-neutral-400">
          events: {String(net()?.totalEvents ?? 0)} · unique IPs: {Array.isArray(net()?.uniqueIps) ? net().uniqueIps.length : 0} · unique ports: {Array.isArray(net()?.uniquePorts) ? net().uniquePorts.length : 0}
          {net()?.dnsDeferred ? ' · DNS: deferred (v1)' : ''}
        </p>
      </div>

      <div>
        <p class="font-medium">{t('launcher.monitorConnections')}</p>
        <Show when={Array.isArray(net()?.connections) && net().connections.length > 0} fallback={<p class="text-xs text-[#64666a] dark:text-neutral-400">-</p>}>
          <ul class="mt-1 list-disc space-y-1 pl-5 text-xs">
            <For each={(net().connections ?? []).slice(0, 100)}>
              {(c: any) => <li>{String(c.ip ?? c.address ?? '-')}:{String(c.port ?? '-')} {c.proto ? `(${c.proto})` : ''} · count {String(c.count ?? 1)}{c.firstSeen ? ` · ${String(c.firstSeen)}` : ''}{c.pid ? ` · pid ${String(c.pid)}` : ''}{c.processKey ? ` · ${String(c.processKey)}` : ''}</li>}
            </For>
          </ul>
          <Show when={(net().connections ?? []).length > 100}>
            <p class="text-xs text-[#64666a] mt-1">… {(net().connections ?? []).length - 100} more</p>
          </Show>
        </Show>
      </div>

      <div>
        <p class="font-medium">{t('launcher.monitorFilesystem')}</p>
        <p class="text-xs text-[#64666a] dark:text-neutral-400">status: {String(fs()?.status ?? '-')} · enabled: {String(fs()?.enabled ?? false)} · available: {String(fs()?.available ?? false)}</p>
        <Show when={fs()?.enabled && (fs()?.reads?.paths?.length || fs()?.writes?.paths?.length || fs()?.execs?.paths?.length || fs()?.denied?.paths?.length)}>
          <div class="mt-1 text-xs space-y-1">
            <Show when={fs()?.execs?.paths?.length}><p>execs ({fs()?.execs?.count ?? fs()?.execs?.paths?.length ?? 0}): {(fs()?.execs?.paths ?? []).slice(0, 20).join(', ')}{(fs()?.execs?.paths?.length ?? 0) > 20 ? ' …' : ''}</p></Show>
            <Show when={fs()?.writes?.paths?.length}><p>writes ({fs()?.writes?.count ?? fs()?.writes?.paths?.length ?? 0}): {(fs()?.writes?.paths ?? []).slice(0, 20).join(', ')}{(fs()?.writes?.paths?.length ?? 0) > 20 ? ' …' : ''}</p></Show>
            <Show when={fs()?.reads?.paths?.length}><p>reads ({fs()?.reads?.count ?? fs()?.reads?.paths?.length ?? 0}): {(fs()?.reads?.paths ?? []).slice(0, 15).join(', ')}{(fs()?.reads?.paths?.length ?? 0) > 15 ? ' …' : ''}</p></Show>
            <Show when={fs()?.denied?.paths?.length}><p>denied ({fs()?.denied?.count ?? fs()?.denied?.paths?.length ?? 0}): {(fs()?.denied?.paths ?? []).slice(0, 15).join(', ')}{(fs()?.denied?.paths?.length ?? 0) > 15 ? ' …' : ''}</p></Show>
          </div>
        </Show>
      </div>

      <Show when={res()?.available && Array.isArray(res()?.samples) && res().samples.length > 0}>
        <div>
          <p class="font-medium">{t('launcher.monitorResources')}</p>
          <p class="text-xs text-[#64666a] dark:text-neutral-400">samples: {(res()?.samples ?? []).length}</p>
        </div>
      </Show>

      <Show when={warnings().length > 0}>
        <div>
          <p class="font-medium">{t('launcher.monitorWarnings')}</p>
          <ul class="mt-1 list-disc space-y-1 pl-5 text-xs">
            <For each={warnings()}>{(w: string) => <li>{w}</li>}</For>
          </ul>
        </div>
      </Show>

      <Show when={r()?.integrity}>
        <div>
          <p class="font-medium">{t('launcher.monitorIntegrity')}</p>
          <pre class="mt-1 whitespace-pre-wrap break-all text-xs text-[#64666a] dark:text-neutral-400">{JSON.stringify(r().integrity, null, 2)}</pre>
        </div>
      </Show>

      <Show when={props.rawLinks && (props.rawLinks.events || props.rawLinks.fsTrace || props.rawLinks.report)}>
        <div class="text-xs">
          <p class="font-medium mb-1">{t('launcher.monitorRawLogs')}</p>
          <div class="flex flex-wrap gap-3">
            <Show when={props.rawLinks?.events}><a class="underline text-[#005fb9]" href={props.rawLinks!.events} target="_blank" rel="noreferrer">events.jsonl</a></Show>
            <Show when={props.rawLinks?.fsTrace}><a class="underline text-[#005fb9]" href={props.rawLinks!.fsTrace} target="_blank" rel="noreferrer">fs.trace</a></Show>
            <Show when={props.rawLinks?.report}><a class="underline text-[#005fb9]" href={props.rawLinks!.report} target="_blank" rel="noreferrer">monitor-report.json</a></Show>
          </div>
        </div>
      </Show>
    </div>
  )
}
