import { For, Show, createSignal, type JSX } from 'solid-js'
import { X } from '../components/icons'
import { t } from '../i18n/index'

const TOAST_DURATION = 5_000

export type ToastKind = 'info' | 'success' | 'warning' | 'error'

export interface ShowToastOptions {
  title: string
  description?: string
  type?: ToastKind
  /** Milliseconds before auto-dismiss. Errors persist until dismissed unless set. */
  duration?: number
  /** Stable identity for repeat-fire status toasts: reusing an id updates the
   * visible toast in place instead of stacking an identical twin. */
  id?: string
}

interface ToastEntry {
  id: string
  title: string
  description?: string
  type: ToastKind
}

const [toasts, setToasts] = createSignal<ToastEntry[]>([])
const timers = new Map<string, ReturnType<typeof setTimeout>>()

export function dismissToast(id: string): void {
  const timer = timers.get(id)
  if (timer !== undefined) {
    clearTimeout(timer)
    timers.delete(id)
  }
  setToasts((list) => list.filter((entry) => entry.id !== id))
}

export function showToast({
  title,
  description,
  type = 'info',
  duration,
  id,
}: ShowToastOptions): void {
  const key = id ?? `${Date.now()}-${Math.random().toString(36).slice(2)}`
  setToasts((list) => [...list.filter((entry) => entry.id !== key), { id: key, title, description, type }])
  // Errors may be the only record of a failed operation, so they stay until
  // dismissed unless the caller passes an explicit duration.
  const ms = duration ?? (type === 'error' ? Number.POSITIVE_INFINITY : TOAST_DURATION)
  const previous = timers.get(key)
  if (previous !== undefined) clearTimeout(previous)
  if (Number.isFinite(ms)) timers.set(key, setTimeout(() => dismissToast(key), ms))
}

const KIND_CLASS: Record<ToastKind, string> = {
  info: 'text-sky-600 dark:text-sky-400',
  success: 'text-emerald-600 dark:text-emerald-400',
  warning: 'text-amber-600 dark:text-amber-400',
  error: 'text-rose-500 dark:text-rose-300',
}

export function AppToaster(): JSX.Element {
  return (
    <div
      role="region"
      aria-label={t('toast.region')}
      class="pointer-events-none fixed bottom-4 right-4 z-50 flex w-full max-w-sm flex-col gap-3"
    >
      <For each={toasts()}>
        {(entry) => (
          <div
            data-testid="toast"
            role={entry.type === 'error' ? 'alert' : 'status'}
            class={`pointer-events-auto flex w-full items-start gap-3 rounded-lg border border-[#ebebec] bg-white p-4 shadow-lg dark:border-neutral-700 dark:bg-neutral-900 ${KIND_CLASS[entry.type]}`}
          >
            <div class="min-w-0 flex-1">
              <p class="text-sm font-semibold text-[#000000] dark:text-neutral-100">{entry.title}</p>
              <Show when={entry.description}>
                {(description) => (
                  <p class="mt-1 text-xs text-[#3d4045] dark:text-neutral-400">{description()}</p>
                )}
              </Show>
            </div>
            <button
              type="button"
              aria-label={t('toast.close')}
              class="rounded-md p-1.5 text-[#64666a] hover:bg-neutral-100 hover:text-[#3d4045] dark:text-neutral-400 dark:hover:bg-neutral-800 dark:hover:text-neutral-300"
              onClick={() => dismissToast(entry.id)}
            >
              <X class="size-4" />
            </button>
          </div>
        )}
      </For>
    </div>
  )
}
