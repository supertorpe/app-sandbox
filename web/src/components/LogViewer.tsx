import type { JSX } from 'solid-js'
import { createEffect, createSignal, onCleanup } from 'solid-js'
import { showToast } from '../lib/toast'
import { t } from '../i18n/index'

/** Tail sizes offered by the selector (CLI default is 200). */
const TAIL_OPTIONS = [100, 200, 1000] as const
/** Distance from the bottom (px) still counted as "at the bottom". */
const STICK_THRESHOLD_PX = 8

function messageOf(error: unknown): string {
  return error instanceof Error ? error.message : String(error)
}

/**
 * Tail + follow log viewer for one session: `GET /api/sessions/:name/logs`
 * read through a `fetch` reader (chunked stream, no SSE per spec §7.4), so
 * `?follow=1` arrives incrementally.
 *
 * Lifecycle: the stream is (re)started whenever name/tail/follow change and
 * the previous stream's `AbortController` is aborted first; `onCleanup`
 * aborts the live stream so an unmount never leaves a reader running.
 * Auto-scroll sticks to the bottom unless the user scrolled up — the lock
 * releases when they scroll back down.
 */
export default function LogViewer(props: { name: string }): JSX.Element {
  const [tail, setTail] = createSignal<number>(200)
  const [follow, setFollow] = createSignal(true)
  const [output, setOutput] = createSignal('')

  let controller: AbortController | undefined
  let disposed = false
  /** Manual-scroll lock: false once the user scrolls away from the bottom. */
  let atBottom = true
  let box: HTMLPreElement | undefined

  async function stream(name: string, lines: number, shouldFollow: boolean): Promise<void> {
    controller?.abort()
    const abort = new AbortController()
    controller = abort
    setOutput('')
    try {
      const res = await fetch(
        `/api/sessions/${encodeURIComponent(name)}/logs?tail=${lines}${shouldFollow ? '&follow=1' : ''}`,
        { signal: abort.signal },
      )
      if (abort.signal.aborted || disposed) return
      if (!res.ok) throw new Error(`logs request failed (${res.status})`)
      const reader = res.body?.getReader()
      if (!reader) return
      const decoder = new TextDecoder()
      for (;;) {
        const { done, value } = await reader.read()
        if (abort.signal.aborted || disposed) return
        if (done) break
        setOutput((previous) => previous + decoder.decode(value, { stream: true }))
      }
    } catch (error) {
      if (abort.signal.aborted || disposed) return
      showToast({
        id: 'logs',
        type: 'error',
        title: t('session.toastLogsFailed'),
        description: messageOf(error),
      })
    }
  }

  // Restart on name/tail/follow change (the effect tracks all three).
  createEffect(() => {
    void stream(props.name, tail(), follow())
  })

  // Auto-scroll after every append while the lock is released.
  createEffect(() => {
    output()
    if (atBottom && box) box.scrollTop = box.scrollHeight
  })

  function syncScroll(): void {
    if (!box) return
    atBottom = box.scrollHeight - box.scrollTop - box.clientHeight <= STICK_THRESHOLD_PX
  }

  onCleanup(() => {
    disposed = true
    controller?.abort()
  })

  return (
    <section data-testid="log-viewer" class="flex min-h-0 flex-1 flex-col gap-2">
      <div class="flex flex-wrap items-center gap-3">
        <h2 class="text-base font-semibold">{t('session.logs')}</h2>
        <div class="flex items-center gap-2">
          <label for="log-tail" class="text-sm text-[#3d4045] dark:text-neutral-300">
            {t('session.tail')}
          </label>
          <select
            id="log-tail"
            data-testid="log-tail"
            class="select"
            value={tail()}
            onChange={(event) => setTail(Number(event.currentTarget.value))}
          >
            {TAIL_OPTIONS.map((option) => (
              <option value={option}>{option}</option>
            ))}
          </select>
        </div>
        <label class="flex items-center gap-2 text-sm text-[#3d4045] dark:text-neutral-300">
          <input
            data-testid="log-follow"
            type="checkbox"
            class="toggle toggle-sm"
            checked={follow()}
            onChange={(event) => setFollow(event.currentTarget.checked)}
          />
          <span>{t('session.follow')}</span>
        </label>
      </div>
      <pre
        data-testid="log-output"
        ref={box}
        onScroll={syncScroll}
        aria-label={t('session.logs')}
        class="min-h-[12rem] flex-1 overflow-y-auto whitespace-pre-wrap break-all rounded-xl border border-[#ebebec] bg-neutral-950/[0.03] p-4 font-mono text-xs leading-relaxed text-neutral-800 dark:border-neutral-800 dark:bg-black/30 dark:text-neutral-200"
      >
        {output()}
      </pre>
    </section>
  )
}
