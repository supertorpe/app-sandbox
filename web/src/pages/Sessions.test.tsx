import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor, within } from '@solidjs/testing-library'
import { Route, Router } from '@solidjs/router'
import Sessions from './Sessions'
import { setLocale, t } from '../i18n/index'

interface SessionRow {
  Name: string
  Status: string
  App: string
  Profile: string
  Created: string
  URL: string
}

interface RunState {
  id: string
  state: string
  novnc_url?: string
  container_name?: string
}

interface RecordedCall {
  method: string
  url: string
}

interface RunIndex {
  schemaVersion?: number
  run_id?: string
  container_name: string
  monitor_dir?: string
  created_at: string
  app?: string
}

interface ApiMock {
  rows: SessionRow[]
  runs: RunState[]
  runHistory: RunIndex[]
  calls: RecordedCall[]
  openUrl: string
  inspect: string
  /** Upcoming /api/runs fetches that reject with a network blip. */
  runsFailures: number
  monitorReports: Record<string, any | { __status: number; code: string; error: string }>
}

function respond(status: number, body: unknown): Response {
  return {
    status,
    statusText: status === 200 ? 'OK' : status === 404 ? 'Not Found' : 'Error',
    ok: status >= 200 && status < 300,
    text: async () => (typeof body === 'string' ? body : JSON.stringify(body)),
    json: async () => body,
  } as Response
}

/** In-memory /api router standing in for the Go server. */
function installApiMock(): ApiMock {
  const api: ApiMock = {
    rows: [],
    runs: [],
    runHistory: [],
    calls: [],
    openUrl: 'http://127.0.0.1:6080/vnc.html?autoconnect=true',
    inspect: '{"Config":{"Env":["SECRET=<redacted>"]}}',
    runsFailures: 0,
    monitorReports: {},
  }
  vi.stubGlobal(
    'fetch',
    vi.fn(async (input: unknown, init?: RequestInit) => {
      const url = String(input)
      const method = init?.method ?? 'GET'
      api.calls.push({ method, url })

      if (method === 'GET' && url === '/api/sessions') return respond(200, api.rows)
      if (method === 'GET' && url === '/api/runs') {
        if (api.runsFailures > 0) {
          api.runsFailures--
          throw new Error('network blip')
        }
        return respond(200, api.runs)
      }
      if (method === 'GET' && url === '/api/runs/history') return respond(200, api.runHistory)
      const runMonitorMatch = /^\/api\/runs\/([^/]+)\/monitor$/.exec(url)
      if (method === 'GET' && runMonitorMatch) {
        const id = decodeURIComponent(runMonitorMatch[1]!)
        const report = api.monitorReports[id]
        if (!report || (typeof report === 'object' && '__status' in report)) {
          const err = report as any
          return respond(err?.__status ?? 404, { error: err?.error ?? 'monitor not found', code: err?.code ?? 'monitor_not_found' })
        }
        return respond(200, report)
      }
      if (method === 'POST' && /^\/api\/sessions\/[^/]+\/open$/.test(url)) {
        return respond(200, { url: api.openUrl })
      }
      if (method === 'POST' && /^\/api\/sessions\/[^/]+\/stop$/.test(url)) {
        return respond(200, { ok: true })
      }
      if (method === 'GET' && /^\/api\/sessions\/[^/]+\/inspect$/.test(url)) {
        return respond(200, api.inspect)
      }
      const monitorMatch = /^\/api\/sessions\/([^/]+)\/monitor$/.exec(url)
      if (method === 'GET' && monitorMatch) {
        const name = decodeURIComponent(monitorMatch[1]!)
        const report = api.monitorReports[name]
        if (!report || (typeof report === 'object' && '__status' in report)) {
          const err = report as any
          return respond(err?.__status ?? 404, { error: err?.error ?? 'monitor not found', code: err?.code ?? 'monitor_not_found' })
        }
        return respond(200, report)
      }
      if (method === 'DELETE' && /^\/api\/sessions\/[^/?]+(\?.*)?$/.test(url)) {
        return respond(200, { ok: true })
      }
      return respond(404, { error: 'no route', code: 'not_found' })
    }),
  )
  return api
}

function seedRow(patch: Partial<SessionRow> = {}): SessionRow {
  return {
    Name: 'demo-box',
    Status: 'Up 3 minutes',
    App: '/opt/Demo.AppImage',
    Profile: '-',
    Created: '3 minutes ago',
    URL: 'http://127.0.0.1:6080/vnc.html',
    ...patch,
  }
}

function renderPage(): void {
  window.history.pushState({}, '', '/sessions')
  render(() => (
    <Router>
      <Route path="/sessions" component={Sessions} />
    </Router>
  ))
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

/** Drain chained promise continuations (fetch mock → api client → handlers). */
async function drainMicrotasks(rounds = 16): Promise<void> {
  for (let i = 0; i < rounds; i++) await Promise.resolve()
}

beforeEach(() => {
  setLocale('en')
})

afterEach(() => {
  vi.useRealTimers()
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
  Reflect.deleteProperty(document, 'hidden')
  Reflect.deleteProperty(document, 'visibilityState')
})

describe('Sessions page', () => {
  it('renders session rows from the API', async () => {
    const api = installApiMock()
    api.rows = [seedRow()]
    renderPage()

    await screen.findByText('demo-box')
    expect(screen.getByText('Up 3 minutes')).toBeTruthy()
    expect(screen.getByText('/opt/Demo.AppImage')).toBeTruthy()
    expect(screen.getByText('-')).toBeTruthy()
    expect(screen.getByText('3 minutes ago')).toBeTruthy()
    expect(screen.getByText('http://127.0.0.1:6080/vnc.html')).toBeTruthy()
    const logs = screen.getByRole('link', { name: t('sessions.logs') })
    expect(logs.getAttribute('href')).toBe('/sessions/demo-box')
    expect(screen.queryByText(t('sessions.loading'))).toBeNull()
    expect(api.calls.some((call) => call.method === 'GET' && call.url === '/api/sessions')).toBe(
      true,
    )
  })

  it('removes a session after confirmation', async () => {
    const api = installApiMock()
    api.rows = [seedRow()]
    renderPage()
    await screen.findByText('demo-box')

    fireEvent.click(screen.getByRole('button', { name: t('sessions.rm') }))
    const dialog = await screen.findByRole('dialog', { name: t('sessions.rmConfirmTitle') })
    fireEvent.click(within(dialog).getByRole('button', { name: t('sessions.rm') }))

    await waitFor(() => {
      const del = api.calls.find((call) => call.method === 'DELETE')
      expect(del?.url).toBe('/api/sessions/demo-box?force=1')
    })
    // The list refreshes after the delete.
    await waitFor(() =>
      expect(
        api.calls.filter((call) => call.method === 'GET' && call.url === '/api/sessions').length,
      ).toBeGreaterThanOrEqual(2),
    )
  })

  it('keeps the session when the confirmation is cancelled', async () => {
    const api = installApiMock()
    api.rows = [seedRow()]
    renderPage()
    await screen.findByText('demo-box')

    fireEvent.click(screen.getByRole('button', { name: t('sessions.rm') }))
    const dialog = await screen.findByRole('dialog', { name: t('sessions.rmConfirmTitle') })
    fireEvent.click(within(dialog).getByRole('button', { name: t('explorer.cancel') }))

    await waitFor(() => expect(screen.queryByRole('dialog', { name: t('sessions.rmConfirmTitle') })).toBeNull())
    expect(api.calls.filter((call) => call.method === 'DELETE')).toEqual([])
    expect(screen.getByText('demo-box')).toBeTruthy()
  })

  it('opens the resolved URL in a new window', async () => {
    const api = installApiMock()
    api.rows = [seedRow()]
    const popup = { location: { href: '' }, close: vi.fn() } as unknown as Window
    const open = vi.spyOn(window, 'open').mockReturnValue(popup)
    renderPage()
    await screen.findByText('demo-box')

    fireEvent.click(screen.getByRole('button', { name: t('sessions.open') }))

    await waitFor(() => {
      expect(
        api.calls.some(
          (call) => call.method === 'POST' && call.url === '/api/sessions/demo-box/open',
        ),
      ).toBe(true)
      expect(popup.location.href).toBe(
        `http://${window.location.hostname}:6080/vnc.html?autoconnect=true&resize=remote&path=websockify`,
      )
    })
    // Opened synchronously in the click handler (popup-blocker safe).
    expect(open.mock.calls[0]).toEqual(['', '_blank'])
  })

  it('inspects a session in a modal and closes it', async () => {
    const api = installApiMock()
    api.rows = [seedRow()]
    renderPage()
    await screen.findByText('demo-box')

    fireEvent.click(screen.getByRole('button', { name: t('sessions.inspect') }))

    const modal = await screen.findByTestId('inspect-modal')
    expect(modal.textContent).toContain('SECRET=<redacted>')
    expect(modal.getAttribute('aria-modal')).toBe('true')

    fireEvent.click(within(modal).getByRole('button', { name: t('sessions.close') }))
    await waitFor(() => expect(screen.queryByTestId('inspect-modal')).toBeNull())
  })

  it('shows the empty state when no sessions exist', async () => {
    installApiMock()
    renderPage()

    await screen.findByText(t('sessions.empty'))
    expect(screen.queryByText(t('sessions.loading'))).toBeNull()
  })

  it('stops polling once nothing is active', async () => {
    vi.useFakeTimers()
    try {
      const api = installApiMock()
      api.rows = [seedRow({ Status: 'Exited (0) 5 minutes ago' })]
      renderPage()
      await drainMicrotasks()

      const polls = () =>
        api.calls.filter((call) => call.method === 'GET' && call.url === '/api/sessions').length
      expect(polls()).toBe(1)

      await vi.advanceTimersByTimeAsync(10_000)
      expect(polls()).toBe(1)
    } finally {
      vi.useRealTimers()
    }
  })

  it('pauses polling while the tab is hidden and resumes when visible', async () => {
    vi.useFakeTimers()
    try {
      const api = installApiMock()
      api.rows = [seedRow()] // "Up …" → active, so polling is armed
      renderPage()
      await drainMicrotasks()

      const polls = () =>
        api.calls.filter((call) => call.method === 'GET' && call.url === '/api/sessions').length
      expect(polls()).toBe(1)

      await vi.advanceTimersByTimeAsync(2000)
      expect(polls()).toBe(2)

      setDocumentHidden(true)
      await vi.advanceTimersByTimeAsync(10_000)
      expect(polls()).toBe(2)

      setDocumentHidden(false)
      await vi.advanceTimersByTimeAsync(2000)
      expect(polls()).toBe(3)
    } finally {
      vi.useRealTimers()
    }
  })

  // A transient /api/runs failure must not clear the last good runs list:
  // with runs wiped to [], the §7.5 conditional poller would see nothing
  // active (the sessions row is "Exited") and stall until remount.
  it('keeps the last good runs when one poll fetch fails', async () => {
    vi.useFakeTimers()
    try {
      const api = installApiMock()
      api.rows = [seedRow({ Status: 'Exited (0) 5 minutes ago' })]
      api.runs = [{ id: 'run-1', state: 'launching' }]
      renderPage()
      await drainMicrotasks()

      const sessionPolls = () =>
        api.calls.filter((call) => call.method === 'GET' && call.url === '/api/sessions').length
      const runPolls = () =>
        api.calls.filter((call) => call.method === 'GET' && call.url === '/api/runs').length
      expect(sessionPolls()).toBe(1)
      expect(runPolls()).toBe(1)

      // The next poll's runs fetch rejects once; sessions still answer.
      api.runsFailures = 1
      await vi.advanceTimersByTimeAsync(2000)
      expect(sessionPolls()).toBe(2)
      expect(runPolls()).toBe(2)

      // The launching run survived the blip → polling continues.
      await vi.advanceTimersByTimeAsync(2000)
      expect(sessionPolls()).toBe(3)
      expect(runPolls()).toBe(3)
    } finally {
      vi.useRealTimers()
    }
  })

  it('shows activity report for a session and handles missing report', async () => {
    const api = installApiMock()
    api.rows = [seedRow()]
    api.monitorReports['demo-box'] = {
      schemaVersion: 1,
      status: 'ok',
      network: { connections: [{ ip: '1.1.1.1', port: 443, proto: 'tcp' }] },
      warnings: ['partial capture'],
    }
    renderPage()
    await screen.findByText('demo-box')

    fireEvent.click(screen.getByRole('button', { name: t('sessions.activityReport') }))
    await screen.findByText(/1\.1\.1\.1/)
    expect(screen.getByText(/partial capture/i)).toBeTruthy()

    api.monitorReports['demo-box'] = { __status: 404, code: 'monitor_not_found', error: 'monitor not found' }
    fireEvent.click(screen.getByRole('button', { name: t('sessions.activityReport') }))
    await screen.findByText(t('sessions.monitorNoReport'))
  })

  it('shows recent run history and keeps activity report after session removal', async () => {
    const api = installApiMock()
    api.rows = [] // session already removed
    api.runHistory = [
      { run_id: 'run-123', container_name: 'demo-box', app: '/opt/Demo.AppImage', created_at: '2026-12-11T10:00:00Z' },
    ]
    api.monitorReports['run-123'] = {
      schemaVersion: 1,
      status: 'completed',
      network: { connections: [{ ip: '8.8.8.8', port: 53, proto: 'udp' }] },
      warnings: [],
    }
    renderPage()
    await screen.findByText('demo-box')
    expect(screen.getByText('run-123')).toBeTruthy()
    expect(screen.getByText('Demo.AppImage')).toBeTruthy()
    expect(screen.queryByText('/opt/Demo.AppImage')).toBeNull()
    expect(screen.getByText(t('sessions.empty'))).toBeTruthy()

    fireEvent.click(screen.getByRole('button', { name: t('launcher.activityReport') }))
    await screen.findByText(/8\.8\.8\.8/)
    expect(screen.getAllByText(/completed/i).length).toBeGreaterThan(0)
  })
})
