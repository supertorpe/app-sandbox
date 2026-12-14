import { fromRunSpec, type LaunchForm, type RunSpecJson } from './launchForm'

const SECRET_FIELDS = new Set(['env_vars'])

function toBase64Url(bytes: Uint8Array): string {
  let bin = ''
  for (const b of bytes) bin += String.fromCharCode(b)
  return btoa(bin).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/g, '')
}

function fromBase64Url(s: string): Uint8Array {
  const base64 = s.replace(/-/g, '+').replace(/_/g, '/')
  const pad = base64.length % 4 === 0 ? '' : '='.repeat(4 - (base64.length % 4))
  const bin = atob(base64 + pad)
  const bytes = new Uint8Array(bin.length)
  for (let i = 0; i < bin.length; i++) bytes[i] = bin.charCodeAt(i)
  return bytes
}

/**
 * Encode a RunSpec-shaped payload into a `?prefill=` search string.
 * Secret-bearing fields (`env_vars`) are omitted before encoding so they can
 * never leak into a URL.
 */
export function encodePrefill(spec: Record<string, unknown>): string {
  const clean: Record<string, unknown> = {}
  for (const [k, v] of Object.entries(spec)) {
    if (!SECRET_FIELDS.has(k)) clean[k] = v
  }
  const json = JSON.stringify(clean)
  const bytes = new TextEncoder().encode(json)
  return `?prefill=${toBase64Url(bytes)}`
}

/**
 * Decode a `?prefill=` search string into a LaunchForm. Returns null when the
 * payload is missing or malformed. Secret-bearing fields are ignored even if
 * present. Falls back to `?app=` / `?args=` when no prefill payload exists.
 */
export function decodePrefill(search: string): LaunchForm | null {
  const params = new URLSearchParams(search.startsWith('?') ? search : `?${search}`)
  const payload = params.get('prefill')
  if (payload) {
    try {
      const bytes = fromBase64Url(payload)
      const json = new TextDecoder().decode(bytes)
      const obj = JSON.parse(json)
      if (obj === null || typeof obj !== 'object' || Array.isArray(obj)) return null
      // Ignore secret-bearing fields if present.
      const { env_vars: _envVars, ...safe } = obj as Record<string, unknown>
      return fromRunSpec(safe as Partial<RunSpecJson>)
    } catch {
      return null
    }
  }

  // Fallback: ?app=...&args=...
  const app = params.get('app')
  if (!app) return null
  const args = params.get('args')
  const spec: Partial<RunSpecJson> = { app_path: app }
  if (args) spec.app_args = [args]
  return fromRunSpec(spec)
}
