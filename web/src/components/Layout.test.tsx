import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen } from '@solidjs/testing-library'
import { MemoryRouter, Route } from '@solidjs/router'
import { Layout } from './Layout'
import { setLocale } from '../i18n/index'

function stubMatchMedia(matches: boolean): void {
  vi.stubGlobal(
    'matchMedia',
    vi.fn().mockImplementation((query: string) => ({
      matches,
      media: query,
      onchange: null,
      addListener: vi.fn(),
      removeListener: vi.fn(),
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
      dispatchEvent: vi.fn(),
    })),
  )
}

function renderLayout(): void {
  render(() => (
    <MemoryRouter root={(props) => <Layout>{props.children}</Layout>}>
      <Route path="/" component={() => <div>home</div>} />
    </MemoryRouter>
  ))
}

beforeEach(() => {
  setLocale('en')
  localStorage.clear()
})

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

describe('Layout sidebar', () => {
  it('toggles sidebar collapse and persists state', async () => {
    stubMatchMedia(false)
    renderLayout()

    const aside = screen.getByTestId('sidebar')
    expect(aside.getAttribute('data-collapsed')).toBe('false')

    const toggle = screen.getByRole('button', { name: 'Collapse sidebar' })
    await fireEvent.click(toggle)

    expect(aside.getAttribute('data-collapsed')).toBe('true')
    expect(localStorage.getItem('app-sandbox.sidebar-collapsed')).toBe('1')

    const expand = screen.getByRole('button', { name: 'Expand sidebar' })
    await fireEvent.click(expand)
    expect(aside.getAttribute('data-collapsed')).toBe('false')
    expect(localStorage.getItem('app-sandbox.sidebar-collapsed')).toBe('0')
  })

  it('opens mobile drawer and closes on Escape', async () => {
    stubMatchMedia(true)
    renderLayout()

    const open = screen.getByRole('button', { name: 'Open menu' })
    await fireEvent.click(open)

    const aside = screen.getByTestId('sidebar')
    expect(aside.getAttribute('data-mobile-open')).toBe('true')

    await fireEvent.keyDown(window, { key: 'Escape' })
    expect(aside.getAttribute('data-mobile-open')).toBe('false')
  })
})
