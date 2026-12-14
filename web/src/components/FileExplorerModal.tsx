import type { JSX } from 'solid-js'
import { For, Show, createEffect, createSignal, onCleanup } from 'solid-js'
import { listFs } from '../lib/api'
import type { FsEntry } from '../lib/api'
import { t } from '../i18n/index'
import { CircleCheck, File, Folder, FolderOpen, Search, X } from './icons'

export type ExplorerMode = 'file' | 'dir' | 'multi'

interface Props {
  open: boolean
  mode: ExplorerMode
  initialPath?: string
  title: string
  onSelect: (value: string | string[]) => void
  onClose: () => void
}

function formatSize(size: number): string {
  if (size < 1024) return `${size} B`
  if (size < 1024 * 1024) return `${(size / 1024).toFixed(1)} KB`
  if (size < 1024 * 1024 * 1024) return `${(size / (1024 * 1024)).toFixed(1)} MB`
  return `${(size / (1024 * 1024 * 1024)).toFixed(1)} GB`
}

function formatMtime(mtime?: string): string {
  if (!mtime) return ''
  const date = new Date(mtime)
  if (Number.isNaN(date.getTime())) return ''
  return date.toLocaleString()
}

function breadcrumbs(path: string): { label: string; path: string }[] {
  const parts = path.split('/').filter((p) => p !== '')
  const crumbs: { label: string; path: string }[] = []
  let acc = ''
  // Root
  crumbs.push({ label: '/', path: '/' })
  for (const part of parts) {
    acc += `/${part}`
    crumbs.push({ label: part, path: acc })
  }
  return crumbs
}

export default function FileExplorerModal(props: Props): JSX.Element {
  const [currentPath, setCurrentPath] = createSignal('')
  const [parentPath, setParentPath] = createSignal<string | null>(null)
  const [entries, setEntries] = createSignal<FsEntry[]>([])
  const [loading, setLoading] = createSignal(false)
  const [error, setError] = createSignal<string | null>(null)
  const [filter, setFilter] = createSignal('')
  const [selected, setSelected] = createSignal<Set<string>>(new Set())

  let requestSeq = 0

  async function load(path?: string): Promise<void> {
    const seq = ++requestSeq
    setLoading(true)
    setError(null)
    try {
      const res = await listFs(path)
      if (seq !== requestSeq) return
      setCurrentPath(res.path)
      setParentPath(res.parent)
      setEntries(res.entries ?? [])
    } catch (err) {
      if (seq !== requestSeq) return
      const message = err instanceof Error ? err.message : String(err)
      setError(message)
      setEntries([])
    } finally {
      if (seq === requestSeq) setLoading(false)
    }
  }

  createEffect(() => {
    if (props.open) {
      setFilter('')
      setSelected(new Set<string>())
      void load(props.initialPath)
    }
  })

  function onKeyDown(event: KeyboardEvent): void {
    if (!props.open) return
    if (event.key === 'Escape') {
      event.preventDefault()
      props.onClose()
    }
  }

  if (typeof window !== 'undefined') {
    window.addEventListener('keydown', onKeyDown)
    onCleanup(() => window.removeEventListener('keydown', onKeyDown))
  }

  const filteredEntries = () => {
    const q = filter().trim().toLowerCase()
    if (q === '') return entries()
    return entries().filter((entry) => entry.name.toLowerCase().includes(q))
  }

  function navigate(path: string): void {
    setFilter('')
    void load(path)
  }

  function toggleSelected(path: string): void {
    setSelected((prev) => {
      const next = new Set(prev)
      if (next.has(path)) next.delete(path)
      else next.add(path)
      return next
    })
  }

  function onEntryClick(entry: FsEntry): void {
    if (entry.kind === 'dir') {
      navigate(entry.path)
      return
    }
    // file
    if (props.mode === 'file') {
      props.onSelect(entry.path)
    } else if (props.mode === 'multi') {
      toggleSelected(entry.path)
    }
    // dir mode: clicking a file does nothing (only dirs navigable; selection is folder)
  }

  function confirmMulti(): void {
    props.onSelect(Array.from(selected()))
  }

  function selectCurrentFolder(): void {
    props.onSelect(currentPath())
  }

  const selectedCount = () => selected().size

  return (
    <Show when={props.open}>
      <div class="fixed inset-0 z-50 flex items-center justify-center p-4" data-testid="file-explorer-modal">
        <button
          type="button"
          class="absolute inset-0 bg-neutral-950/45 backdrop-blur-[2px]"
          aria-label={t('explorer.cancel')}
          data-testid="explorer-backdrop"
          onClick={() => props.onClose()}
          tabindex={-1}
        />
        <div
          role="dialog"
          aria-modal="true"
          aria-label={props.title}
          class="relative z-10 flex max-h-[85vh] w-full max-w-3xl flex-col rounded-xl border border-[#ebebec] bg-white shadow-2xl dark:border-neutral-800 dark:bg-neutral-900"
        >
          <div class="flex items-center justify-between gap-3 border-b border-[#ebebec] px-5 py-4 dark:border-neutral-800">
            <h2 class="text-base font-semibold text-[#000000] dark:text-neutral-100">{props.title}</h2>
            <button type="button" class="btn btn-framed gap-2" onClick={() => props.onClose()}>
              <X class="size-4 shrink-0" aria-hidden="true" />
              {t('explorer.cancel')}
            </button>
          </div>

          <div class="border-b border-[#ebebec] px-4 py-3 dark:border-neutral-800">
            <div class="flex flex-wrap items-center gap-2">
              <span class="text-xs font-medium text-[#64666a] dark:text-neutral-400">{t('explorer.currentPath')}:</span>
              <nav aria-label={t('explorer.currentPath')} class="flex flex-wrap items-center gap-1 text-sm">
                <For each={breadcrumbs(currentPath() || '/')}>
                  {(crumb, index) => (
                    <>
                      <Show when={index() > 0}>
                        <span class="text-neutral-400">/</span>
                      </Show>
                      <button
                        type="button"
                        class="rounded px-1 py-0.5 text-sky-700 hover:bg-sky-50 dark:text-sky-300 dark:hover:bg-sky-950/40"
                        onClick={() => navigate(crumb.path)}
                      >
                        {crumb.label}
                      </button>
                    </>
                  )}
                </For>
              </nav>
            </div>
            <div class="mt-2 flex flex-wrap items-center gap-2">
              <button
                type="button"
                class="btn"
                disabled={parentPath() === null}
                onClick={() => {
                  const p = parentPath()
                  if (p) navigate(p)
                }}
              >
                {t('explorer.up')}
              </button>
              <label class="relative flex min-w-0 flex-1 items-center">
                <span class="sr-only">{t('explorer.filter')}</span>
                <Search class="pointer-events-none absolute left-3 size-4 text-neutral-400" aria-hidden="true" />
                <input
                  type="text"
                  class="input w-full !pl-10"
                  placeholder={t('explorer.filterPlaceholder')}
                  value={filter()}
                  onInput={(e) => setFilter(e.currentTarget.value)}
                />
              </label>
            </div>
          </div>

          <div class="min-h-0 flex-1 overflow-auto px-4 py-2">
            <Show when={loading()}>
              <p class="py-6 text-sm text-[#64666a] dark:text-neutral-400">{t('nav.loading')}</p>
            </Show>

            <Show when={error()}>
              {(msg) => (
                <div role="alert" class="my-2 rounded-md border border-rose-300 bg-rose-50 p-3 text-sm text-rose-700 dark:border-rose-800 dark:bg-rose-950/40 dark:text-rose-300">
                  <p class="font-medium">{t('explorer.error')}</p>
                  <p class="mt-1 break-words">{msg()}</p>
                </div>
              )}
            </Show>

            <Show when={!loading() && !error() && filteredEntries().length === 0}>
              <p class="py-6 text-sm text-[#64666a] dark:text-neutral-400">
                {entries().length === 0 ? t('explorer.empty') : t('explorer.noMatches')}
              </p>
            </Show>

            <Show when={!loading() && !error() && filteredEntries().length > 0}>
              <table class="w-full text-left text-sm">
                <thead class="sticky top-0 bg-white text-xs text-[#64666a] dark:bg-neutral-900 dark:text-neutral-400">
                  <tr>
                    <Show when={props.mode === 'multi'}>
                      <th class="w-10 px-2 py-2"></th>
                    </Show>
                    <th class="px-2 py-2 font-medium">{t('explorer.name')}</th>
                    <th class="hidden px-2 py-2 font-medium sm:table-cell">{t('explorer.size')}</th>
                    <th class="hidden px-2 py-2 font-medium md:table-cell">{t('explorer.modified')}</th>
                  </tr>
                </thead>
                <tbody>
                  <For each={filteredEntries()}>
                    {(entry) => {
                      const isSelected = () => selected().has(entry.path)
                      return (
                        <tr class="border-t border-neutral-100 hover:bg-neutral-50 dark:border-neutral-800 dark:hover:bg-neutral-800/60">
                          <Show when={props.mode === 'multi'}>
                            <td class="px-2 py-1.5">
                              <input
                                type="checkbox"
                                class="toggle toggle-sm"
                                aria-label={entry.name}
                                checked={isSelected()}
                                onChange={() => toggleSelected(entry.path)}
                              />
                            </td>
                          </Show>
                          <td class="px-2 py-1.5">
                            <button
                              type="button"
                              class="flex w-full items-center gap-2 rounded px-1 py-0.5 text-left hover:bg-sky-50 dark:hover:bg-sky-950/40"
                              onClick={() => onEntryClick(entry)}
                              aria-label={entry.name}
                            >
                              <span class="w-5 shrink-0 text-[#64666a] dark:text-neutral-400" aria-hidden="true">
                                {entry.kind === 'dir' ? <Folder class="size-4" /> : <File class="size-4" />}
                              </span>
                              <span class={`truncate ${entry.kind === 'dir' ? 'font-medium text-[#000000] dark:text-neutral-100' : 'text-neutral-800 dark:text-neutral-200'}`}>
                                {entry.name}
                              </span>
                            </button>
                          </td>
                          <td class="hidden px-2 py-1.5 text-[#64666a] dark:text-neutral-400 sm:table-cell">
                            {entry.kind === 'file' ? formatSize(entry.size) : '—'}
                          </td>
                          <td class="hidden px-2 py-1.5 text-[#64666a] dark:text-neutral-400 md:table-cell">
                            {formatMtime(entry.mtime)}
                          </td>
                        </tr>
                      )
                    }}
                  </For>
                </tbody>
              </table>
            </Show>
          </div>

          <div class="flex flex-wrap items-center justify-between gap-3 border-t border-[#ebebec] px-4 py-3 dark:border-neutral-800">
            <div class="text-sm text-[#3d4045] dark:text-neutral-400">
              <Show when={props.mode === 'multi'}>
                <span>{t('explorer.selectedCount', { count: String(selectedCount()) })}</span>
              </Show>
              <Show when={props.mode === 'file'}>
                <span class="text-xs">{t('explorer.filterPlaceholder')}</span>
              </Show>
            </div>
            <div class="flex flex-wrap gap-2">
              <Show when={props.mode === 'dir'}>
                <button
                  type="button"
                  class="btn btn-primary btn-primary-hover-outline gap-2"
                  disabled={loading() || error() !== null || currentPath() === ''}
                  onClick={selectCurrentFolder}
                >
                  <FolderOpen class="size-4 shrink-0" aria-hidden="true" />
                  {t('explorer.selectFolder')}
                </button>
              </Show>
              <Show when={props.mode === 'multi'}>
                <button
                  type="button"
                  class="btn btn-primary btn-primary-hover-outline gap-2"
                  disabled={selectedCount() === 0}
                  onClick={confirmMulti}
                >
                  <CircleCheck class="size-4 shrink-0" aria-hidden="true" />
                  {t('explorer.confirm')}
                </button>
              </Show>
            </div>
          </div>
        </div>
      </div>
    </Show>
  )
}
