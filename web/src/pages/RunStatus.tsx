import { Show, createEffect, createSignal, onCleanup, onMount } from 'solid-js'
import { useParams } from '@solidjs/router'
import { LoaderCircle } from '../components/icons'
import { t } from '../i18n/index'
import { dashboardVncUrl, encodePathSegment, fetchRunBuildLog } from '../lib/api'

interface RunState {
  id: string
  state: 'launching' | 'building' | 'ready' | 'failed' | 'finished' | 'detached'
  image?: string
  started_at?: string
  novnc_url?: string
  error?: string
}

const POLL_MS = 500
const TERMINAL = new Set(['failed', 'finished', 'detached'])

export default function RunStatus() {
  const params = useParams<{ id: string }>()
  const [state, setState] = createSignal<RunState | null>(null)
  const [log, setLog] = createSignal('')
  const [offset, setOffset] = createSignal(0)
  const [truncated, setTruncated] = createSignal(false)
  const [notFound, setNotFound] = createSignal(false)
  let timer: ReturnType<typeof setTimeout> | undefined
  let disposed = false
  let logPre: HTMLPreElement | undefined
  let stickToBottom = true

  function handleLogScroll(): void {
    if (!logPre) return
    stickToBottom = logPre.scrollHeight - logPre.scrollTop - logPre.clientHeight < 24
  }

  createEffect(() => {
    log()
    if (stickToBottom && logPre) {
      requestAnimationFrame(() => {
        if (logPre) logPre.scrollTop = logPre.scrollHeight
      })
    }
  })

  async function tick(): Promise<void> {
    if (disposed) return
    const id = params.id
    try {
      const res = await fetch(`/api/runs/${encodePathSegment(id)}`)
      if (disposed) return
      if (res.status === 404) {
        setNotFound(true)
        return
      }
      if (!res.ok) throw new Error(`status ${res.status}`)
      const s = (await res.json()) as RunState
      setState(s)
      if (s.state === 'ready') {
        const vnc = dashboardVncUrl(s.novnc_url)
        if (vnc) {
          window.location.replace(vnc)
          return
        }
      }
      try {
        const chunk = await fetchRunBuildLog(id, offset())
        if (disposed) return
        if (chunk.truncated) { setLog(''); setOffset(chunk.start); setTruncated(true) }
        if (chunk.text) { setLog((prev) => prev + chunk.text); setOffset(chunk.next) }
        else { setOffset(chunk.next) }
      } catch { /* ignore */ }
      if (!TERMINAL.has(s.state) && s.state !== 'ready') {
        timer = setTimeout(() => void tick(), POLL_MS)
      }
    } catch {
      if (!disposed) timer = setTimeout(() => void tick(), POLL_MS)
    }
  }

  onMount(() => { void tick() })
  onCleanup(() => { disposed = true; if (timer) clearTimeout(timer) })

  const label = () => {
    const s = state()?.state
    if (s === 'building') return t('launcher.statusBuilding')
    if (s === 'launching') return t('launcher.statusLaunching')
    if (s === 'ready') return t('launcher.statusReady')
    if (s === 'failed') return t('launcher.statusFailed')
    if (s === 'finished') return t('launcher.statusFinished')
    if (s === 'detached') return t('launcher.statusDetached')
    return t('runStatus.title')
  }

  return (
    <main class="min-h-screen bg-[#f3f3f3] p-6 text-neutral-900 dark:bg-neutral-950 dark:text-neutral-100">
      <div class="mx-auto flex max-w-4xl flex-col gap-4">
        <div>
          <p class="text-xs font-semibold uppercase tracking-[0.18em] text-sky-700 dark:text-sky-400">app-sandbox</p>
          <h1 class="mt-1 text-2xl font-semibold tracking-tight">{t('runStatus.title')}</h1>
        </div>
        <Show when={notFound()}>
          <div class="rounded-xl border border-rose-200 bg-rose-50 px-4 py-3 text-sm text-rose-800 dark:border-rose-900/60 dark:bg-rose-950/20 dark:text-rose-200" role="alert">
            {t('runStatus.notFound')}
          </div>
        </Show>
        <Show when={state()}>
          {(s) => (
            <div class="rounded-xl border border-[#ebebec] bg-white/90 px-4 py-4 shadow-sm dark:border-neutral-800 dark:bg-neutral-900/70">
              <div class="flex flex-wrap items-center gap-3 text-sm">
                <Show when={s().state === 'building' || s().state === 'launching'}>
                  <LoaderCircle class="size-4 animate-spin text-sky-600 dark:text-sky-400" aria-hidden="true" />
                </Show>
                <span class="font-medium" data-testid="run-status-label">{label()}</span>
                <Show when={s().image}><code class="rounded bg-neutral-100 px-1.5 py-0.5 text-xs dark:bg-neutral-800">{s().image}</code></Show>
              </div>
              <Show when={s().error}><p class="mt-3 text-sm text-rose-700 dark:text-rose-300">{s().error}</p></Show>
              <Show when={log()}>
                <div class="mt-4">
                  <Show when={truncated()}><p class="mb-1 text-xs opacity-70">{t('launcher.buildLogTruncated')}</p></Show>
                  <pre ref={logPre} onScroll={handleLogScroll} data-testid="run-build-log" class="max-h-[60vh] overflow-auto rounded-md bg-neutral-950/90 p-3 text-xs leading-relaxed text-neutral-100 whitespace-pre-wrap">{log()}</pre>
                </div>
              </Show>
            </div>
          )}
        </Show>
      </div>
    </main>
  )
}
