import { describe, expect, it } from 'vitest'
import { encodePrefill, decodePrefill } from './prefill'

describe('prefill', () => {
  it('round-trips a run spec payload (without secrets)', () => {
    const search = encodePrefill({ app_path: '/tmp/app', app_args: ['--a'], bind: '0.0.0.0', gpu: true, env_vars: ['SECRET=abc'] })
    const form = decodePrefill(search)
    expect(form?.appPath).toBe('/tmp/app')
    expect(form?.appArgs).toBe('--a')
    expect(form?.bind).toBe('0.0.0.0')
    expect(form?.gpu).toBe(true)
    expect(form?.envVars ?? '').toBe('') // secret-bearing field omitted
  })
  it('returns null for malformed payload', () => {
    expect(decodePrefill('?prefill=%%%')).toBeNull()
  })
})
