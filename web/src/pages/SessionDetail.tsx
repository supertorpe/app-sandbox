import type { JSX } from 'solid-js'
import { Show, createEffect, createSignal, onCleanup, onMount } from 'solid-js'
import { useNavigate, useParams } from '@solidjs/router'
import LogViewer from '../components/LogViewer'
import { ApiError, apiDelete, apiGet, apiPost, dashboardVncUrl, encodePathSegment } from '../lib/api'
import { DEFAULT_POLL_INTERVAL_MS, usePoll } from '../lib/polling'
import { showToast } from '../lib/toast'
import { t } from '../i18n/index'
import { Eye, Square, Trash2 } from '../components/icons'
import ConfirmDialog from '../components/ConfirmDialog'

/** `session.SessionRow` on the wire — Go field names (the struct has no tags). */
interface SessionRow {
  Name: string
  Status: string
  App: string
  Profile: string
  Created: string
  URL: string
}

/** `webserver.RunState` — the pollable state of a dashboard-launched run. */
interface RunState {
  id: string
  state: string
  novnc_url?: string
  container_name?: string
  exit_code?: number
  error?: string
}

const ACTIVE_RUN_STATES = new Set(['launching', 'building', 'ready'])
const TERMINAL_RUN_STATES = new Set(['finished', 'failed', 'detached'])
const ACTIVE_STATUS = /^Up\b/

function messageOf(error: unknown): string {
  return error instanceof Error ? error.message : String(error)
}

function safeNovncUrl(url: string | undefined): string | null {
  return dashboardVncUrl(url)
}

function stateLabelKey(state: string): string {
  switch (state) {
    case 'building':
      return 'launcher.statusBuilding'
    case 'launching':
      return 'launcher.statusLaunching'
    case 'ready':
      return 'launcher.statusReady'
    case 'failed':
      return 'launcher.statusFailed'
    case 'finished':
      return 'launcher.statusFinished'
    case 'detached':
      return 'launcher.statusDetached'
    default:
      return state
  }
}

function stateBadgeClass(state: string): string {
  switch (state) {
    case 'building':
      return 'badge badge-warning'
    case 'launching':
      return 'badge badge-warning'
    case 'ready':
      return 'badge badge-success'
    case 'failed':
      return 'badge badge-error'
    case 'detached':
      return 'badge badge-info'
    default:
      return 'badge badge-neutral'
  }
}

async function fetchText(path: string): Promise<string> {
  const res = await fetch(path)
  if (!res.ok) throw new Error(`request failed (${res.status})`)
  return res.text()
}

/**
 * Session detail: `/sessions/:name`.
 *
 * A dashboard-launched run is matched to the session by `container_name`
 * (available once the run reaches a terminal state) or — for a live run,
 * whose container name the server does not expose mid-run — by the noVNC URL
 * resolved through `POST /sessions/:name/open` (that endpoint only resolves,
 * it never opens a browser). With no match the page renders the plain
 * session view: logs, inspect, stop, rm.
 */
export default function SessionDetail(): JSX.Element {
  const params = useParams()
  const navigate = useNavigate()
  const name = (): string => params.name ?? ''

  const [runs, setRuns] = createSignal<RunState[] | null>(null) // null = loading
  const [rows, setRows] = createSignal<SessionRow[] | null>(null) // null = loading
  const [resolvedUrl, setResolvedUrl] = createSignal<string | null>(null)
  const [audit, setAudit] = createSignal<string | null | undefined>(undefined) // undefined = not fetched yet
  const [inspect, setInspect] = createSignal<{ name: string; text: string } | null>(null)
  const [confirmRemove, setConfirmRemove] = createSignal(false)

  let disposed = false
  let auditFetched = false
  /** Set once the URL-resolution attempt has completed definitively. */
  let resolveTried = false
  let resolveInFlight = false

  const row = (): SessionRow | null => rows()?.find((entry) => entry.Name === name()) ?? null

  /** The run this session belongs to — see the doc comment above. */
  const run = (): RunState | null => {
    const list = runs() ?? []
    const byName = list.find((entry) => entry.container_name === name())
    if (byName) return byName
    const url = resolvedUrl()
    if (url === null) return null
    return (
      list.find((entry) => entry.novnc_url === url || dashboardVncUrl(entry.novnc_url) === url) ?? null
    )
  }

  async function refreshRuns(): Promise<void> {
    try {
      const next = await apiGet<RunState[]>('/api/runs')
      if (disposed) return
      setRuns(next)
    } catch {
      // Keep the last known state; first-load failures leave runs as null so
      // activePoll() keeps retrying (same rule as refreshRows).
      if (disposed) return
    }
  }

  async function refreshRows(): Promise<void> {
    try {
      const next = await apiGet<SessionRow[]>('/api/sessions')
      if (disposed) return
      setRows(next)
    } catch (error) {
      if (disposed) return
      // First-load failure: stay in the loading state and say why (the same
      // rule as the Sessions page) — never fake a "not found" for a server
      // hiccup. Poll-time failures keep the last good list.
      if (rows() === null) {
        showToast({
          id: 'session-load',
          type: 'error',
          title: t('session.toastLoadFailed'),
          description: messageOf(error),
        })
      }
    }
  }

  async function load(): Promise<void> {
    await Promise.all([refreshRuns(), refreshRows()])
  }

  /**
   * §7.5 conditional rule for this page: poll while our run is live, while
   * an unmapped live run might still be ours, while our session is up, or
   * while either list has never loaded (transient-failure recovery).
   */
  const activePoll = (): boolean => {
    if (rows() === null || runs() === null) return true
    const current = run()
    if (current !== null) return ACTIVE_RUN_STATES.has(current.state)
    if ((runs() ?? []).some((entry) => ACTIVE_RUN_STATES.has(entry.state))) return true
    const session = row()
    return session !== null && ACTIVE_STATUS.test(session.Status)
  }

  usePoll(
    async () => {
      await Promise.all([refreshRuns(), refreshRows()])
    },
    DEFAULT_POLL_INTERVAL_MS,
    activePoll,
  )

  /**
   * Map a live run onto this session through its noVNC URL. Attempted while a
   * live run exists that the container name could not match (mid-run the server
   * exposes no `container_name`). Retries on transient failures.
   */
  createEffect(() => {
    const list = runs()
    const sessionRows = rows()
    if (resolveTried || resolveInFlight || list === null || sessionRows === null) return
    if (list.some((entry) => entry.container_name === name())) return
    if (!list.some((entry) => ACTIVE_RUN_STATES.has(entry.state))) return
    if (sessionRows.every((entry) => entry.Name !== name())) return
    resolveInFlight = true
    void (async () => {
      try {
        const { url } = await apiPost<{ url: string }>(`/api/sessions/${encodePathSegment(name())}/open`, {})
        if (disposed) return
        const safe = dashboardVncUrl(url)
        if (!safe) throw new Error('missing VNC URL')
        setResolvedUrl(safe)
        resolveTried = true
      } catch {
        // Transient failure: allow a later retry.
      } finally {
        resolveInFlight = false
      }
    })()
  })

  /**
   * §7.9-3: the audit record whenever it may exist — a terminal run
   * (finished|failed|detached), or a plain session with no matching run at
   * all (a CLI `run --audit` session, or a dashboard run pruned after the
   * 5-minute retention). A live run has no record yet; an unloaded or
   * unknown session row has nothing to show. 404 → hidden, unchanged.
   */
  createEffect(() => {
    const current = run()
    if (auditFetched) return
    if (current !== null) {
      if (!TERMINAL_RUN_STATES.has(current.state)) return
    } else if (rows() === null || row() === null) {
      return
    } else {
      // No matched run: a live dashboard run may still map to this session
      // after URL resolution (mid-run runs have no container_name). Defer so
      // we can refetch once it becomes terminal/mapped.
      const list = runs() ?? []
      const hasUnmappedLiveRun = list.some(
        (entry) => ACTIVE_RUN_STATES.has(entry.state) && !entry.container_name,
      )
      if (hasUnmappedLiveRun && resolvedUrl() === null) return
    }
    auditFetched = true
    void (async () => {
      try {
        const record = await apiGet<unknown>(`/api/sessions/${encodePathSegment(name())}/audit`)
        if (disposed) return
        setAudit(JSON.stringify(record, null, 2))
      } catch (error) {
        if (disposed) return
        // No record (404) → the section stays hidden; anything else explains
        // itself with a toast.
        if (!(error instanceof ApiError) || error.code !== 'audit_not_found') {
          showToast({
            id: 'session-audit',
            type: 'error',
            title: t('session.toastAuditFailed'),
            description: messageOf(error),
          })
        }
        setAudit(null)
      }
    })()
  })

  // -- audit record (spec §7.9-3) -----------------------------------------

  /** Shared by the run view and the plain-session view (CLI-launched runs). */
  const AuditRecord = (): JSX.Element => (
    <Show when={audit() !== undefined && audit() !== null}>
      <section
        data-testid="audit-record"
        class="rounded-lg border border-[#ebebec] bg-white p-3 dark:border-neutral-800 dark:bg-neutral-900"
      >
        <h2 class="text-base font-semibold">{t('session.audit')}</h2>
        <pre class="mt-2 overflow-auto whitespace-pre-wrap break-all font-mono text-xs text-neutral-800 dark:text-neutral-200">
          {audit()}
        </pre>
      </section>
    </Show>
  )

  // -- run controls (the GUI close-prompt semantics: Stop / Detach) --------

  async function control(path: string, failureKey: string): Promise<void> {
    try {
      await apiPost(path, {})
      if (disposed) return
      await refreshRuns()
    } catch (error) {
      if (disposed) return
      // 409 already_finished is a benign race: the refresh below (the state
      // is terminal now) shows the truth instead of an error.
      if (error instanceof ApiError && error.code === 'already_finished') {
        await refreshRuns()
        return
      }
      showToast({
        id: 'session-control',
        type: 'error',
        title: t(failureKey),
        description: messageOf(error),
      })
    }
  }

  function onStopRun(): void {
    const id = run()?.id
    if (!id) return
    void control(`/api/runs/${encodePathSegment(id)}/stop`, 'session.toastStopFailed')
  }

  function onDetachRun(): void {
    const id = run()?.id
    if (!id) return
    void control(`/api/runs/${encodePathSegment(id)}/detach`, 'session.toastDetachFailed')
  }

  // -- plain-session controls ---------------------------------------------

  async function onStopSession(): Promise<void> {
    try {
      await apiPost(`/api/sessions/${encodePathSegment(name())}/stop`, {})
      if (disposed) return
      await refreshRows()
    } catch (error) {
      if (disposed) return
      showToast({
        id: 'session-stop',
        type: 'error',
        title: t('sessions.toastStopFailed'),
        description: messageOf(error),
      })
    }
  }

  function onRemoveSession(): void {
    setConfirmRemove(true)
  }

  function confirmRemoveSession(): void {
    const n = name()
    setConfirmRemove(false)
    void (async () => {
      try {
        await apiDelete(`/api/sessions/${encodePathSegment(n)}`, { force: 1 })
        if (disposed) return
        showToast({
          id: 'session-rm',
          type: 'success',
          title: t('sessions.toastRmDone', { name: n }),
        })
        navigate('/sessions')
      } catch (error) {
        if (disposed) return
        showToast({
          id: 'session-rm',
          type: 'error',
          title: t('sessions.toastRmFailed'),
          description: messageOf(error),
        })
      }
    })()
  }

  async function onInspect(): Promise<void> {
    try {
      const text = await fetchText(`/api/sessions/${encodePathSegment(name())}/inspect`)
      if (disposed) return
      setInspect({ name: name(), text })
    } catch (error) {
      if (disposed) return
      showToast({
        id: 'session-inspect',
        type: 'error',
        title: t('sessions.toastInspectFailed'),
        description: messageOf(error),
      })
    }
  }

  function closeInspect(): void {
    setInspect(null)
  }

  function onDialogKey(event: KeyboardEvent): void {
    if (event.key === 'Escape' && inspect() !== null) closeInspect()
  }

  onMount(() => {
    void load()
    document.addEventListener('keydown', onDialogKey)
  })

  onCleanup(() => {
    disposed = true
    document.removeEventListener('keydown', onDialogKey)
  })

  const loading = (
    <p class="text-sm text-[#3d4045] dark:text-neutral-400">{t('session.loading')}</p>
  )

  return (
    <section
      data-testid="page-session-detail"
      aria-busy={runs() === null && rows() === null && run() === null}
      class="flex min-h-[calc(100dvh-8rem)] flex-col gap-5"
    >
      <div>
        <p class="text-xs font-semibold uppercase tracking-[0.18em] text-sky-700 dark:text-sky-400">app-sandbox</p>
        <h1 class="mt-1 text-2xl font-semibold tracking-tight text-neutral-950 dark:text-neutral-50">{t('session.title', { name: name() })}</h1>
        <p class="mt-1 max-w-2xl text-sm text-[#3d4045] dark:text-neutral-400">{t('sessions.subtitle')}</p>
      </div>

      <Show
        when={run()}
        fallback={
          <Show when={rows()} fallback={loading}>
            {(list) => {
              const session = list().find((entry) => entry.Name === name())
              return (
                <Show
                  when={session}
                  fallback={
                    <p data-testid="session-not-found" class="text-sm text-[#3d4045] dark:text-neutral-400">
                      {t('session.notFound', { name: name() })}
                    </p>
                  }
                >
                  {(found) => (
                    <>
                      <p class="text-sm text-[#3d4045] dark:text-neutral-400">
                        {found().Status}
                      </p>
                      <AuditRecord />
                      <LogViewer name={name()} />
                      <div class="flex flex-wrap items-center gap-2">
                        <button
                          type="button"
                          data-testid="session-stop"
                          class="btn btn-framed gap-2"
                          onClick={() => void onStopSession()}
                        >
                          <Square class="size-4 shrink-0" aria-hidden="true" />
                          {t('sessions.stop')}
                        </button>
                        <button
                          type="button"
                          data-testid="session-rm"
                          class="btn btn-framed btn-danger-hover gap-2"
                          onClick={onRemoveSession}
                        >
                          <Trash2 class="size-4 shrink-0" aria-hidden="true" />
                          {t('sessions.rm')}
                        </button>
                        <button
                          type="button"
                          data-testid="session-inspect"
                          class="btn btn-framed gap-2"
                          onClick={() => void onInspect()}
                        >
                          <Eye class="size-4 shrink-0" aria-hidden="true" />
                          {t('sessions.inspect')}
                        </button>
                      </div>
                    </>
                  )}
                </Show>
              )
            }}
          </Show>
        }
      >
        {(current) => (
          <>
            <div
              data-testid="run-status"
              class="flex flex-wrap items-center gap-3 rounded-xl border border-[#ebebec]/80 bg-white/90 p-4 shadow-sm dark:border-neutral-800/80 dark:bg-neutral-900/70"
            >
              <span data-testid="run-state" class={stateBadgeClass(current().state)}>
                {t(stateLabelKey(current().state))}
              </span>
              <Show when={current().state === 'ready' && safeNovncUrl(current().novnc_url)}>
                <a
                  href={safeNovncUrl(current().novnc_url) ?? undefined}
                  target="_blank"
                  rel="noopener noreferrer"
                  class="font-medium text-sky-700 underline decoration-sky-300 underline-offset-2 dark:text-sky-300"
                >
                  {t('launcher.openNoVNC')}
                </a>
              </Show>
              <Show when={current().state === 'failed' && current().error}>
                <span data-testid="run-error" class="text-sm text-rose-700 dark:text-rose-300">
                  {current().error}
                </span>
              </Show>
              <Show when={current().exit_code !== undefined && current().exit_code !== null}>
                <span data-testid="run-exit-code" class="text-sm text-[#3d4045] dark:text-neutral-300">
                  {t('session.exitCode', { code: current().exit_code ?? 0 })}
                </span>
              </Show>
              <div class="ml-auto flex flex-wrap items-center gap-2">
                <button
                  type="button"
                  data-testid="run-stop"
                  class="btn btn-framed gap-2"
                  disabled={TERMINAL_RUN_STATES.has(current().state)}
                  onClick={onStopRun}
                >
                  <Square class="size-4 shrink-0" aria-hidden="true" />
                  {t('sessions.stop')}
                </button>
                <button
                  type="button"
                  data-testid="run-detach"
                  class="btn btn-framed gap-2"
                  disabled={TERMINAL_RUN_STATES.has(current().state)}
                  onClick={onDetachRun}
                >
                  {t('session.detach')}
                </button>
              </div>
            </div>

            <AuditRecord />

            <LogViewer name={name()} />
          </>
        )}
      </Show>

      <ConfirmDialog
        open={confirmRemove()}
        title={t('sessions.rmConfirmTitle')}
        message={t('sessions.rmConfirmMessage', { name: name() })}
        confirmLabel={t('sessions.rm')}
        danger={true}
        onCancel={() => setConfirmRemove(false)}
        onConfirm={confirmRemoveSession}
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
    </section>
  )
}
