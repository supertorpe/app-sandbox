import { beforeEach, describe, expect, it } from 'vitest'
import { enDict } from './en'
import { esDict } from './es'
import { setLocale, t } from './index'

const NAMESPACES = [
  'nav',
  'topbar',
  'settings',
  'launcher',
  'explorer',
  'sessions',
  'session',
  'doctor',
  'images',
  'toast',
  'runStatus',
]

describe('dictionaries', () => {
  beforeEach(() => {
    localStorage.clear()
    setLocale('en')
  })

  it('uses flat keys under the known namespaces', () => {
    const keys = Object.keys(enDict)
    expect(keys.length).toBeGreaterThan(0)
    const bad = keys.filter(
      (key) => !/^[^.]+\.[^.]+$/.test(key) || !NAMESPACES.includes(key.split('.')[0]!),
    )
    expect(bad).toEqual([])
  })

  it('has the same key set in both languages', () => {
    const enKeys = new Set(Object.keys(enDict))
    const esKeys = new Set(Object.keys(esDict))
    expect([...enKeys].filter((key) => !esKeys.has(key))).toEqual([])
    expect([...esKeys].filter((key) => !enKeys.has(key))).toEqual([])
  })

  it('has a non-empty string for every key in both languages', () => {
    for (const [name, dict] of [['en', enDict], ['es', esDict]] as const) {
      const bad = Object.entries(dict)
        .filter(([, value]) => typeof value !== 'string' || value.length === 0)
        .map(([key]) => key)
      expect(bad, `${name} has empty values`).toEqual([])
    }
  })

  it('translates the sidebar nav entries to Spanish', () => {
    expect(enDict['nav.launcher']).toBe('Launcher')
    expect(esDict['nav.launcher']).toBe('Lanzador')
    expect(enDict['nav.sessions']).toBe('Sessions')
    expect(esDict['nav.sessions']).toBe('Sesiones')
    expect(enDict['nav.doctor']).toBe('Doctor')
    expect(esDict['nav.doctor']).toBe('Diagnóstico')
  })

  it('translates nav.loading through t() in both locales', () => {
    setLocale('en')
    expect(t('nav.loading')).toBe('Loading…')
    setLocale('es')
    expect(t('nav.loading')).toBe('Cargando…')
  })

  it('substitutes template params through t()', () => {
    expect(t('session.title', { name: 'sbx-42' })).toBe('Session sbx-42')
    setLocale('es')
    expect(t('session.title', { name: 'sbx-42' })).toBe('Sesión sbx-42')
  })

  it('keeps the loading placeholders distinct per page in both languages', () => {
    for (const dict of [enDict, esDict]) {
      const placeholders = [
        dict['launcher.loading'],
        dict['sessions.loading'],
        dict['session.loading'],
        dict['doctor.loading'],
      ]
      expect(new Set(placeholders).size).toBe(placeholders.length)
      expect(placeholders.every((value) => typeof value === 'string' && value.length > 0)).toBe(true)
    }
  })
})
