import { createSignal } from 'solid-js'
import { safeGet, safeSet } from './storage'

export const THEME_KEY = 'sandbox.theme'

export type Theme = 'light' | 'dark'

function readTheme(): Theme {
  return safeGet(THEME_KEY) === 'dark' ? 'dark' : 'light'
}

function applyTheme(theme: Theme): void {
  // frutjam themes are the only driver: the attribute always carries the
  // canonical theme name (snowberry is also the no-attribute default, but
  // explicit beats implicit for tests and debugging).
  document.documentElement.setAttribute(
    'data-theme',
    theme === 'dark' ? 'darkberry' : 'snowberry',
  )
}

const [dark, setDark] = createSignal(readTheme() === 'dark')

export function isDark(): boolean {
  return dark()
}

export function toggleTheme(): void {
  const next: Theme = dark() ? 'light' : 'dark'
  setDark(next === 'dark')
  applyTheme(next)
  safeSet(THEME_KEY, next)
}

export function initTheme(): void {
  const theme = readTheme()
  setDark(theme === 'dark')
  applyTheme(theme)
}
