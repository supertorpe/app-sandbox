import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor, within } from '@solidjs/testing-library'
import Launcher from './Launcher'
import { setLocale, t } from '../i18n/index'
import { DEFAULT_FORM, toRunSpec } from '../lib/launchForm'
import type { NamedConfigJson, RunSpecJson } from '../lib/launchForm'
import { encodePrefill } from '../lib/prefill'

const FIELD_GROUPS = [
  'group-app',
  'group-share',
  'group-display',
  'group-resources',
  'group-runtime',
  'group-env',
  'group-devices',
  'group-network',
  'group-identity',
  'group-lifecycle',
  'group-config',
] as const

interface RecordedCall {
  method: string
  url: string
  body: unknown
}

interface RunStateSeed {
  id: string
  state: string
  novnc_url?: string
  error?: string
}

interface ImageProfile {
  name: string
  built: boolean
  tag: string
}

interface ApiMock {
  configs: Map<string, NamedConfigJson>
  preview: { valid: boolean; errors: string[]; warnings: string[] }
  runStates: RunStateSeed[]
  calls: RecordedCall[]
  images: ImageProfile[]
  history: any[]
  monitorReports: Record<string, any | { __status: number; code: string; error: string }>
  /** When set, GET /api/runs/:id blocks on it before answering (in-flight tick). */
  runGate?: Promise<void>
  /** When set, POST /api/runs blocks on it before answering 202 (in-flight launch). */
  launchGate?: Promise<void>
  /** When set, GET /api/runs/:id throws this (simulates network failure). */
  runFetchError?: Error
  /** When set, GET /api/runs/:id returns this HTTP status/error. */
  runHttpError?: { status: number; code: string; error: string }
}

function respond(status: number, body: unknown): Response {
  return {
    status,
    statusText: status === 200 ? 'OK' : status === 202 ? 'Accepted' : 'Error',
    ok: status >= 200 && status < 300,
    text: async () => JSON.stringify(body),
    json: async () => body,
  } as Response
}

/** Server-side redaction: every env value becomes `<redacted>` unless reveal=1. */
function redactConfig(cfg: NamedConfigJson): NamedConfigJson {
  const vars: Record<string, string> = {}
  for (const key of Object.keys(cfg.Env.Vars ?? {})) vars[key] = '<redacted>'
  const envVars = (cfg.Options.env_vars ?? []).map((entry) => {
    const eq = entry.indexOf('=')
    return eq === -1 ? '<redacted>' : `${entry.slice(0, eq)}=<redacted>`
  })
  return {
    ...cfg,
    Env: { ...cfg.Env, Vars: vars },
    Options: { ...cfg.Options, env_vars: envVars },
  }
}

/** In-memory /api router standing in for the Go server. */
function installApiMock(): ApiMock {
  const api: ApiMock = {
    configs: new Map(),
    preview: { valid: true, errors: [], warnings: [] },
    runStates: [],
    calls: [],
    images: [],
    history: [],
    monitorReports: {},
  }
  vi.stubGlobal(
    'fetch',
    vi.fn(async (input: unknown, init?: RequestInit) => {
      const url = String(input)
      const method = init?.method ?? 'GET'
      const body = typeof init?.body === 'string' ? JSON.parse(init.body) : undefined
      api.calls.push({ method, url, body })

      if (method === 'GET' && url === '/api/images') {
        return respond(200, api.images)
      }
      if (method === 'GET' && url === '/api/configs') {
        return respond(200, [...api.configs.keys()].map((name) => ({ name })))
      }
      const configMatch = /^\/api\/configs\/([^/?]+)(\?.*)?$/.exec(url)
      if (configMatch) {
        const name = configMatch[1]!
        if (method === 'GET') {
          const cfg = api.configs.get(name)
          if (!cfg) return respond(404, { error: 'config not found', code: 'config_not_found' })
          const revealed = url.includes('reveal=1')
          return respond(200, revealed ? cfg : redactConfig(cfg))
        }
        if (method === 'PUT') {
          api.configs.set(name, { ...(body as NamedConfigJson), Name: name })
          return respond(200, { ok: true })
        }
        if (method === 'DELETE') {
          if (!api.configs.delete(name)) {
            return respond(404, { error: 'config not found', code: 'config_not_found' })
          }
          return respond(200, { ok: true })
        }
      }
      if (method === 'POST' && url === '/api/runs/preview') return respond(200, api.preview)
      if (method === 'GET' && url === '/api/runs/history') {
        return respond(200, api.history)
      }
      const monitorMatch = /^\/api\/runs\/([^/]+)\/monitor$/.exec(url)
      if (method === 'GET' && monitorMatch) {
        const report = api.monitorReports[monitorMatch[1]!]
        if (!report || (typeof report === 'object' && '__status' in report)) {
          const err = report as any
          return respond(err?.__status ?? 404, { error: err?.error ?? 'monitor not found', code: err?.code ?? 'monitor_not_found' })
        }
        return respond(200, report)
      }
      if (method === 'POST' && url === '/api/runs') {
        if (api.launchGate) await api.launchGate
        return respond(202, { id: 'run-1' })
      }
      const runMatch = /^\/api\/runs\/([^/]+)$/.exec(url)
      if (method === 'GET' && runMatch) {
        if (api.runGate) await api.runGate
        if (api.runFetchError) throw api.runFetchError
        if (api.runHttpError) return respond(api.runHttpError.status, { error: api.runHttpError.error, code: api.runHttpError.code })
        const next = api.runStates.length > 1 ? api.runStates.shift()! : api.runStates[0]
        if (!next) return respond(404, { error: 'run not found', code: 'run_not_found' })
        return respond(200, next)
      }
      return respond(404, { error: 'no route', code: 'not_found' })
    }),
  )
  return api
}

function seedConfig(name: string, optionsPatch: Partial<RunSpecJson> = {}): NamedConfigJson {
  return {
    Version: 1,
    Name: name,
    Description: 'seeded config',
    Target: { Kind: 'app', Path: '/opt/Demo.AppImage', Args: ['--fast'] },
    Options: { ...toRunSpec(DEFAULT_FORM), ...optionsPatch },
    Env: { Vars: {}, Files: [] },
  }
}

function inputOf(label: string): HTMLInputElement {
  return screen.getByLabelText(label) as HTMLInputElement
}

async function selectConfig(name: string): Promise<HTMLElement> {
  const listbox = await screen.findByRole('listbox', { name: t('launcher.savedConfigsList') })
  const option = await within(listbox).findByRole('option', { name })
  fireEvent.click(option)
  return option
}

beforeEach(() => {
  localStorage.clear()
  setLocale('en')
  window.history.pushState({}, '', '/launcher')
})

afterEach(() => {
  vi.useRealTimers()
  vi.unstubAllGlobals()
})

/** Drain chained promise continuations (fetch mock → api client → handlers). */
async function drainMicrotasks(rounds = 16): Promise<void> {
  for (let i = 0; i < rounds; i++) await Promise.resolve()
}

describe('Launcher page', () => {
  it('moves launch below the card and jumps to first invalid tab on launch', async () => {
    installApiMock()
    render(() => <Launcher />)

    expect(screen.queryByRole('tab', { name: t('launcher.tabRun') })).toBeNull()

    const launch = screen.getByRole('button', { name: t('launcher.launch') })
    expect(launch).toBeTruthy()

    fireEvent.input(screen.getByLabelText(t('launcher.appPath')), { target: { value: '' } })
    fireEvent.click(screen.getByRole('tab', { name: t('launcher.tabOptions') }))
    expect(screen.getByRole('tab', { name: t('launcher.tabOptions') }).getAttribute('aria-selected')).toBe('true')

    fireEvent.click(launch)

    await waitFor(() => {
      expect(screen.getByRole('tab', { name: t('launcher.tabTarget') }).getAttribute('aria-selected')).toBe('true')
    })
  })

  it('renders every field group and its headline fields', () => {
    installApiMock()
    render(() => <Launcher />)

    for (const id of FIELD_GROUPS) {
      expect(screen.getByTestId(id), `missing ${id}`).toBeTruthy()
    }
    expect(screen.getByRole('heading', { name: t('nav.launcher') })).toBeTruthy()
    expect(screen.getByLabelText(t('launcher.appPath'))).toBeTruthy()
    expect(screen.getByLabelText(t('launcher.resolution'))).toBeTruthy()
    expect(screen.getByLabelText(t('launcher.envVars'))).toBeTruthy()
    expect(screen.getByLabelText(t('launcher.bind'))).toBeTruthy()
    expect(screen.getByRole('button', { name: t('launcher.launch') })).toBeTruthy()
  })

  it('launches, polls every 500ms, and shows the noVNC link when ready', async () => {
    const api = installApiMock()
    api.runStates = [
      { id: 'run-1', state: 'launching' },
      {
        id: 'run-1',
        state: 'ready',
        novnc_url: 'http://127.0.0.1:6080/vnc.html?autoconnect=true&resize=remote&path=websockify',
      },
    ]
    const popup = { location: { href: '' }, close: vi.fn(), closed: false, opener: {} as unknown } as unknown as Window
    const open = vi.spyOn(window, 'open').mockReturnValue(popup)
    render(() => <Launcher />)

    fireEvent.input(inputOf(t('launcher.appPath')), { target: { value: '/bin/true' } })
    fireEvent.click(screen.getByRole('button', { name: t('launcher.launch') }))

    await waitFor(() => {
      const post = api.calls.find((call) => call.method === 'POST' && call.url === '/api/runs')
      expect(post).toBeTruthy()
      expect(post!.body).toMatchObject({ app_path: '/bin/true' })
    })

    // Opened synchronously in the click handler (popup-blocker safe).
    expect(open.mock.calls[0]).toEqual(['about:blank', '_blank'])

    // Status line walks launching → ready; ready carries a new-tab noVNC link.
    await waitFor(() =>
      expect(screen.getByTestId('run-status').textContent).toContain(t('launcher.statusLaunching')),
    )
    const expectedVnc = `http://${window.location.hostname}:6080/vnc.html?autoconnect=true&resize=remote&path=websockify`
    await waitFor(
      () => {
        const link = screen.getByRole('link', { name: t('launcher.openNoVNC') })
        expect(link.getAttribute('target')).toBe('_blank')
        expect(link.getAttribute('href')).toBe(expectedVnc)
      },
      { timeout: 3_000 },
    )
    expect(screen.getByTestId('run-status').textContent).toContain(t('launcher.statusReady'))
    await waitFor(() => expect(popup.location.href).toBe('/runs/run-1'))
    const polls = api.calls.filter(
      (call) => call.method === 'GET' && call.url === '/api/runs/run-1',
    )
    expect(polls.length).toBeGreaterThanOrEqual(2)
  })

  it('blocks launch and shows the field error when the app path is missing', async () => {
    const api = installApiMock()
    render(() => <Launcher />)

    fireEvent.click(screen.getByRole('button', { name: t('launcher.launch') }))

    await waitFor(() => expect(screen.getByText(t('launcher.errAppPath'))).toBeTruthy())
    expect(api.calls.some((call) => call.method === 'POST' && call.url === '/api/runs')).toBe(false)
  })

  it('loads a config into the form', async () => {
    const api = installApiMock()
    api.configs.set('demo', seedConfig('demo', { resolution: '1024x768x16', keep: true }))
    render(() => <Launcher />)

    await selectConfig('demo')

    await waitFor(() =>
      expect((screen.getByLabelText(t('launcher.appPath')) as HTMLInputElement).value).toBe(
        '/opt/Demo.AppImage',
      ),
    )
    expect((screen.getByLabelText(t('launcher.resolution')) as HTMLInputElement).value).toBe(
      '1024x768x16',
    )
    expect((screen.getByLabelText(t('launcher.keep')) as HTMLInputElement).checked).toBe(true)
    const listbox = screen.getByRole('listbox', { name: t('launcher.savedConfigsList') })
    expect(within(listbox).getByRole('option', { name: 'demo' }).getAttribute('aria-selected')).toBe('true')
    expect(
      api.calls.some((call) => call.method === 'GET' && call.url === '/api/configs/demo'),
    ).toBe(true)
  })

  it('saves the form under a new config name and refreshes the list', async () => {
    const api = installApiMock()
    render(() => <Launcher />)

    fireEvent.click(screen.getByRole('button', { name: t('launcher.saveConfig') }))
    const dialog = await screen.findByRole('dialog', { name: t('launcher.saveConfig') })
    fireEvent.input(within(dialog).getByLabelText(t('launcher.configName')), {
      target: { value: 'gaming' },
    })
    fireEvent.click(within(dialog).getByRole('button', { name: t('launcher.saveConfig') }))

    await waitFor(() => {
      const put = api.calls.find(
        (call) => call.method === 'PUT' && call.url === '/api/configs/gaming',
      )
      expect(put).toBeTruthy()
      expect(put!.body).toMatchObject({ Version: 1, Name: 'gaming' })
    })
    const listbox = await screen.findByRole('listbox', { name: t('launcher.savedConfigsList') })
    await waitFor(() =>
      expect(within(listbox).getByRole('option', { name: 'gaming' })).toBeTruthy(),
    )
  })

  it('renames by saving under the new name and deleting the old one', async () => {
    const api = installApiMock()
    api.configs.set('old', seedConfig('old'))
    render(() => <Launcher />)

    await selectConfig('old')
    await waitFor(() =>
      expect((screen.getByLabelText(t('launcher.appPath')) as HTMLInputElement).value).toBe(
        '/opt/Demo.AppImage',
      ),
    )

    fireEvent.click(screen.getByRole('button', { name: t('launcher.rename') }))
    const dialog = await screen.findByRole('dialog', { name: t('launcher.renameConfigTitle') })
    const nameInput = within(dialog).getByLabelText(t('launcher.configName')) as HTMLInputElement
    fireEvent.input(nameInput, { target: { value: 'new' } })
    fireEvent.click(within(dialog).getByRole('button', { name: t('launcher.rename') }))

    await waitFor(() => {
      const put = api.calls.findIndex(
        (call) => call.method === 'PUT' && call.url === '/api/configs/new',
      )
      const del = api.calls.findIndex(
        (call) => call.method === 'DELETE' && call.url === '/api/configs/old',
      )
      expect(put).toBeGreaterThanOrEqual(0)
      expect(del).toBeGreaterThan(put)
    })
    const listbox = await screen.findByRole('listbox', { name: t('launcher.savedConfigsList') })
    await waitFor(() =>
      expect(within(listbox).queryByRole('option', { name: 'old' })).toBeNull(),
    )
    expect(within(listbox).getByRole('option', { name: 'new' })).toBeTruthy()
  })

  it('validates through the preview endpoint: errors inline, warnings in the panel', async () => {
    const api = installApiMock()
    api.preview = {
      valid: false,
      errors: ['Invalid --resolution: 1920x1080 (expected WxHxD, depth 8|16|24|32)'],
      warnings: ['GPU passthrough (--gpu) exposes /dev/dri and increases host attack surface.'],
    }
    render(() => <Launcher />)

    fireEvent.click(screen.getByRole('button', { name: t('launcher.launch') }))

    await waitFor(() => {
      expect(
        api.calls.some(
          (call) => call.method === 'POST' && call.url === '/api/runs/preview',
        ),
      ).toBe(true)
      expect(screen.getByTestId('preview-errors').textContent).toContain(
        'Invalid --resolution: 1920x1080',
      )
      expect(screen.getByTestId('warnings-panel').textContent).toContain(
        'GPU passthrough (--gpu)',
      )
    })
    // The server's warning lives only in the warnings panel, never inline.
    expect(screen.getByTestId('preview-errors').textContent).not.toContain('GPU passthrough')
  })

  it('previews on form change after a debounce', async () => {
    const api = installApiMock()
    render(() => <Launcher />)

    fireEvent.input(screen.getByLabelText(t('launcher.resolution')), {
      target: { value: '800x600x24' },
    })

    await waitFor(
      () => {
        expect(
          api.calls.some(
            (call) => call.method === 'POST' && call.url === '/api/runs/preview',
          ),
        ).toBe(true)
      },
      { timeout: 2_000 },
    )
  })

  it('masks secret env values until revealed', async () => {
    const api = installApiMock()
    api.configs.set(
      'secret',
      seedConfig('secret', { env_vars: ['API_TOKEN=s3cr3t-value'] }),
    )
    render(() => <Launcher />)

    await selectConfig('secret')

    const envArea = (await waitFor(() => {
      const el = screen.getByLabelText(t('launcher.envVars')) as HTMLTextAreaElement
      expect(el.value).toContain('API_TOKEN=••••')
      return el
    })) as HTMLTextAreaElement
    expect(envArea.value).not.toContain('s3cr3t-value')
    expect(envArea.value).not.toContain('<redacted>')

    fireEvent.click(await screen.findByRole('button', { name: t('launcher.reveal') }))

    await waitFor(() =>
      expect((screen.getByLabelText(t('launcher.envVars')) as HTMLTextAreaElement).value).toBe(
        'API_TOKEN=s3cr3t-value',
      ),
    )
    expect(api.calls.some((call) => call.url === '/api/configs/secret?reveal=1')).toBe(true)
  })

  it('ignores a second launch click while the first POST is in flight', async () => {
    const api = installApiMock()
    api.runStates = [{ id: 'run-1', state: 'ready', novnc_url: 'http://127.0.0.1:6080/vnc.html' }]
    render(() => <Launcher />)
    fireEvent.input(screen.getByLabelText(t('launcher.appPath')), {
      target: { value: '/bin/true' },
    })

    const launch = screen.getByRole('button', { name: t('launcher.launch') })
    fireEvent.click(launch)
    fireEvent.click(launch)

    const posts = () =>
      api.calls.filter((call) => call.method === 'POST' && call.url === '/api/runs').length
    await waitFor(() => expect(posts()).toBe(1))
    await new Promise((resolve) => setTimeout(resolve, 50))
    expect(posts()).toBe(1)
  })

  it('does not re-arm the poll after unmount while a tick is in flight', async () => {
    vi.useFakeTimers()
    try {
      const api = installApiMock()
      api.runStates = [{ id: 'run-1', state: 'launching' }]
      let releaseRun: () => void = () => {}
      api.runGate = new Promise<void>((resolve) => {
        releaseRun = resolve
      })

      const { unmount } = render(() => <Launcher />)
      fireEvent.input(screen.getByLabelText(t('launcher.appPath')), {
        target: { value: '/bin/true' },
      })
        fireEvent.click(screen.getByRole('button', { name: t('launcher.launch') }))
      await drainMicrotasks() // POST settles; the first GET is issued and gated
      expect(api.calls.some((call) => call.method === 'GET' && call.url === '/api/runs/run-1')).toBe(
        true,
      )

      const before = api.calls.length
      unmount()
      releaseRun()
      await drainMicrotasks() // the in-flight tick resolves after cleanup
      await vi.advanceTimersByTimeAsync(5_000) // a leaked re-arm would poll again here
      expect(api.calls.length).toBe(before)
    } finally {
      vi.useRealTimers()
    }
  })

  it('does not start polling when unmounted during the launch POST', async () => {
    vi.useFakeTimers()
    try {
      const api = installApiMock()
      let releaseLaunch: () => void = () => {}
      api.launchGate = new Promise<void>((resolve) => {
        releaseLaunch = resolve
      })

      const { unmount } = render(() => <Launcher />)
      fireEvent.input(screen.getByLabelText(t('launcher.appPath')), {
        target: { value: '/bin/true' },
      })
        fireEvent.click(screen.getByRole('button', { name: t('launcher.launch') }))
      await drainMicrotasks() // POST issued, gated
      unmount()
      releaseLaunch()
      await drainMicrotasks() // POST resolves after cleanup
      await vi.advanceTimersByTimeAsync(5_000)
      expect(
        api.calls.some(
          (call) =>
            call.method === 'GET' &&
            call.url.startsWith('/api/runs/') &&
            call.url !== '/api/runs/history',
        ),
      ).toBe(false)
    } finally {
      vi.useRealTimers()
    }
  })

  it('settles to failed and stops polling when the run status endpoint returns an HTTP error', async () => {
    vi.useFakeTimers()
    try {
      const api = installApiMock()
      api.runHttpError = { status: 404, code: 'run_not_found', error: 'run not found' }

      render(() => <Launcher />)
      fireEvent.input(screen.getByLabelText(t('launcher.appPath')), {
        target: { value: '/bin/true' },
      })
        fireEvent.click(screen.getByRole('button', { name: t('launcher.launch') }))
      await drainMicrotasks() // POST resolves, first poll tick issued
      await drainMicrotasks() // poll tick receives 404 and settles
      await drainMicrotasks()

      expect(screen.getByTestId('run-status').textContent).toContain(t('launcher.statusFailed'))
      expect(screen.getByTestId('run-status').textContent).toContain('run not found')

      const pollsBefore = api.calls.filter(
        (call) => call.method === 'GET' && call.url === '/api/runs/run-1',
      ).length
      expect(pollsBefore).toBeGreaterThanOrEqual(1)
      await vi.advanceTimersByTimeAsync(2_000)
      await drainMicrotasks()
      const pollsAfter = api.calls.filter(
        (call) => call.method === 'GET' && call.url === '/api/runs/run-1',
      ).length
      expect(pollsAfter).toBe(pollsBefore)
    } finally {
      vi.useRealTimers()
    }
  })

  it('retries polling on transient network failure and keeps last known state', async () => {
    vi.useFakeTimers()
    try {
      const api = installApiMock()
      api.runStates = [
        { id: 'run-1', state: 'launching' },
        { id: 'run-1', state: 'ready', novnc_url: 'http://127.0.0.1:6080/vnc.html?autoconnect=true' },
      ]

      render(() => <Launcher />)
      fireEvent.input(screen.getByLabelText(t('launcher.appPath')), {
        target: { value: '/bin/true' },
      })
        fireEvent.click(screen.getByRole('button', { name: t('launcher.launch') }))
      await drainMicrotasks() // POST resolves
      await drainMicrotasks() // first poll returns launching
      await drainMicrotasks()
      expect(screen.getByTestId('run-status').textContent).toContain(t('launcher.statusLaunching'))

      // Next poll attempt fails with a transient network error.
      api.runFetchError = new TypeError('Failed to fetch')
      await vi.advanceTimersByTimeAsync(500)
      await drainMicrotasks()
      await drainMicrotasks()
      await drainMicrotasks()

      // Still shows last known launching state (not failed).
      expect(screen.getByTestId('run-status').textContent).toContain(t('launcher.statusLaunching'))
      expect(screen.getByTestId('run-status').textContent).not.toContain(t('launcher.statusFailed'))

      // Network recovers; polling should continue and reach ready.
      api.runFetchError = undefined
      await vi.advanceTimersByTimeAsync(500)
      await drainMicrotasks()
      await drainMicrotasks()
      await drainMicrotasks()

      expect(screen.getByTestId('run-status').textContent).toContain(t('launcher.statusReady'))
      const polls = api.calls.filter(
        (call) => call.method === 'GET' && call.url === '/api/runs/run-1',
      )
      expect(polls.length).toBeGreaterThanOrEqual(3)
    } finally {
      vi.useRealTimers()
    }
  })

  it('renders launcher tabs and switches panels', () => {
    installApiMock()
    render(() => <Launcher />)

    const targetTab = screen.getByRole('tab', { name: /target/i })
    expect(targetTab.getAttribute('aria-selected')).toBe('true')
    expect(targetTab.getAttribute('tabindex')).toBe('0')

    const resourcesTab = screen.getByRole('tab', { name: /resources/i })
    fireEvent.click(resourcesTab)

    expect(resourcesTab.getAttribute('aria-selected')).toBe('true')
    expect(targetTab.getAttribute('aria-selected')).toBe('false')
    expect(targetTab.getAttribute('tabindex')).toBe('-1')
    expect(screen.getByLabelText(t('launcher.memory'))).toBeTruthy()
  })

  it('moves tab focus with arrow keys', () => {
    installApiMock()
    render(() => <Launcher />)

    const tabs = screen.getAllByRole('tab')
    const targetTab = screen.getByRole('tab', { name: /target/i })
    targetTab.focus()
    fireEvent.keyDown(targetTab, { key: 'ArrowRight' })

    const sharingTab = screen.getByRole('tab', { name: /sharing/i })
    expect(sharingTab.getAttribute('aria-selected')).toBe('true')
    expect(document.activeElement).toBe(sharingTab)

    fireEvent.keyDown(sharingTab, { key: 'End' })
    const optionsTab = screen.getByRole('tab', { name: /options/i })
    expect(optionsTab.getAttribute('aria-selected')).toBe('true')
    expect(document.activeElement).toBe(optionsTab)

    fireEvent.keyDown(optionsTab, { key: 'Home' })
    expect(targetTab.getAttribute('aria-selected')).toBe('true')
    expect(document.activeElement).toBe(targetTab)

    // ArrowLeft from first wraps to last
    fireEvent.keyDown(targetTab, { key: 'ArrowLeft' })
    expect(optionsTab.getAttribute('aria-selected')).toBe('true')
    expect(tabs).toHaveLength(5)
  })

  it('prefills form from prefill query without launching', async () => {
    const api = installApiMock()
    const search = encodePrefill({ app_path: '/opt/demo.AppImage', bind: '0.0.0.0' })
    window.history.pushState({}, '', `/launcher${search}`)

    render(() => <Launcher />)

    await waitFor(() => {
      expect((screen.getByLabelText(t('launcher.appPath')) as HTMLInputElement).value).toBe(
        '/opt/demo.AppImage',
      )
    })
    expect((screen.getByLabelText(t('launcher.bind')) as HTMLInputElement).value).toBe('0.0.0.0')
    expect(api.calls.some((call) => call.method === 'POST' && call.url === '/api/runs')).toBe(false)
  })

  it('renders image selector with built-in option', async () => {
    const api = installApiMock()
    api.images = [{ name: 'my-img', built: true, tag: 'app-sandbox-image-my-img:latest' }]
    render(() => <Launcher />)

    const trigger = await screen.findByLabelText(t('launcher.image'))
    expect(trigger.textContent).toContain(t('launcher.imageBuiltin'))
    await waitFor(() => {
      const list = trigger.parentElement?.querySelector('[role="listbox"]')
      const options = Array.from(list?.querySelectorAll('[role="option"]') ?? []).map((o) => o.textContent?.trim())
      expect(options).toContain(t('launcher.imageBuiltin'))
      expect(options).toContain('my-img')
    })
  })

  it('renders monitor toggles with defaults', () => {
    installApiMock()
    render(() => <Launcher />)

    fireEvent.click(screen.getByRole('tab', { name: t('launcher.tabOptions') }))
    const net = screen.getByLabelText('Monitor network activity') as HTMLInputElement
    const fs = screen.getByLabelText('Monitor file access (reduced isolation)') as HTMLInputElement
    expect(net.checked).toBe(true)
    expect(fs.checked).toBe(false)
  })

  it('shows activity report for current run and handles missing report', async () => {
    const api = installApiMock()
    api.runStates = [{ id: 'run-1', state: 'ready', novnc_url: 'http://127.0.0.1:6080/vnc.html' }]
    api.monitorReports['run-1'] = {
      schemaVersion: 1,
      status: 'ok',
      network: { connections: [{ ip: '93.184.216.34', port: 443, proto: 'tcp' }] },
      warnings: ['dns capture deferred'],
    }
    render(() => <Launcher />)

    fireEvent.input(screen.getByLabelText(t('launcher.appPath')), { target: { value: '/bin/true' } })
    fireEvent.click(screen.getByRole('button', { name: t('launcher.launch') }))

    await waitFor(() => expect(screen.getByTestId('run-status').textContent).toContain(t('launcher.statusReady')))
    fireEvent.click(screen.getByRole('button', { name: t('launcher.activityReport') }))

    await screen.findByText(/93\.184\.216\.34/)
    expect(screen.getByText(/dns capture deferred/i)).toBeTruthy()

    api.monitorReports['run-1'] = { __status: 404, code: 'monitor_not_found', error: 'monitor not found' }
    fireEvent.click(screen.getByRole('button', { name: t('launcher.activityReport') }))
    await screen.findByText(t('launcher.monitorNoReport'))
  })
})
