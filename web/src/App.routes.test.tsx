import { beforeEach, describe, expect, it } from 'vitest'
import { render, screen, waitFor } from '@solidjs/testing-library'
import App from './App'
import { setLocale, t } from './i18n/index'

function renderAt(path: string): void {
  window.history.pushState({}, '', path)
  render(() => <App />)
}

beforeEach(() => {
  localStorage.clear()
  setLocale('en')
  window.history.pushState({}, '', '/')
})

describe('routes', () => {
  it('redirects / to /launcher', async () => {
    renderAt('/')
    await screen.findByText(t('launcher.loading'))
    await waitFor(() => expect(window.location.pathname).toBe('/launcher'))
  })

  it('renders the launcher page at /launcher', async () => {
    renderAt('/launcher')
    await screen.findByRole('heading', { name: t('nav.launcher') })
    screen.getByText(t('launcher.loading'))
    expect(window.location.pathname).toBe('/launcher')
  })

  it('renders the sessions page at /sessions', async () => {
    renderAt('/sessions')
    await screen.findByRole('heading', { name: t('nav.sessions') })
    screen.getByText(t('sessions.loading'))
    expect(window.location.pathname).toBe('/sessions')
  })

  it('renders the session detail page at /sessions/:name', async () => {
    renderAt('/sessions/sbx-42')
    await screen.findByRole('heading', { name: t('session.title', { name: 'sbx-42' }) })
    screen.getByText(t('session.loading'))
    expect(window.location.pathname).toBe('/sessions/sbx-42')
  })

  it('renders the doctor page at /doctor', async () => {
    renderAt('/doctor')
    await screen.findByRole('heading', { name: t('nav.doctor') })
    screen.getByText(t('doctor.loading'))
    expect(window.location.pathname).toBe('/doctor')
  })

  it('renders the shell sidebar linking every section', async () => {
    renderAt('/launcher')
    await screen.findByRole('navigation', { name: t('nav.navigation') })
    const launcher = screen.getByRole('link', { name: t('nav.launcher') })
    const sessions = screen.getByRole('link', { name: t('nav.sessions') })
    const doctor = screen.getByRole('link', { name: t('nav.doctor') })
    expect(launcher.getAttribute('href')).toBe('/launcher')
    expect(sessions.getAttribute('href')).toBe('/sessions')
    expect(doctor.getAttribute('href')).toBe('/doctor')
    expect(launcher.getAttribute('aria-current')).toBe('page')
    expect(sessions.getAttribute('aria-current')).toBeNull()
    expect(doctor.getAttribute('aria-current')).toBeNull()
  })
})

describe('route loading fallback', () => {
  it('announces loading through a status region', async () => {
    const { RouteFallback } = await import('./App')
    render(() => <RouteFallback />)
    expect(screen.getByRole('status').textContent).toContain(t('nav.loading'))
  })
})
