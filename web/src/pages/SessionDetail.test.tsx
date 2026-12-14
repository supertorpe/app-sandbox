import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor, within } from '@solidjs/testing-library'
import { Route, Router } from '@solidjs/router'
import SessionDetail from './SessionDetail'
import { AppToaster } from '../lib/toast'
import { setLocale, t } from '../i18n/index'

const SERVER_NOVNC = 'http://127.0.0.1:6080/vnc.html?autoconnect=true&resize=remote&path=websockify'
const NOVNC = `http://${window.location.hostname}:6080/vnc.html?autoconnect=true&resize=remote&path=websockify`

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
  exit_code?: number
  error?: string
}

interface RecordedCall {
  method: string
  url: string
}

interface ApiMock {
  rows: SessionRow[]
  runs: RunState[]
  calls: RecordedCall[]
  /** Applied to api.runs when a stop/detach control call succeeds (or 409s). */
  runsAfterControl: RunState[] | null
  /** When true, POST stop answers 409 already_finished. */
  stopConflict: boolean
  /** Audit record body; undefined → 404 audit_not_found. */
  audit: unknown
  openUrl: string
}

function respond(status: number, body: unknown): Response {
  return {
    status,
    statusText:
      status === 200
        ? 'OK'
        : status === 404
          ? 'Not Found'
          : status === 409
            ? 'Conflict'
            : 'Error',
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
    calls: [],
    runsAfterControl: null,
    stopConflict: false,
    audit: undefined,
    openUrl: SERVER_NOVNC,
  }
  vi.stubGlobal(
    'fetch',
    vi.fn(async (input: unknown, init?: RequestInit) => {
      const url = String(input)
      const method = init?.method ?? 'GET'
      api.calls.push({ method, url })

      if (method === 'GET' && url === '/api/runs') return respond(200, api.runs)
      if (method === 'GET' && url === '/api/sessions') return respond(200, api.rows)
      if (method === 'POST' && /^\/api\/runs\/[^/]+\/(stop|detach)$/.test(url)) {
        if (url.endsWith('/stop') && api.stopConflict) {
          if (api.runsAfterControl) api.runs = api.runsAfterControl
          return respond(409, { error: 'run already finished', code: 'already_finished' })
        }
        if (api.runsAfterControl) api.runs = api.runsAfterControl
        return respond(200, { ok: true })
      }
      if (method === 'POST' && /^\/api\/sessions\/[^/]+\/open$/.test(url)) {
        return respond(200, { url: api.openUrl })
      }
      if (method === 'POST' && /^\/api\/sessions\/[^/]+\/stop$/.test(url)) {
        return respond(200, { ok: true })
      }
      if (method === 'GET' && /^\/api\/sessions\/[^/]+\/logs(\?.*)?$/.test(url)) {
        return respond(200, '') // no body → the viewer idles without erroring
      }
      if (method === 'GET' && /^\/api\/sessions\/[^/]+\/audit$/.test(url)) {
        if (api.audit === undefined) {
          return respond(404, { error: 'audit record not found', code: 'audit_not_found' })
        }
        return respond(200, api.audit)
      }
      if (method === 'GET' && /^\/api\/sessions\/[^/]+\/inspect$/.test(url)) {
        return respond(200, '{"Config":{"Labels":{}}}')
      }
      if (method === 'DELETE' && /^\/api\/sessions\/[^/?]+(\?.*)?$/.test(url)) {
        return respond(200, { ok: true })
      }
      return respond(404, { error: 'no route', code: 'not_found' })
    }),
  )
  return api
}

function seedRow(name: string, patch: Partial<SessionRow> = {}): SessionRow {
  return {
    Name: name,
    Status: 'Up 2 minutes',
    App: '/opt/Demo.AppImage',
    Profile: '-',
    Created: '2 minutes ago',
    URL: '-',
    ...patch,
  }
}

function renderDetail(name: string): void {
  window.history.pushState({}, '', `/sessions/${name}`)
  render(() => (
    <>
      <Router>
        <Route path="/sessions/:name" component={SessionDetail} />
      </Router>
      <AppToaster />
    </>
  ))
}

beforeEach(() => {
  setLocale('en')
})

afterEach(() => {
  vi.useRealTimers()
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

describe('SessionDetail page', () => {
  it('stops a run: finished state with the exit code shown', async () => {
    const api = installApiMock()
    api.runs = [
      { id: 'run-1', state: 'ready', container_name: 'sbx-42', novnc_url: NOVNC },
    ]
    api.runsAfterControl = [
      { id: 'run-1', state: 'finished', container_name: 'sbx-42', exit_code: 0 },
    ]
    renderDetail('sbx-42')

    const stop = (await screen.findByTestId('run-stop')) as HTMLButtonElement
    expect(stop.disabled).toBe(false)
    const link = screen.getByRole('link', { name: t('launcher.openNoVNC') })
    expect(link.getAttribute('href')).toBe(NOVNC)
    expect(link.getAttribute('target')).toBe('_blank')

    fireEvent.click(stop)

    await waitFor(() =>
      expect(
        api.calls.some(
          (call) => call.method === 'POST' && call.url === '/api/runs/run-1/stop',
        ),
      ).toBe(true),
    )
    await screen.findByText(t('launcher.statusFinished'))
    expect(screen.getByTestId('run-exit-code').textContent).toBe(
      t('session.exitCode', { code: 0 }),
    )
    expect(stop.disabled).toBe(true)
    expect(screen.queryAllByRole('alert')).toEqual([])
  })

  it('detaches a run without showing an error', async () => {
    const api = installApiMock()
    api.runs = [{ id: 'run-1', state: 'ready', container_name: 'sbx-42' }]
    api.runsAfterControl = [{ id: 'run-1', state: 'detached', container_name: 'sbx-42' }]
    renderDetail('sbx-42')

    fireEvent.click(await screen.findByTestId('run-detach'))

    await waitFor(() =>
      expect(
        api.calls.some(
          (call) => call.method === 'POST' && call.url === '/api/runs/run-1/detach',
        ),
      ).toBe(true),
    )
    await screen.findByText(t('launcher.statusDetached'))
    expect(screen.queryByTestId('run-error')).toBeNull()
    expect(screen.queryByTestId('run-exit-code')).toBeNull()
    expect(screen.queryAllByRole('alert')).toEqual([])
  })

  it('handles 409 already_finished by refreshing the state', async () => {
    const api = installApiMock()
    api.runs = [{ id: 'run-1', state: 'ready', container_name: 'sbx-42' }]
    api.runsAfterControl = [
      { id: 'run-1', state: 'finished', container_name: 'sbx-42', exit_code: 7 },
    ]
    api.stopConflict = true
    renderDetail('sbx-42')

    fireEvent.click(await screen.findByTestId('run-stop'))

    await waitFor(() =>
      expect(
        api.calls.some(
          (call) => call.method === 'POST' && call.url === '/api/runs/run-1/stop',
        ),
      ).toBe(true),
    )
    await screen.findByText(t('launcher.statusFinished'))
    expect(screen.getByTestId('run-exit-code').textContent).toBe(
      t('session.exitCode', { code: 7 }),
    )
    // The conflict is a state race, not a user-facing failure: no error toast.
    expect(screen.queryAllByRole('alert')).toEqual([])
  })

  it('shows the audit record when the run is finished', async () => {
    const api = installApiMock()
    api.runs = [{ id: 'run-1', state: 'finished', container_name: 'sbx-42', exit_code: 3 }]
    api.audit = { SchemaVersion: 1, Name: 'sbx-42', ExitCode: 3 }
    renderDetail('sbx-42')

    const audit = await screen.findByTestId('audit-record')
    expect(audit.textContent).toContain('SchemaVersion')
    expect(screen.getByRole('heading', { name: t('session.audit') })).toBeTruthy()
    expect(screen.getByTestId('run-exit-code').textContent).toBe(
      t('session.exitCode', { code: 3 }),
    )
  })

  it('hides the audit section when the record is missing (404)', async () => {
    const api = installApiMock()
    api.runs = [{ id: 'run-1', state: 'finished', container_name: 'sbx-42', exit_code: 0 }]
    api.audit = undefined
    renderDetail('sbx-42')

    await screen.findByTestId('run-exit-code')
    await waitFor(() =>
      expect(api.calls.some((call) => call.url.endsWith('/audit'))).toBe(true),
    )
    expect(screen.queryByTestId('audit-record')).toBeNull()
  })

  // §7.9-3: a CLI-launched session (`app-sandbox run --audit`) — or a
  // dashboard run pruned after the 5-minute retention — has no live
  // RunManager match, yet its audit record must still be shown.
  it('shows the audit record for a session with no matching run', async () => {
    const api = installApiMock()
    api.runs = []
    api.rows = [seedRow('cli-box')]
    api.audit = { SchemaVersion: 1, Name: 'cli-box', ExitCode: 0 }
    renderDetail('cli-box')

    const audit = await screen.findByTestId('audit-record')
    expect(audit.textContent).toContain('SchemaVersion')
    expect(screen.getByRole('heading', { name: t('session.audit') })).toBeTruthy()
    // The plain-session view (not the run view) is what renders it.
    expect(screen.getByTestId('session-rm')).toBeTruthy()
    expect(screen.queryByTestId('run-stop')).toBeNull()
    expect(api.calls.some((call) => call.url === '/api/sessions/cli-box/audit')).toBe(true)
  })

  it('hides the audit section for a non-run session when the record is missing (404)', async () => {
    const api = installApiMock()
    api.runs = []
    api.rows = [seedRow('cli-box')]
    api.audit = undefined
    renderDetail('cli-box')

    await screen.findByTestId('session-rm')
    await waitFor(() =>
      expect(api.calls.some((call) => call.url.endsWith('/audit'))).toBe(true),
    )
    expect(screen.queryByTestId('audit-record')).toBeNull()
    expect(screen.queryAllByRole('alert')).toEqual([])
  })

  it('renders session controls and logs for a non-run session', async () => {
    const api = installApiMock()
    api.runs = []
    api.rows = [seedRow('cli-box')]
    renderDetail('cli-box')

    await screen.findByRole('heading', { name: t('session.logs') })
    expect(screen.getByText('Up 2 minutes')).toBeTruthy()
    expect(screen.queryByTestId('run-stop')).toBeNull()
    expect(screen.getByTestId('session-rm')).toBeTruthy()

    // Inspect opens the redacted modal.
    fireEvent.click(screen.getByTestId('session-inspect'))
    const modal = await screen.findByTestId('inspect-modal')
    expect(modal.textContent).toContain('Config')
    fireEvent.click(within(modal).getByRole('button', { name: t('sessions.close') }))
    await waitFor(() => expect(screen.queryByTestId('inspect-modal')).toBeNull())

    // Stop posts to the sessions endpoint.
    fireEvent.click(screen.getByTestId('session-stop'))
    await waitFor(() =>
      expect(
        api.calls.some(
          (call) => call.method === 'POST' && call.url === '/api/sessions/cli-box/stop',
        ),
      ).toBe(true),
    )
    // Nothing to map onto a run → the URL resolver is never invoked.
    expect(api.calls.filter((call) => call.url.includes('/open'))).toEqual([])
  })

  it('matches an active run by its resolved noVNC URL', async () => {
    const api = installApiMock()
    // Mid-run the server exposes no container_name; the session URL is '-'
    // until POST /open resolves it.
    api.runs = [{ id: 'run-1', state: 'ready', novnc_url: SERVER_NOVNC }]
    api.rows = [seedRow('sbx-42', { URL: '-' })]
    api.openUrl = SERVER_NOVNC
    renderDetail('sbx-42')

    const stop = await screen.findByTestId('run-stop', {}, { timeout: 3_000 })
    expect(stop).toBeTruthy()
    expect(
      api.calls.some(
        (call) => call.method === 'POST' && call.url === '/api/sessions/sbx-42/open',
      ),
    ).toBe(true)
    expect(screen.getByRole('link', { name: t('launcher.openNoVNC') })).toBeTruthy()
    expect(screen.queryByTestId('session-not-found')).toBeNull()
  })

  it('reports a missing session', async () => {
    const api = installApiMock()
    api.runs = []
    api.rows = []
    renderDetail('ghost')

    const missing = await screen.findByTestId('session-not-found')
    expect(missing.textContent).toBe(t('session.notFound', { name: 'ghost' }))
    expect(screen.queryByText(t('session.loading'))).toBeNull()
  })
})
