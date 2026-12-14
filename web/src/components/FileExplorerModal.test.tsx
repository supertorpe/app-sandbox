import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen } from '@solidjs/testing-library'
import FileExplorerModal from './FileExplorerModal'
import { setLocale } from '../i18n/index'

const listFs = vi.fn()

vi.mock('../lib/api', () => ({
  listFs: (...args: unknown[]) => listFs(...args),
}))

const dirEntries = [
  { name: 'docs', path: '/home/user/docs', kind: 'dir', size: 0, mtime: '2026-01-01T00:00:00Z' },
  { name: 'notes.txt', path: '/home/user/notes.txt', kind: 'file', size: 42, mtime: '2026-01-02T00:00:00Z' },
]

beforeEach(() => {
  setLocale('en')
  listFs.mockReset()
})

afterEach(() => {
  vi.restoreAllMocks()
})

describe('FileExplorerModal', () => {
  it('lists entries and selects a file', async () => {
    listFs.mockResolvedValue({ path: '/home/user', parent: '/home', entries: dirEntries })
    const onSelect = vi.fn()
    const onClose = vi.fn()
    render(() => (
      <FileExplorerModal
        open={true}
        mode="file"
        title="Select file"
        initialPath="/home/user"
        onSelect={onSelect}
        onClose={onClose}
      />
    ))

    expect(await screen.findByText('notes.txt')).toBeTruthy()
    expect(screen.getByText('docs')).toBeTruthy()
    expect(listFs).toHaveBeenCalledWith('/home/user')

    fireEvent.click(screen.getByRole('button', { name: 'notes.txt' }))
    expect(onSelect).toHaveBeenCalledWith('/home/user/notes.txt')
  })

  it('selects current directory in dir mode', async () => {
    listFs.mockResolvedValue({ path: '/home/user', parent: '/home', entries: dirEntries })
    const onSelect = vi.fn()
    render(() => (
      <FileExplorerModal
        open={true}
        mode="dir"
        title="Select folder"
        initialPath="/home/user"
        onSelect={onSelect}
        onClose={() => {}}
      />
    ))

    await screen.findByText('docs')
    fireEvent.click(screen.getByRole('button', { name: 'Select this folder' }))
    expect(onSelect).toHaveBeenCalledWith('/home/user')
  })

  it('navigates into directories', async () => {
    listFs
      .mockResolvedValueOnce({ path: '/home/user', parent: '/home', entries: dirEntries })
      .mockResolvedValueOnce({
        path: '/home/user/docs',
        parent: '/home/user',
        entries: [{ name: 'readme.md', path: '/home/user/docs/readme.md', kind: 'file', size: 10 }],
      })
    const onSelect = vi.fn()
    render(() => (
      <FileExplorerModal
        open={true}
        mode="file"
        title="Select file"
        initialPath="/home/user"
        onSelect={onSelect}
        onClose={() => {}}
      />
    ))

    await screen.findByText('docs')
    fireEvent.click(screen.getByRole('button', { name: 'docs' }))

    expect(await screen.findByText('readme.md')).toBeTruthy()
    expect(listFs).toHaveBeenLastCalledWith('/home/user/docs')
  })

  it('shows inline error when listing fails', async () => {
    listFs.mockRejectedValue(new Error('permission denied'))
    render(() => (
      <FileExplorerModal open={true} mode="file" title="Select file" onSelect={() => {}} onClose={() => {}} />
    ))

    expect(await screen.findByRole('alert')).toBeTruthy()
    expect(screen.getByText(/permission denied/)).toBeTruthy()
  })

  it('confirms multiple selections in multi mode', async () => {
    listFs.mockResolvedValue({ path: '/home/user', parent: '/home', entries: dirEntries })
    const onSelect = vi.fn()
    render(() => (
      <FileExplorerModal
        open={true}
        mode="multi"
        title="Select inputs"
        initialPath="/home/user"
        onSelect={onSelect}
        onClose={() => {}}
      />
    ))

    await screen.findByText('docs')
    fireEvent.click(screen.getByRole('checkbox', { name: 'docs' }))
    fireEvent.click(screen.getByRole('checkbox', { name: 'notes.txt' }))
    fireEvent.click(screen.getByRole('button', { name: 'Confirm selection' }))

    expect(onSelect).toHaveBeenCalledWith(['/home/user/docs', '/home/user/notes.txt'])
  })
})
