import { createSignal } from 'solid-js'
import { loadJson, saveJson } from '../lib/storage'
import { enDict } from './en'
import { esDict } from './es'

export const SETTINGS_KEY = 'sandbox.settings'

export const locales = ['en', 'es'] as const
export type Locale = (typeof locales)[number]
export const languagePreferences = ['auto', ...locales] as const
export type LanguagePreference = (typeof languagePreferences)[number]

const dictionaries: Record<Locale, Record<string, string>> = { en: enDict, es: esDict }

function normalizeLocale(value: unknown): Locale | null {
  return value === 'en' || value === 'es' ? value : null
}

function normalizePreference(value: unknown): LanguagePreference {
  return value === 'auto' || normalizeLocale(value) ? (value as LanguagePreference) : 'auto'
}

function parseStoredPreference(raw: unknown): LanguagePreference {
  if (typeof raw === 'string') return normalizePreference(raw)
  if (raw !== null && typeof raw === 'object' && !Array.isArray(raw)) {
    return normalizePreference((raw as { language?: unknown }).language)
  }
  return 'auto'
}

/** Resolve a concrete display locale from the browser's language preferences. */
function detectLocale(): Locale {
  if (typeof navigator === 'undefined') return 'en'
  const candidates = [...(Array.isArray(navigator.languages) ? navigator.languages : []), navigator.language]
  for (const candidate of candidates) {
    const tag = candidate?.toLowerCase() ?? ''
    if (tag.startsWith('es')) return 'es'
    if (tag.startsWith('en')) return 'en'
  }
  return 'en'
}

function resolveLocale(preference: LanguagePreference): Locale {
  return preference === 'auto' ? detectLocale() : preference
}

function readStoredPreference(): LanguagePreference {
  return loadJson<LanguagePreference>(SETTINGS_KEY, parseStoredPreference) ?? 'auto'
}

function persistPreference(preference: LanguagePreference): void {
  const previous = loadJson<Record<string, unknown>>(SETTINGS_KEY, (raw) =>
    raw !== null && typeof raw === 'object' && !Array.isArray(raw)
      ? (raw as Record<string, unknown>)
      : null,
  )
  saveJson(SETTINGS_KEY, { ...(previous ?? {}), language: preference })
}

export function applyDocumentLocale(): void {
  if (typeof document !== 'undefined') {
    document.documentElement.lang = resolveLocale(readStoredPreference())
  }
}

const [preferenceSignal, setPreferenceSignal] = createSignal<LanguagePreference>(readStoredPreference())
const [localeSignal, setLocaleSignal] = createSignal<Locale>(resolveLocale(preferenceSignal()))

export const locale = localeSignal

export function languagePreference(): LanguagePreference {
  return preferenceSignal()
}

function applyLocale(next: Locale): void {
  setLocaleSignal(next)
  if (typeof document !== 'undefined') document.documentElement.lang = next
}

export function setLanguagePreference(next: LanguagePreference): void {
  const normalized = normalizePreference(next)
  setPreferenceSignal(normalized)
  applyLocale(resolveLocale(normalized))
  persistPreference(normalized)
}

export function setLocale(next: Locale): void {
  setLanguagePreference(normalizeLocale(next) ?? 'en')
}

function activeDict(): Record<string, string> {
  return { ...enDict, ...dictionaries[localeSignal()] }
}

/**
 * Translate `key` in the active locale, falling back to English for any key
 * the active dictionary misses. Reads the locale signal, so call sites inside
 * reactive scopes re-render on a locale change. `{{ param }}` placeholders are
 * substituted from `params`.
 */
export function t(key: string, params?: Record<string, string | number>): string {
  const raw = activeDict()[key] ?? key
  if (!params) return raw
  return raw.replace(/\{\{\s*(\w+)\s*\}\}/g, (placeholder, name: string) =>
    Object.prototype.hasOwnProperty.call(params, name) ? String(params[name]) : placeholder,
  )
}
