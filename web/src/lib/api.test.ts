import { beforeEach, describe, expect, it, vi } from 'vitest'
import { apiDelete, apiGet, apiPost, apiPut, ApiError } from './api'

function mockResponse(status: number, body: unknown): Response {
  return {
    status,
    ok: status >= 200 && status < 300,
    json: () => Promise.resolve(body),
    text: () => Promise.resolve(typeof body === 'string' ? body : JSON.stringify(body)),
  } as Response
}

beforeEach(() => {
  vi.restoreAllMocks()
})

describe('api client', () => {
  it('returns the parsed JSON body for a 2xx response', async () => {
    const fetchMock = vi.fn().mockResolvedValue(mockResponse(200, { version: '1.2.3' }))
    vi.stubGlobal('fetch', fetchMock)

    const result = await apiGet<{ version: string }>('/api/status')

    expect(result).toEqual({ version: '1.2.3' })
    const [url, init] = fetchMock.mock.calls[0]
    expect(url).toBe('/api/status')
    expect(init.method ?? 'GET').toBe('GET')
    expect((init.headers as Record<string, string>)['Content-Type']).toBe('application/json')
  })

  it('throws ApiError with status, code and message from the error envelope', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn().mockResolvedValue(
        mockResponse(403, {
          error: 'origin does not match request host',
          code: 'origin_mismatch',
        }),
      ),
    )

    const error = await apiGet('/api/status').catch((reason: unknown) => reason)

    expect(error).toBeInstanceOf(ApiError)
    expect(error).toMatchObject({
      status: 403,
      code: 'origin_mismatch',
      message: 'origin does not match request host',
    })
  })

  it('falls back to the response text when the body carries no envelope', async () => {
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(mockResponse(404, 'not found')))

    const error = await apiDelete('/api/configs/ghost').catch((reason: unknown) => reason)

    expect(error).toBeInstanceOf(ApiError)
    expect(error).toMatchObject({ status: 404, code: '', message: 'not found' })
  })

  it('posts a JSON body and resolves the payload', async () => {
    const fetchMock = vi.fn().mockResolvedValue(mockResponse(202, { id: 'run-1' }))
    vi.stubGlobal('fetch', fetchMock)

    const result = await apiPost<{ id: string }>('/api/runs', { app: '/bin/true' })

    expect(result).toEqual({ id: 'run-1' })
    const [, init] = fetchMock.mock.calls[0]
    expect(init.method).toBe('POST')
    expect(init.body).toBe('{"app":"/bin/true"}')
  })

  it('puts a JSON body', async () => {
    const fetchMock = vi.fn().mockResolvedValue(mockResponse(200, { name: 'gaming' }))
    vi.stubGlobal('fetch', fetchMock)

    await apiPut('/api/configs/gaming', { name: 'gaming' })

    const [url, init] = fetchMock.mock.calls[0]
    expect(url).toBe('/api/configs/gaming')
    expect(init.method).toBe('PUT')
    expect(init.body).toBe('{"name":"gaming"}')
  })

  it('deletes with query params and no body', async () => {
    const fetchMock = vi.fn().mockResolvedValue(mockResponse(200, { deleted: true }))
    vi.stubGlobal('fetch', fetchMock)

    await apiDelete('/api/configs/gaming', { reveal: 1 })

    const [url, init] = fetchMock.mock.calls[0]
    expect(url).toBe('/api/configs/gaming?reveal=1')
    expect(init.method).toBe('DELETE')
    expect(init.body).toBeUndefined()
  })

  it('serializes query params and skips undefined values', async () => {
    const fetchMock = vi.fn().mockResolvedValue(mockResponse(200, []))
    vi.stubGlobal('fetch', fetchMock)

    await apiGet('/api/runs', { id: 'run 1', missing: undefined })

    const [url] = fetchMock.mock.calls[0]
    expect(url).toBe('/api/runs?id=run+1')
  })

  it('treats a bodyless 204 as a successful empty write', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn().mockResolvedValue({
        status: 204,
        ok: true,
        json: () => Promise.reject(new SyntaxError('Unexpected end of JSON input')),
        text: () => Promise.resolve(''),
      } as Response),
    )

    await expect(apiDelete('/api/configs/gaming')).resolves.toBeUndefined()
  })

  it('rejects a non-empty non-JSON 2xx body instead of reporting success', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn().mockResolvedValue({
        status: 200,
        ok: true,
        json: () => Promise.reject(new SyntaxError('Unexpected token')),
        text: () => Promise.resolve('<html>server error</html>'),
      } as Response),
    )

    await expect(apiGet('/api/status')).rejects.toThrow()
  })

  it('propagates a network failure as-is', async () => {
    vi.stubGlobal('fetch', vi.fn().mockRejectedValue(new TypeError('fetch failed')))

    await expect(apiGet('/api/status')).rejects.toBeInstanceOf(TypeError)
  })
})
