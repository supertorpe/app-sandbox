import type { JSX } from 'solid-js'
import { For, Show, createSignal, onCleanup, onMount } from 'solid-js'
import { A } from '@solidjs/router'
import { ApiError, apiDelete, apiGet, apiPost, dashboardVncUrl, encodePathSegment, fetchRunHistory, fetchRunMonitor, fetchSessionMonitor } from '../lib/api'
import type { RunIndex } from '../lib/api'
import { DEFAULT_POLL_INTERVAL_MS, usePoll } from '../lib/polling'
import { showToast } from '../lib/toast'
import { t } from '../i18n/index'
import { Activity, ExternalLink, Eye, Monitor, ScrollText, Square, Trash2 } from '../components/icons'
import ConfirmDialog from '../components/ConfirmDialog'
import MonitorReportView from '../components/MonitorReportView'

/** `session.SessionRow` on the wire — Go field names (the struct has no tags). */
interface SessionRow {
  Name: string
  Status: string
  App: string
  Profile: string
  Created: string
  URL: string
}

/** The slice of `webserver.RunState` this page needs for the §7.5 rule. */
interface RunState {
  id: string
  state: string
  novnc_url?: string
  container_name?: string
}

/** docker ps statuses that mean "the container is up". */
const ACTIVE_STATUS = /^Up\b/
/** Run states that mean "the run is live" (manager.go state machine). */
const ACTIVE_RUN_STATES = new Set(['launching', 'building', 'ready'])

function messageOf(error: unknown): string {
  return error instanceof Error ? error.message : String(error)
}

/** Raw text GET — the inspect endpoint answers JSON *or* plain text. */
async function fetchText(path: string): Promise<string> {
  const res = await fetch(path)
  if (!res.ok) throw new Error(`request failed (${res.status})`)
  return res.text()
}

export default function Sessions(): JSX.Element {
  const [rows, setRows] = createSignal<SessionRow[] | null>(null) // null = loading
  const [runs, setRuns] = createSignal<RunState[]>([])
  const [runHistory, setRunHistory] = createSignal<RunIndex[]>([])
  const [inspect, setInspect] = createSignal<{ name: string; text: string } | null>(null)
  const [monitorView, setMonitorView] = createSignal<{ title: string; loading: boolean; report: any | null; notFound: boolean; runId?: string } | null>(null)
  const [confirmRemove, setConfirmRemove] = createSignal<string | null>(null)

  /** Set in onCleanup: no response may touch signals after unmount. */
  let disposed = false

  /**
   * One refresh of both lists. The sessions list is authoritative: if it
   * fails on first load we stay in the loading state (the toast explains
   * why — same rule as the Launcher's config list) so the page never claims
   * "no sessions" for a server hiccup. Poll-time failures keep the last
   * good data and simply retry on the next tick. Runs are best-effort and
   * follow SessionDetail's refreshRuns rule: a failed fetch keeps the
   * previous list, so a blip during `launching` (no `Up` rows yet) cannot
   * wipe the runs and stall the §7.5 conditional poller until remount.
   */
  async function refresh(): Promise<void> {
    try {
      const [sessionRows, runStates, history] = await Promise.all([
        apiGet<SessionRow[]>('/api/sessions'),
        apiGet<RunState[]>('/api/runs').catch(() => null),
        fetchRunHistory().catch(() => null),
      ])
      if (disposed) return
      setRows(sessionRows)
      if (runStates !== null) setRuns(runStates)
      if (history !== null) setRunHistory(history)
    } catch (error) {
      if (disposed || rows() !== null) return
      showToast({
        id: 'sessions-list',
        type: 'error',
        title: t('sessions.toastListFailed'),
        description: messageOf(error),
      })
    }
  }

  /**
   * §7.5 conditional rule: poll only while something is running or a run is
   * launching. Before the first successful load (`rows() === null`) we keep
   * polling so a transient failure recovers on its own.
   */
  const anythingActive = (): boolean =>
    (rows()?.some((row) => ACTIVE_STATUS.test(row.Status)) ?? false) ||
    runs().some((run) => ACTIVE_RUN_STATES.has(run.state))

  usePoll(
    () => refresh(),
    DEFAULT_POLL_INTERVAL_MS,
    () => rows() === null || anythingActive(),
  )

  async function onOpen(row: SessionRow): Promise<void> {
    const popup = window.open('', '_blank')
    try {
      const { url } = await apiPost<{ url: string }>(`/api/sessions/${encodePathSegment(row.Name)}/open`, {})
      if (disposed) {
        popup?.close()
        return
      }
      const safeUrl = dashboardVncUrl(url) ?? (() => { throw new Error('missing VNC URL') })()
      if (popup) popup.location.href = safeUrl
      else window.location.assign(safeUrl)
    } catch (error) {
      popup?.close()
      showToast({
        id: 'sessions-open',
        type: 'error',
        title: t('sessions.toastOpenFailed'),
        description: messageOf(error),
      })
    }
  }

  async function onStop(row: SessionRow): Promise<void> {
    try {
      await apiPost(`/api/sessions/${encodePathSegment(row.Name)}/stop`, {})
      if (disposed) return
      await refresh()
    } catch (error) {
      if (disposed) return
      showToast({
        id: 'sessions-stop',
        type: 'error',
        title: t('sessions.toastStopFailed'),
        description: messageOf(error),
      })
    }
  }

  function onRemove(row: SessionRow): void {
    setConfirmRemove(row.Name)
  }

  function confirmRemoveAction(): void {
    const name = confirmRemove()
    if (!name) return
    setConfirmRemove(null)
    void (async () => {
      try {
        await apiDelete(`/api/sessions/${encodePathSegment(name)}`, { force: 1 })
        if (disposed) return
        showToast({
          id: 'sessions-rm',
          type: 'success',
          title: t('sessions.toastRmDone', { name }),
        })
        await refresh()
      } catch (error) {
        if (disposed) return
        showToast({
          id: 'sessions-rm',
          type: 'error',
          title: t('sessions.toastRmFailed'),
          description: messageOf(error),
        })
      }
    })()
  }

  async function onInspect(row: SessionRow): Promise<void> {
    try {
      const text = await fetchText(`/api/sessions/${encodePathSegment(row.Name)}/inspect`)
      if (disposed) return
      setInspect({ name: row.Name, text })
    } catch (error) {
      if (disposed) return
      showToast({
        id: 'sessions-inspect',
        type: 'error',
        title: t('sessions.toastInspectFailed'),
        description: messageOf(error),
      })
    }
  }

  function closeInspect(): void {
    setInspect(null)
  }

  async function onActivityReport(row: SessionRow): Promise<void> {
    const name = row.Name
    const title = `${t('sessions.activityReport')} — ${name}`
    setMonitorView({ title, loading: true, report: null, notFound: false })
    try {
      const report = await fetchSessionMonitor(name)
      if (disposed) return
      setMonitorView({ title, loading: false, report, notFound: false })
    } catch (error) {
      if (disposed) return
      if (error instanceof ApiError && error.status === 404) {
        setMonitorView({ title, loading: false, report: null, notFound: true })
      } else {
        setMonitorView(null)
        showToast({ id: 'session-monitor', type: 'error', title: t('sessions.monitorLoadFailed'), description: messageOf(error) })
      }
    }
  }

  async function openRunMonitor(run: RunIndex): Promise<void> {
    const title = `${t('launcher.activityReportTitle')} — ${run.container_name}`
    setMonitorView({ title, loading: true, report: null, notFound: false, runId: run.run_id })
    try {
      const report = run.run_id ? await fetchRunMonitor(run.run_id) : await fetchSessionMonitor(run.container_name)
      if (disposed) return
      setMonitorView({ title, loading: false, report, notFound: false, runId: run.run_id })
    } catch (error) {
      if (disposed) return
      if (error instanceof ApiError && error.status === 404) {
        setMonitorView({ title, loading: false, report: null, notFound: true, runId: run.run_id })
      } else {
        setMonitorView(null)
        showToast({ id: 'run-monitor', type: 'error', title: t('sessions.monitorLoadFailed'), description: messageOf(error) })
      }
    }
  }

  function closeMonitorView(): void {
    setMonitorView(null)
  }

  function onDialogKey(event: KeyboardEvent): void {
    if (event.key === 'Escape') {
      if (monitorView() !== null) closeMonitorView()
      else if (inspect() !== null) closeInspect()
    }
  }

  onMount(() => {
    void refresh()
    document.addEventListener('keydown', onDialogKey)
  })

  onCleanup(() => {
    disposed = true
    document.removeEventListener('keydown', onDialogKey)
  })

  return (
    <section
      data-testid="page-sessions"
      aria-busy={rows() === null}
      class="flex flex-col gap-5"
    >
      <div>
        <p class="text-xs font-semibold uppercase tracking-[0.18em] text-sky-700 dark:text-sky-400">app-sandbox</p>
        <h1 class="mt-1 text-2xl font-semibold tracking-tight text-neutral-950 dark:text-neutral-50">{t('nav.sessions')}</h1>
        <p class="mt-1 max-w-2xl text-sm text-[#3d4045] dark:text-neutral-400">{t('sessions.subtitle')}</p>
      </div>

      <Show
        when={rows()}
        fallback={<p class="text-sm text-[#3d4045] dark:text-neutral-400">{t('sessions.loading')}</p>}
      >
        {(list) =>
          list().length === 0 ? (
            <div class="rounded-xl border border-dashed border-[#d8d9da] bg-white/70 px-6 py-10 text-center dark:border-neutral-700 dark:bg-neutral-900/60">
              <Monitor class="mx-auto size-8 text-neutral-400" aria-hidden="true" />
              <p class="mt-3 text-sm font-medium text-neutral-800 dark:text-neutral-200">{t('sessions.empty')}</p>
            </div>
          ) : (
            <div class="overflow-x-auto rounded-xl border border-[#ebebec] bg-white shadow-sm dark:border-neutral-800 dark:bg-neutral-900">
              <table class="table table-hover">
                <thead>
                  <tr>
                    <th>{t('sessions.colName')}</th>
                    <th>{t('sessions.colStatus')}</th>
                    <th>{t('sessions.colApp')}</th>
                    <th>{t('sessions.colProfile')}</th>
                    <th>{t('sessions.colCreated')}</th>
                    <th>{t('sessions.colUrl')}</th>
                    <th>{t('sessions.colActions')}</th>
                  </tr>
                </thead>
                <tbody>
                  <For each={list()}>
                    {(row) => (
                      <tr>
                        <td class="font-medium">{row.Name}</td>
                        <td>{row.Status}</td>
                        <td class="max-w-48 truncate">{row.App}</td>
                        <td>{row.Profile}</td>
                        <td>{row.Created}</td>
                        <td class="max-w-56 truncate">{row.URL}</td>
                        <td>
                          <div class="flex flex-wrap items-center gap-2">
                            <button
                              type="button"
                              class="btn btn-sm btn-framed"
                              aria-label={t('sessions.open')}
                              title={t('sessions.open')}
                              onClick={() => void onOpen(row)}
                            >
                              <ExternalLink class="size-4 shrink-0" aria-hidden="true" />
                            </button>
                            <button
                              type="button"
                              class="btn btn-sm btn-framed"
                              aria-label={t('sessions.stop')}
                              title={t('sessions.stop')}
                              onClick={() => void onStop(row)}
                            >
                              <Square class="size-4 shrink-0" aria-hidden="true" />
                            </button>
                            <button
                              type="button"
                              class="btn btn-sm btn-framed btn-danger-hover"
                              aria-label={t('sessions.rm')}
                              title={t('sessions.rm')}
                              onClick={() => onRemove(row)}
                            >
                              <Trash2 class="size-4 shrink-0" aria-hidden="true" />
                            </button>
                            <button
                              type="button"
                              class="btn btn-sm btn-framed"
                              aria-label={t('sessions.inspect')}
                              title={t('sessions.inspect')}
                              onClick={() => void onInspect(row)}
                            >
                              <Eye class="size-4 shrink-0" aria-hidden="true" />
                            </button>
                            <button
                              type="button"
                              class="btn btn-sm btn-framed"
                              aria-label={t('sessions.activityReport')}
                              title={t('sessions.activityReport')}
                              onClick={() => void onActivityReport(row)}
                            >
                              <Activity class="size-4 shrink-0" aria-hidden="true" />
                            </button>
                            <A
                              class="btn btn-sm btn-framed"
                              href={`/sessions/${row.Name}`}
                              aria-label={t('sessions.logs')}
                              title={t('sessions.logs')}
                            >
                              <ScrollText class="size-4 shrink-0" aria-hidden="true" />
                            </A>
                          </div>
                        </td>
                      </tr>
                    )}
                  </For>
                </tbody>
              </table>
            </div>
          )
        }
      </Show>

      <section class="rounded-xl border border-[#ebebec]/80 bg-white/70 p-4 shadow-sm dark:border-neutral-800/80 dark:bg-neutral-900/50">
        <h2 class="text-sm font-semibold text-[#000000] dark:text-neutral-100">{t('launcher.recentRuns')}</h2>
        <Show when={runHistory().length > 0} fallback={<p class="mt-2 text-sm text-[#64666a] dark:text-neutral-400">{t('launcher.recentRunsEmpty')}</p>}>
          <div class="mt-3 overflow-x-auto">
            <table class="table table-sm">
              <thead>
                <tr>
                  <th>{t('launcher.recentRunsColId')}</th>
                  <th>{t('launcher.recentRunsColContainer')}</th>
                  <th>{t('launcher.recentRunsColApp')}</th>
                  <th>{t('launcher.recentRunsColCreated')}</th>
                  <th>{t('launcher.recentRunsColActions')}</th>
                </tr>
              </thead>
              <tbody>
                <For each={runHistory()}>
                  {(run) => (
                    <tr>
                      <td class="font-mono text-xs">{run.run_id ?? '-'}</td>
                      <td class="text-xs">{run.container_name}</td>
                      <td class="max-w-48 truncate text-xs">{run.app ? (run.app.split('/').pop() ?? run.app) : '-'}</td>
                      <td class="text-xs">{run.created_at}</td>
                      <td>
                        <button
                          type="button"
                          class="btn btn-xs btn-framed"
                          aria-label={t('launcher.activityReport')}
                          title={t('launcher.activityReport')}
                          onClick={() => void openRunMonitor(run)}
                        >
                          <Activity class="size-4 shrink-0" aria-hidden="true" />
                        </button>
                      </td>
                    </tr>
                  )}
                </For>
              </tbody>
            </table>
          </div>
        </Show>
      </section>

      <ConfirmDialog
        open={confirmRemove() !== null}
        title={t('sessions.rmConfirmTitle')}
        message={t('sessions.rmConfirmMessage', { name: confirmRemove() ?? '' })}
        confirmLabel={t('sessions.rm')}
        danger={true}
        onCancel={() => setConfirmRemove(null)}
        onConfirm={confirmRemoveAction}
      />

      <Show when={inspect()}>
        {(data) => (
          <div
            class="fixed inset-0 z-50 flex items-center justify-center bg-black/50 p-4"
            onClick={(event) => {
              if (event.target === event.currentTarget) closeInspect()
            }}
          >
            <div
              role="dialog"
              aria-modal="true"
              aria-label={t('sessions.inspectTitle', { name: data().name })}
              data-testid="inspect-modal"
              class="flex max-h-[80vh] w-full max-w-2xl flex-col gap-3 rounded-lg border border-[#ebebec] bg-white p-4 shadow-lg dark:border-neutral-800 dark:bg-neutral-900"
            >
              <div class="flex items-center justify-between gap-3">
                <h2 class="text-base font-semibold">
                  {t('sessions.inspectTitle', { name: data().name })}
                </h2>
                <button
                  type="button"
                  class="btn btn-sm"
                  aria-label={t('sessions.close')}
                  onClick={closeInspect}
                >
                  {t('sessions.close')}
                </button>
              </div>
              <pre class="min-h-0 flex-1 overflow-auto whitespace-pre-wrap break-all font-mono text-xs text-neutral-800 dark:text-neutral-200">
                {data().text}
              </pre>
            </div>
          </div>
        )}
      </Show>

      <Show when={monitorView()}>
        {(data) => (
          <div
            class="fixed inset-0 z-50 flex items-center justify-center bg-black/50 p-4"
            onClick={(event) => {
              if (event.target === event.currentTarget) closeMonitorView()
            }}
          >
            <div
              role="dialog"
              aria-modal="true"
              aria-label={t('sessions.activityReport')}
              data-testid="monitor-modal"
              class="flex max-h-[85vh] w-full max-w-4xl flex-col gap-3 rounded-lg border border-[#ebebec] bg-white p-4 shadow-lg font-sans dark:border-neutral-800 dark:bg-neutral-900"
            >
              <div class="flex items-center justify-between gap-3">
                <h2 class="text-base font-semibold">{data().title}</h2>
                <button type="button" class="btn btn-sm" aria-label={t('sessions.close')} onClick={closeMonitorView}>
                  {t('sessions.close')}
                </button>
              </div>
              <Show when={data().loading}>
                <p class="text-sm text-[#3d4045] dark:text-neutral-400">{t('launcher.monitorLoading')}</p>
              </Show>
              <Show when={data().notFound}>
                <p class="text-sm text-[#3d4045] dark:text-neutral-400">{t('sessions.monitorNoReport')}</p>
              </Show>
              <Show when={data().report}>
                {(report) => {
                  const rid = data().runId
                  return (
                    <MonitorReportView
                      report={report()}
                      rawLinks={rid ? {
                        events: `/api/runs/${encodePathSegment(rid)}/monitor/raw/events.jsonl`,
                        fsTrace: `/api/runs/${encodePathSegment(rid)}/monitor/raw/fs.trace`,
                        report: `/api/runs/${encodePathSegment(rid)}/monitor/raw/monitor-report.json`,
                      } : undefined}
                    />
                  )
                }}
              </Show>
            </div>
          </div>
        )}
      </Show>
    </section>
  )
}
