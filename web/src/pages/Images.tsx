import type { JSX } from 'solid-js'
import { For, Show, createSignal, onMount } from 'solid-js'
import ConfirmDialog from '../components/ConfirmDialog'
import {
  buildImage,
  deleteImage,
  getDefaultDockerfile,
  getImage,
  listImages,
  saveImage,
} from '../lib/api'
import type { ImageProfile } from '../lib/api'
import { showToast } from '../lib/toast'
import { t } from '../i18n/index'

function messageOf(error: unknown): string {
  return error instanceof Error ? error.message : String(error)
}

export default function Images(): JSX.Element {
  const [images, setImages] = createSignal<ImageProfile[]>([])
  const [selectedName, setSelectedName] = createSignal('')
  const [nameInput, setNameInput] = createSignal('')
  const [dockerfile, setDockerfile] = createSignal('')
  const [dirty, setDirty] = createSignal(false)
  const [buildOutput, setBuildOutput] = createSignal('')
  const [building, setBuilding] = createSignal(false)
  const [busy, setBusy] = createSignal(false)
  const [confirmDeleteOpen, setConfirmDeleteOpen] = createSignal(false)
  const hasSelection = () => selectedName().trim() !== ''

  async function refreshList(): Promise<void> {
    try {
      setImages(await listImages())
    } catch (error) {
      showToast({
        id: 'images-list',
        type: 'error',
        title: t('images.loadFailed'),
        description: messageOf(error),
      })
    }
  }

  async function selectImage(name: string): Promise<void> {
    if (dirty() && name !== selectedName() && !window.confirm(t('images.discardChangesConfirm'))) return
    try {
      const detail = await getImage(name)
      setSelectedName(detail.name)
      setNameInput(detail.name)
      setDockerfile(detail.dockerfile)
      setDirty(false)
      setBuildOutput('')
    } catch (error) {
      showToast({
        id: 'images-load',
        type: 'error',
        title: t('images.loadFailed'),
        description: messageOf(error),
      })
    }
  }

  function isExistingSelection(): boolean {
    const name = selectedName().trim()
    return name !== '' && images().some((img) => img.name === name)
  }

  async function onNew(): Promise<void> {
    if (hasSelection()) {
      if (dirty() && !window.confirm(t('images.discardChangesConfirm'))) return
      setSelectedName('')
      setNameInput('')
      setDockerfile('')
      setDirty(false)
      setBuildOutput('')
      return
    }
    const name = nameInput().trim()
    if (name === '') return
    try {
      const { dockerfile: df } = await getDefaultDockerfile()
      setSelectedName(name)
      setNameInput(name)
      setDockerfile(df)
      setDirty(true)
      setBuildOutput('')
      showToast({ id: 'images-default', type: 'info', title: t('images.defaultLoaded') })
    } catch (error) {
      showToast({
        id: 'images-default',
        type: 'error',
        title: t('images.loadFailed'),
        description: messageOf(error),
      })
    }
  }

  async function onSave(): Promise<void> {
    const name = selectedName().trim()
    if (name === '') return
    setBusy(true)
    try {
      await saveImage(name, dockerfile())
      setDirty(false)
      showToast({ id: 'images-save', type: 'success', title: t('images.saveSuccess', { name }) })
      await refreshList()
    } catch (error) {
      showToast({
        id: 'images-save',
        type: 'error',
        title: t('images.saveFailed'),
        description: messageOf(error),
      })
    } finally {
      setBusy(false)
    }
  }

  async function onBuild(): Promise<void> {
    const name = selectedName().trim()
    if (name === '' || dirty()) return
    setBuilding(true)
    setBuildOutput('')
    try {
      const result = await buildImage(name)
      setBuildOutput(result.output ?? '')
      showToast({ id: 'images-build', type: 'success', title: t('images.buildSuccess', { name }) })
      await refreshList()
    } catch (error) {
      const msg = messageOf(error)
      setBuildOutput(msg)
      showToast({
        id: 'images-build',
        type: 'error',
        title: t('images.buildFailed'),
        description: msg,
      })
    } finally {
      setBuilding(false)
    }
  }

  async function onDelete(): Promise<void> {
    const name = selectedName().trim()
    if (name === '') return
    setBusy(true)
    try {
      await deleteImage(name)
      showToast({ id: 'images-delete', type: 'success', title: t('images.deleteSuccess', { name }) })
      setSelectedName('')
      setNameInput('')
      setDockerfile('')
      setDirty(false)
      setBuildOutput('')
      await refreshList()
    } catch (error) {
      showToast({
        id: 'images-delete',
        type: 'error',
        title: t('images.deleteFailed'),
        description: messageOf(error),
      })
    } finally {
      setBusy(false)
    }
  }

  onMount(() => {
    void refreshList()
  })

  return (
    <section data-testid="page-images" class="flex flex-col gap-5">
      <div>
        <p class="text-xs font-semibold uppercase tracking-[0.18em] text-sky-700 dark:text-sky-400">app-sandbox</p>
        <h1 class="mt-1 text-2xl font-semibold tracking-tight text-neutral-950 dark:text-neutral-50">{t('nav.images')}</h1>
        <p class="mt-1 max-w-2xl text-sm text-[#3d4045] dark:text-neutral-400">{t('images.subtitle')}</p>
      </div>

      <div class="grid gap-4 lg:grid-cols-[18rem_minmax(0,1fr)]">
        <div class="rounded-xl border border-[#ebebec]/80 bg-white/90 p-4 shadow-sm dark:border-neutral-800/80 dark:bg-neutral-900/70">
          <h2 class="text-sm font-semibold text-[#000000] dark:text-neutral-100">{t('images.list')}</h2>
          <div class="mt-3">
            <Show
              when={images().length > 0}
              fallback={<p class="text-sm text-[#64666a] dark:text-neutral-400">{t('images.empty')}</p>}
            >
              <ul class="space-y-1">
                <For each={images()}>
                  {(img) => (
                    <li>
                      <button
                        type="button"
                        class={`flex w-full items-center justify-between rounded-lg px-3 py-2 text-left text-sm transition-colors ${
                          selectedName() === img.name
                            ? 'bg-sky-600/10 text-sky-800 dark:bg-sky-400/10 dark:text-sky-200'
                            : 'text-[#3d4045] hover:bg-neutral-100 dark:text-neutral-300 dark:hover:bg-neutral-800'
                        }`}
                        onClick={() => void selectImage(img.name)}
                      >
                        <span class="truncate font-medium">{img.name}</span>
                        <span class={`ml-2 shrink-0 text-xs ${img.built ? 'text-emerald-600 dark:text-emerald-400' : 'text-neutral-400'}`}>
                          {img.built ? t('images.built') : t('images.notBuilt')}
                        </span>
                      </button>
                    </li>
                  )}
                </For>
              </ul>
            </Show>
          </div>
        </div>

        <div class="rounded-xl border border-[#ebebec]/80 bg-white/90 p-5 shadow-sm dark:border-neutral-800/80 dark:bg-neutral-900/70">
          <div class="grid gap-4">
            <div class="flex flex-wrap items-end gap-3">
              <div class="min-w-[14rem] flex-1">
                <label for="image-name" class="block text-sm font-medium text-[#3d4045] dark:text-neutral-300">
                  {t('images.name')}
                </label>
                <input
                  id="image-name"
                  type="text"
                  class="input mt-1 w-full"
                  value={nameInput()}
                  placeholder={t('images.namePlaceholder')}
                  disabled={isExistingSelection()}
                  onInput={(e) => setNameInput(e.currentTarget.value)}
                />
              </div>
              <button type="button" class="btn btn-framed" onClick={() => void onNew()}>
                {t('images.new')}
              </button>
            </div>

            <Show when={hasSelection()} fallback={<p class="text-sm text-[#64666a] dark:text-neutral-400">{t('images.select')}</p>}>
              <div>
                <div class="flex items-center justify-between gap-2">
                  <label for="image-dockerfile" class="block text-sm font-medium text-[#3d4045] dark:text-neutral-300">
                    {t('images.dockerfile')}
                  </label>
                  <Show when={dirty()}>
                    <span class="text-xs text-amber-700 dark:text-amber-400">{t('images.unsavedBuildBlocked')}</span>
                  </Show>
                </div>
                <textarea
                  id="image-dockerfile"
                  class="textarea mt-1 w-full font-mono text-xs"
                  rows={16}
                  value={dockerfile()}
                  onInput={(e) => {
                    setDockerfile(e.currentTarget.value)
                    setDirty(true)
                  }}
                />
              </div>

              <div class="flex flex-wrap gap-2">
                <button type="button" class="btn btn-primary" disabled={busy() || !hasSelection()} onClick={() => void onSave()}>
                  {t('images.save')}
                </button>
                <button
                  type="button"
                  class="btn btn-framed"
                  disabled={building() || !hasSelection() || dirty()}
                  title={dirty() ? t('images.unsavedBuildBlocked') : undefined}
                  onClick={() => void onBuild()}
                >
                  {building() ? t('images.building') : t('images.build')}
                </button>
                <button type="button" class="btn btn-error btn-danger-hover" disabled={busy() || !hasSelection()} onClick={() => setConfirmDeleteOpen(true)}>
                  {t('images.delete')}
                </button>
              </div>
            </Show>

            <Show when={buildOutput() !== ''}>
              <div>
                <h3 class="text-sm font-medium text-[#000000] dark:text-neutral-100">{t('images.buildOutput')}</h3>
                <pre class="mt-2 max-h-64 overflow-auto rounded-lg border border-[#ebebec] bg-neutral-50 p-3 text-xs whitespace-pre-wrap text-neutral-800 dark:border-neutral-800 dark:bg-neutral-950 dark:text-neutral-200">{buildOutput()}</pre>
              </div>
            </Show>
          </div>
        </div>
      </div>

      <ConfirmDialog
        open={confirmDeleteOpen()}
        title={t('images.confirmDeleteTitle')}
        message={t('images.confirmDeleteMessage', { name: selectedName() })}
        confirmLabel={t('images.delete')}
        danger={true}
        onCancel={() => setConfirmDeleteOpen(false)}
        onConfirm={() => {
          setConfirmDeleteOpen(false)
          void onDelete()
        }}
      />
    </section>
  )
}
