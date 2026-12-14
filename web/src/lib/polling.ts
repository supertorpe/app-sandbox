/**
 * `usePoll(fn, ms, active)` — the dashboard's single polling primitive
 * (spec §7.5: polling, not websockets).
 *
 * - `ms` defaults to **2000 ms** (§7.5 cadence); the first run happens one
 *   interval after activation, never immediately — callers load once
 *   explicitly in `onMount` and use this hook for revalidation.
 * - Pauses while `document.hidden` is true and resumes on
 *   `visibilitychange`; stops entirely when `active` is false (and restarts
 *   when it goes true again).
 * - `active` may be a plain boolean or an accessor read inside Solid's
 *   tracking scope, so pages can express §7.5's conditional rule (poll only
 *   while something is running).
 *
 * Lifecycle discipline (same rules as Launcher's poller): the timer chain is
 * a `setTimeout` re-armed only after `fn` settles — overlapping ticks are
 * impossible; `onCleanup` sets `disposed`, clears the timer and removes the
 * visibility listener; a `fn` in flight when the hook pauses or unmounts can
 * never re-arm the chain (the post-`await` path re-checks every condition).
 * Errors thrown by `fn` are swallowed here — the page owns its own error
 * reporting.
 */
import { createEffect, onCleanup } from 'solid-js'

/** Spec §7.5 cadence for sessions/runs polling. */
export const DEFAULT_POLL_INTERVAL_MS = 2000

type ActiveInput = boolean | (() => boolean)

export function usePoll(
  fn: () => void | Promise<void>,
  ms: number = DEFAULT_POLL_INTERVAL_MS,
  active: ActiveInput = true,
): void {
  let disposed = false
  let timer: ReturnType<typeof setTimeout> | undefined
  /** True while `fn` is in flight: no second tick may start, no mid-flight
   * schedule may arm a timer that could fire before `fn` settles. */
  let running = false

  const activeNow = (): boolean => (typeof active === 'function' ? active() : active)
  const visible = (): boolean => document.visibilityState !== 'hidden'

  function clearTimer(): void {
    if (timer !== undefined) {
      clearTimeout(timer)
      timer = undefined
    }
  }

  /** Arm the next tick if — and only if — everything still allows it. */
  function schedule(): void {
    if (disposed || running || timer !== undefined) return
    if (!activeNow() || !visible()) return
    timer = setTimeout(() => {
      timer = undefined
      void run()
    }, ms)
  }

  async function run(): Promise<void> {
    running = true
    try {
      await fn()
    } catch {
      // The caller reports its own failures; a thrown tick must not kill
      // the chain.
    }
    running = false
    if (disposed) return
    // Re-checks active + visibility: if the hook paused while `fn` was in
    // flight, this deliberately does not re-arm.
    schedule()
  }

  const onVisibility = (): void => {
    if (visible()) schedule()
    else clearTimer()
  }

  createEffect(() => {
    // Tracks the reactive half of `active` (an accessor reading signals).
    if (activeNow() && visible()) schedule()
    else clearTimer()
  })

  document.addEventListener('visibilitychange', onVisibility)

  onCleanup(() => {
    disposed = true
    clearTimer()
    document.removeEventListener('visibilitychange', onVisibility)
  })
}
