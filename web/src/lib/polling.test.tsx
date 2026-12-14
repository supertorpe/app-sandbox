import { createSignal, type JSX } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { render } from '@solidjs/testing-library'
import { DEFAULT_POLL_INTERVAL_MS, usePoll } from './polling'

/** Minimal host for the hook: usePoll needs a reactive root, nothing else. */
function Probe(props: { fn: () => void; ms?: number; active?: boolean | (() => boolean) }): JSX.Element {
  usePoll(props.fn, props.ms, props.active)
  return <></>
}

/** jsdom's document.hidden is read-only; shadow it and fire visibilitychange. */
function setDocumentHidden(hidden: boolean): void {
  Object.defineProperty(document, 'hidden', { configurable: true, get: () => hidden })
  Object.defineProperty(document, 'visibilityState', {
    configurable: true,
    get: () => (hidden ? 'hidden' : 'visible'),
  })
  document.dispatchEvent(new Event('visibilitychange'))
}

/** Drain chained promise continuations before advancing fake timers. */
async function drainMicrotasks(rounds = 16): Promise<void> {
  for (let i = 0; i < rounds; i++) await Promise.resolve()
}

afterEach(() => {
  vi.useRealTimers()
  vi.restoreAllMocks()
  Reflect.deleteProperty(document, 'hidden')
  Reflect.deleteProperty(document, 'visibilityState')
})

describe('usePoll', () => {
  it('polls at the default 2000 ms interval', async () => {
    vi.useFakeTimers()
    const fn = vi.fn()
    render(() => <Probe fn={fn} />)
    await drainMicrotasks()

    expect(DEFAULT_POLL_INTERVAL_MS).toBe(2000)
    await vi.advanceTimersByTimeAsync(1999)
    expect(fn).not.toHaveBeenCalled()
    await vi.advanceTimersByTimeAsync(1)
    expect(fn).toHaveBeenCalledTimes(1)
    await vi.advanceTimersByTimeAsync(2000)
    expect(fn).toHaveBeenCalledTimes(2)
  })

  it('pauses while the document is hidden and resumes on visibilitychange', async () => {
    vi.useFakeTimers()
    const fn = vi.fn()
    render(() => <Probe fn={fn} />)
    await drainMicrotasks()

    await vi.advanceTimersByTimeAsync(2000)
    expect(fn).toHaveBeenCalledTimes(1)

    setDocumentHidden(true)
    await vi.advanceTimersByTimeAsync(10_000)
    expect(fn).toHaveBeenCalledTimes(1)

    setDocumentHidden(false)
    await vi.advanceTimersByTimeAsync(2000)
    expect(fn).toHaveBeenCalledTimes(2)
  })

  it('stops when active goes false and resumes when it goes true', async () => {
    vi.useFakeTimers()
    const fn = vi.fn()
    const [on, setOn] = createSignal(true)
    render(() => <Probe fn={fn} active={() => on()} />)
    await drainMicrotasks()

    await vi.advanceTimersByTimeAsync(2000)
    expect(fn).toHaveBeenCalledTimes(1)

    setOn(false)
    await vi.advanceTimersByTimeAsync(10_000)
    expect(fn).toHaveBeenCalledTimes(1)

    setOn(true)
    await vi.advanceTimersByTimeAsync(2000)
    expect(fn).toHaveBeenCalledTimes(2)
  })

  it('stops polling after unmount', async () => {
    vi.useFakeTimers()
    const fn = vi.fn()
    const { unmount } = render(() => <Probe fn={fn} />)
    await drainMicrotasks()

    await vi.advanceTimersByTimeAsync(2000)
    expect(fn).toHaveBeenCalledTimes(1)

    unmount()
    await vi.advanceTimersByTimeAsync(10_000)
    expect(fn).toHaveBeenCalledTimes(1)
  })
})
