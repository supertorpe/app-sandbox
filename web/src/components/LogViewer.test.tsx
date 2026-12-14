import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import LogViewer from './LogViewer'
import { setLocale, t } from '../i18n/index'

const encoder = new TextEncoder()

interface RecordedCall {
  url: string
  signal?: AbortSignal
}

/** Chunked text/plain response: the reader yields each chunk in order, then done. */
function streamResponse(chunks: string[]): Response {
  const queue = chunks.map((chunk) => encoder.encode(chunk))
  return {
    ok: true,
    status: 200,
    statusText: 'OK',
    body: {
      getReader: () => ({
        read: async () =>
          queue.length > 0
            ? { done: false, value: queue.shift()! }
            : { done: true, value: undefined },
      }),
    },
  } as unknown as Response
}

/**
 * Stream whose chunks are released one at a time by the test — needed to
 * observe auto-scroll between appends.
 */
function gatedStream(): { push: (text: string) => void; response: Response } {
  const queued: Uint8Array[] = []
  let pending: ((result: { done: boolean; value?: Uint8Array }) => void) | null = null
  const push = (text: string): void => {
    const value = encoder.encode(text)
    if (pending !== null) {
      const resolve = pending
      pending = null
      resolve({ done: false, value })
    } else {
      queued.push(value)
    }
  }
  const response = {
    ok: true,
    status: 200,
    statusText: 'OK',
    body: {
      getReader: () => ({
        read: async () => {
          if (queued.length > 0) return { done: false, value: queued.shift()! }
          return new Promise((resolve) => {
            pending = resolve
          })
        },
      }),
    },
  } as unknown as Response
  return { push, response }
}

function installLogMock(makeResponse: () => Response): RecordedCall[] {
  const calls: RecordedCall[] = []
  vi.stubGlobal(
    'fetch',
    vi.fn(async (input: unknown, init?: RequestInit) => {
      const call: RecordedCall = { url: String(input), signal: init?.signal ?? undefined }
      calls.push(call)
      return makeResponse()
    }),
  )
  return calls
}

beforeEach(() => {
  setLocale('en')
})

afterEach(() => {
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

describe('LogViewer', () => {
  it('renders streamed chunks in order', async () => {
    const calls = installLogMock(() => streamResponse(['hello ', 'world\n', 'second line\n']))
    render(() => <LogViewer name="box" />)

    await waitFor(() =>
      expect(screen.getByTestId('log-output').textContent).toBe('hello world\nsecond line\n'),
    )
    expect(calls[0]?.url).toBe('/api/sessions/box/logs?tail=200&follow=1')
    expect(screen.getByRole('heading', { name: t('session.logs') })).toBeTruthy()
    expect(screen.getByLabelText(t('session.tail'))).toBeTruthy()
    expect(screen.getByLabelText(t('session.follow'))).toBeTruthy()
  })

  it('aborts the stream when unmounted', async () => {
    const calls = installLogMock(() => streamResponse(['chunk\n']))
    const { unmount } = render(() => <LogViewer name="box" />)

    await waitFor(() => expect(calls.length).toBe(1))
    expect(calls[0]!.signal?.aborted).toBe(false)

    unmount()
    expect(calls[0]!.signal?.aborted).toBe(true)
  })

  it('restarts the stream when the tail or follow setting changes', async () => {
    const calls = installLogMock(() => streamResponse(['line\n']))
    render(() => <LogViewer name="box" />)
    await waitFor(() => expect(calls.length).toBe(1))

    fireEvent.change(screen.getByTestId('log-tail'), { target: { value: '1000' } })
    await waitFor(() =>
      expect(calls.map((call) => call.url)).toContain(
        '/api/sessions/box/logs?tail=1000&follow=1',
      ),
    )

    fireEvent.click(screen.getByTestId('log-follow'))
    await waitFor(() => {
      expect(calls.map((call) => call.url)).toContain('/api/sessions/box/logs?tail=1000')
    })
    expect(calls.at(-1)?.url).toBe('/api/sessions/box/logs?tail=1000')
  })

  it('auto-scrolls at the bottom and stops after a manual scroll up', async () => {
    const { push, response } = gatedStream()
    const calls = installLogMock(() => response)
    render(() => <LogViewer name="box" />)
    const box = (await screen.findByTestId('log-output')) as HTMLPreElement
    await waitFor(() => expect(calls.length).toBe(1))

    // jsdom has no layout: fake the metrics the scroll math reads.
    Object.defineProperty(box, 'scrollHeight', { configurable: true, get: () => 100 })
    Object.defineProperty(box, 'clientHeight', { configurable: true, get: () => 50 })

    push('one\n')
    await waitFor(() => expect(box.textContent).toContain('one'))
    expect(box.scrollTop).toBe(100)

    // Manual scroll up → the lock engages; new chunks must not yank the view.
    box.scrollTop = 0
    fireEvent.scroll(box)
    push('two\n')
    await waitFor(() => expect(box.textContent).toContain('two'))
    expect(box.scrollTop).toBe(0)

    // Scrolling back to the bottom releases the lock.
    box.scrollTop = 50
    fireEvent.scroll(box)
    push('three\n')
    await waitFor(() => expect(box.textContent).toContain('three'))
    expect(box.scrollTop).toBe(100)
  })
})
