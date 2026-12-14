import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor, within } from '@solidjs/testing-library'
import Doctor from './Doctor'
import { AppToaster } from '../lib/toast'
import { setLocale, t } from '../i18n/index'

const INSTALL_PATH = '/home/user/.local/share/applications/app-sandbox.desktop'

interface DoctorReport {
  ok: boolean
  lines: string[]
}

interface RecordedCall {
  method: string
  url: string
}

interface ApiMock {
  report: DoctorReport
  calls: RecordedCall[]
}

function respond(status: number, body: unknown): Response {
  return {
    status,
    statusText: status === 200 ? 'OK' : 'Error',
    ok: status >= 200 && status < 300,
    text: async () => JSON.stringify(body),
    json: async () => body,
  } as Response
}

/** In-memory /api router standing in for the Go server. */
function installApiMock(): ApiMock {
  const api: ApiMock = {
    report: {
      ok: false,
      lines: [
        '[sandbox] docker: ok',
        '[sandbox] docker daemon: unreachable',
        '[sandbox] browser opener: ok',
        '[sandbox] cache writable: failed (/home/user/.cache/app-sandbox)',
      ],
    },
    calls: [],
  }
  vi.stubGlobal(
    'fetch',
    vi.fn(async (input: unknown, init?: RequestInit) => {
      const url = String(input)
      const method = init?.method ?? 'GET'
      api.calls.push({ method, url })

      if (method === 'GET' && url === '/api/doctor') return respond(200, api.report)
      if (method === 'POST' && url === '/api/desktop/install') {
        return respond(200, { path: INSTALL_PATH })
      }
      if (method === 'POST' && url === '/api/desktop/uninstall') {
        return respond(200, { ok: true })
      }
      return respond(404, { error: 'no route', code: 'not_found' })
    }),
  )
  return api
}

function renderPage(): void {
  render(() => (
    <>
      <Doctor />
      <AppToaster />
    </>
  ))
}

beforeEach(() => {
  setLocale('en')
})

afterEach(() => {
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

describe('Doctor page', () => {
  it('renders pass/fail classes per line and an overall status', async () => {
    installApiMock()
    renderPage()

    await screen.findByText('[sandbox] docker: ok')
    const passLine = screen.getByText('[sandbox] docker: ok').closest('li')!
    expect(passLine.getAttribute('data-status')).toBe('pass')
    expect(passLine.className).toContain('text-emerald')

    const failLine = screen
      .getByText('[sandbox] docker daemon: unreachable')
      .closest('li')!
    expect(failLine.getAttribute('data-status')).toBe('fail')
    expect(failLine.className).toContain('text-rose')

    const cacheLine = screen
      .getByText('[sandbox] cache writable: failed (/home/user/.cache/app-sandbox)')
      .closest('li')!
    expect(cacheLine.getAttribute('data-status')).toBe('fail')

    expect(screen.getByTestId('doctor-status').textContent).toBe(t('doctor.issues'))
  })

  it('renders a healthy report with zero red lines and a green badge', async () => {
    const api = installApiMock()
    // A machine that passes: opener missing and image/kvm absent never flip
    // doctor.Report's ok, so none of them may render red.
    api.report = {
      ok: true,
      lines: [
        '[sandbox] docker: ok',
        '[sandbox] docker daemon: ok',
        '[sandbox] browser opener: missing (URL will still be printed)',
        '[sandbox] cache writable: ok (/home/user/.cache/app-sandbox)',
        '[sandbox] image: present (app-sandbox:abc123)',
        '[sandbox] image: not present (app-sandbox:abc123-nono)',
        '[sandbox] kvm: not present (info only)',
      ],
    }
    renderPage()

    await screen.findByText('[sandbox] docker: ok')
    const status = screen.getByTestId('doctor-status')
    expect(status.textContent).toBe(t('doctor.ok'))
    expect(status.className).toContain('text-emerald')

    const items = within(screen.getByTestId('page-doctor')).getAllByRole('listitem')
    expect(items).toHaveLength(7)
    const red = items.filter(
      (item) =>
        item.getAttribute('data-status') === 'fail' || item.className.includes('text-rose'),
    )
    expect(red.map((item) => item.textContent)).toEqual([])

    // Info-only lines get a distinct neutral treatment, never red.
    const opener = screen
      .getByText('[sandbox] browser opener: missing (URL will still be printed)')
      .closest('li')!
    expect(opener.getAttribute('data-status')).toBe('info')
    expect(opener.className).toContain('text-amber')
    const kvm = screen.getByText('[sandbox] kvm: not present (info only)').closest('li')!
    expect(kvm.getAttribute('data-status')).toBe('info')
    const image = screen
      .getByText('[sandbox] image: not present (app-sandbox:abc123-nono)')
      .closest('li')!
    expect(image.getAttribute('data-status')).toBe('info')
  })

  it('marks only ok-flipping checks red while problem wording stays neutral', async () => {
    const api = installApiMock()
    // doctor.go flips ok ONLY on docker: missing, docker daemon: unreachable,
    // cache writable: failed and the trailing issues found — a browser-opener
    // missing must not go red even when the report as a whole fails.
    api.report = {
      ok: false,
      lines: [
        '[sandbox] docker: missing',
        '[sandbox] browser opener: missing (URL will still be printed)',
        '[sandbox] doctor: issues found',
      ],
    }
    renderPage()

    await screen.findByText('[sandbox] docker: missing')
    const docker = screen.getByText('[sandbox] docker: missing').closest('li')!
    expect(docker.getAttribute('data-status')).toBe('fail')
    expect(docker.className).toContain('text-rose')

    const issues = screen.getByText('[sandbox] doctor: issues found').closest('li')!
    expect(issues.getAttribute('data-status')).toBe('fail')
    expect(issues.className).toContain('text-rose')

    const opener = screen
      .getByText('[sandbox] browser opener: missing (URL will still be printed)')
      .closest('li')!
    expect(opener.getAttribute('data-status')).toBe('info')
    expect(opener.className).not.toContain('text-rose')

    expect(screen.getByTestId('doctor-status').textContent).toBe(t('doctor.issues'))
  })

  it('installs the desktop entry and refreshes the button state', async () => {
    const api = installApiMock()
    renderPage()

    const status = await screen.findByTestId('doctor-status')
    expect(status).toBeTruthy()
    const install = screen.getByTestId('doctor-install') as HTMLButtonElement
    expect(install.disabled).toBe(false)

    fireEvent.click(install)

    await waitFor(() =>
      expect(
        api.calls.some(
          (call) => call.method === 'POST' && call.url === '/api/desktop/install',
        ),
      ).toBe(true),
    )
    await screen.findByText(t('doctor.toastInstallDone', { path: INSTALL_PATH }))
    expect((screen.getByTestId('doctor-install') as HTMLButtonElement).disabled).toBe(true)
  })

  it('uninstalls after confirmation and re-enables the install button', async () => {
    const api = installApiMock()
    const confirm = vi.spyOn(window, 'confirm').mockReturnValue(true)
    renderPage()

    fireEvent.click(await screen.findByTestId('doctor-install'))
    await waitFor(() =>
      expect(
        api.calls.some(
          (call) => call.method === 'POST' && call.url === '/api/desktop/install',
        ),
      ).toBe(true),
    )
    await waitFor(() =>
      expect((screen.getByTestId('doctor-install') as HTMLButtonElement).disabled).toBe(true),
    )

    fireEvent.click(screen.getByTestId('doctor-uninstall'))

    await waitFor(() => {
      expect(confirm).toHaveBeenCalledWith(t('doctor.confirmUninstall'))
      expect(
        api.calls.some(
          (call) => call.method === 'POST' && call.url === '/api/desktop/uninstall',
        ),
      ).toBe(true)
    })
    await screen.findByText(t('doctor.toastUninstallDone'))
    expect((screen.getByTestId('doctor-install') as HTMLButtonElement).disabled).toBe(false)
    expect((screen.getByTestId('doctor-uninstall') as HTMLButtonElement).disabled).toBe(true)
  })

  it('does not uninstall when the confirmation is cancelled', async () => {
    const api = installApiMock()
    const confirm = vi.spyOn(window, 'confirm').mockReturnValue(false)
    renderPage()

    fireEvent.click(await screen.findByTestId('doctor-uninstall'))

    await waitFor(() => expect(confirm).toHaveBeenCalled())
    expect(
      api.calls.filter(
        (call) => call.method === 'POST' && call.url === '/api/desktop/uninstall',
      ),
    ).toEqual([])
  })
})
