import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import Images from './Images'
import { setLocale, t } from '../i18n/index'

interface RecordedCall {
  method: string
  url: string
  body: unknown
}

interface ImageProfile {
  name: string
  built: boolean
  tag: string
}

interface ApiMock {
  images: ImageProfile[]
  dockerfiles: Map<string, string>
  defaultDockerfile: string
  calls: RecordedCall[]
  buildResponse: { ok: true; tag: string; output: string } | { error: string; code: string }
  buildStatus: number
}

function respond(status: number, body: unknown): Response {
  return {
    status,
    statusText: status >= 200 && status < 300 ? 'OK' : 'Error',
    ok: status >= 200 && status < 300,
    text: async () => JSON.stringify(body),
    json: async () => body,
  } as Response
}

function installApiMock(): ApiMock {
  const api: ApiMock = {
    images: [{ name: 'my-img', built: true, tag: 'app-sandbox-image-my-img:latest' }],
    dockerfiles: new Map([['my-img', 'FROM debian:12\nRUN echo hi']]),
    defaultDockerfile: 'FROM ubuntu:24.04\nRUN apt-get update',
    calls: [],
    buildResponse: { ok: true, tag: 'app-sandbox-image-my-img:latest', output: 'built ok' },
    buildStatus: 200,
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
      if (method === 'GET' && url === '/api/images/default-dockerfile') {
        return respond(200, { dockerfile: api.defaultDockerfile })
      }
      const match = /^\/api\/images\/([^/]+)(?:\/(build))?$/.exec(url)
      if (match) {
        const name = decodeURIComponent(match[1]!)
        const action = match[2]
        if (action === 'build' && method === 'POST') {
          return respond(api.buildStatus, api.buildResponse)
        }
        if (method === 'GET') {
          const df = api.dockerfiles.get(name)
          if (df === undefined) return respond(404, { error: 'not found', code: 'image_not_found' })
          const meta = api.images.find((i) => i.name === name)
          return respond(200, { name, dockerfile: df, tag: meta?.tag ?? '', built: meta?.built ?? false })
        }
        if (method === 'PUT') {
          const dockerfile = (body as { dockerfile?: string })?.dockerfile ?? ''
          api.dockerfiles.set(name, dockerfile)
          if (!api.images.some((i) => i.name === name)) {
            api.images.push({ name, built: false, tag: `app-sandbox-image-${name}:latest` })
          }
          return respond(200, { ok: true })
        }
        if (method === 'DELETE') {
          api.images = api.images.filter((i) => i.name !== name)
          api.dockerfiles.delete(name)
          return respond(200, { ok: true })
        }
      }
      return respond(404, { error: 'no route', code: 'not_found' })
    }),
  )
  return api
}

beforeEach(() => {
  localStorage.clear()
  setLocale('en')
})

afterEach(() => {
  vi.unstubAllGlobals()
})

describe('Images page', () => {
  it('renders list of images', async () => {
    installApiMock()
    render(() => <Images />)

    expect(await screen.findByText('my-img')).toBeTruthy()
  })

  it('loads default dockerfile for a new profile', async () => {
    const api = installApiMock()
    render(() => <Images />)

    // wait for list to load
    await screen.findByText('my-img')

    const nameInput = screen.getByLabelText(t('images.name')) as HTMLInputElement
    fireEvent.input(nameInput, { target: { value: 'newimg' } })

    const newBtn = screen.getByRole('button', { name: t('images.new') })
    fireEvent.click(newBtn)

    await waitFor(() => {
      const editor = screen.getByLabelText(t('images.dockerfile')) as HTMLTextAreaElement
      expect(editor.value).toContain('FROM ubuntu:24.04')
    })

    expect(api.calls.some((c) => c.method === 'GET' && c.url === '/api/images/default-dockerfile')).toBe(true)
  })

  it('save, build, and delete call API', async () => {
    const api = installApiMock()
    render(() => <Images />)

    // select existing
    const item = await screen.findByText('my-img')
    fireEvent.click(item)

    await waitFor(() => {
      const editor = screen.getByLabelText(t('images.dockerfile')) as HTMLTextAreaElement
      expect(editor.value).toContain('FROM debian:12')
    })

    // edit then save
    const editor = screen.getByLabelText(t('images.dockerfile')) as HTMLTextAreaElement
    fireEvent.input(editor, { target: { value: 'FROM debian:12\nRUN echo changed' } })

    const saveBtn = screen.getByRole('button', { name: t('images.save') })
    fireEvent.click(saveBtn)

    await waitFor(() => {
      expect(api.calls.some((c) => c.method === 'PUT' && c.url === '/api/images/my-img')).toBe(true)
    })
    const put = api.calls.find((c) => c.method === 'PUT' && c.url === '/api/images/my-img')
    expect(put?.body).toMatchObject({ dockerfile: 'FROM debian:12\nRUN echo changed' })

    // build (after save, no unsaved changes)
    const buildBtn = screen.getByRole('button', { name: t('images.build') })
    await waitFor(() => expect((buildBtn as HTMLButtonElement).disabled).toBe(false))
    fireEvent.click(buildBtn)

    await waitFor(() => {
      expect(api.calls.some((c) => c.method === 'POST' && c.url === '/api/images/my-img/build')).toBe(true)
    })
    await waitFor(() => {
      expect(screen.getByText(/built ok/)).toBeTruthy()
    })

    // delete - confirm dialog appears
    const deleteBtn = screen.getByRole('button', { name: t('images.delete') })
    fireEvent.click(deleteBtn)

    // confirm (dialog renders a second Delete button)
    await screen.findByRole('dialog')
    const allDelete = screen.getAllByRole('button', { name: t('images.delete') })
    fireEvent.click(allDelete[allDelete.length - 1]!)

    await waitFor(() => {
      expect(api.calls.some((c) => c.method === 'DELETE' && c.url === '/api/images/my-img')).toBe(true)
    })
  })

  it('blocks build while editor has unsaved changes', async () => {
    const api = installApiMock()
    render(() => <Images />)

    const item = await screen.findByText('my-img')
    fireEvent.click(item)

    await waitFor(() => {
      const editor = screen.getByLabelText(t('images.dockerfile')) as HTMLTextAreaElement
      expect(editor.value).toContain('FROM debian:12')
    })

    const editor = screen.getByLabelText(t('images.dockerfile')) as HTMLTextAreaElement
    fireEvent.input(editor, { target: { value: 'FROM debian:12\nRUN echo dirty' } })

    const buildBtn = screen.getByRole('button', { name: t('images.build') }) as HTMLButtonElement
    expect(buildBtn.disabled).toBe(true)
    expect(screen.getAllByText(t('images.unsavedBuildBlocked')).length).toBeGreaterThan(0)
    expect(api.calls.some((c) => c.method === 'POST' && c.url.endsWith('/build'))).toBe(false)

    const saveBtn = screen.getByRole('button', { name: t('images.save') })
    fireEvent.click(saveBtn)

    await waitFor(() => {
      expect((screen.getByRole('button', { name: t('images.build') }) as HTMLButtonElement).disabled).toBe(false)
    })
  })
})
