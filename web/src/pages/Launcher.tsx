import type { JSX } from 'solid-js'
import { For, Show, createSignal, onCleanup, onMount } from 'solid-js'
import { useBeforeLeave } from '@solidjs/router'
import ComboboxField from '../components/ComboboxField'
import FileExplorerModal from '../components/FileExplorerModal'
import type { ExplorerMode } from '../components/FileExplorerModal'
import ConfirmDialog from '../components/ConfirmDialog'
import MonitorReportView from '../components/MonitorReportView'
import { ApiError, apiDelete, apiGet, apiPost, apiPut, dashboardVncUrl, encodePathSegment, fetchRunMonitor, listImages } from '../lib/api'
import type { ImageProfile } from '../lib/api'
import {
  Activity,
  Eye,
  FolderOpen,
  LoaderCircle,
  Pencil,
  Rocket,
  Save,
  Trash2,
} from '../components/icons'

function IconPlus(props: { class?: string; 'aria-hidden'?: boolean | 'true' | 'false' }): JSX.Element {
  return (
    <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" class={props.class} aria-hidden={props['aria-hidden']}>
      <path d="M5 12h14" /><path d="M12 5v14" />
    </svg>
  )
}
function IconCopy(props: { class?: string; 'aria-hidden'?: boolean | 'true' | 'false' }): JSX.Element {
  return (
    <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" class={props.class} aria-hidden={props['aria-hidden']}>
      <rect width="14" height="14" x="8" y="8" rx="2" ry="2" /><path d="M4 16c-1.1 0-2-.9-2-2V4c0-1.1.9-2 2-2h10c1.1 0 2 .9 2 2" />
    </svg>
  )
}
import {
  BIND_PRESETS,
  CPU_PRESETS,
  DEFAULT_FORM,
  DOCKER_HOST_PRESETS,
  DPI_PRESETS,
  MEMORY_PRESETS,
  PIDS_LIMIT_PRESETS,
  PORT_PRESETS,
  RESOLUTION_PRESETS,
  RUNTIME_PRESETS,
  SHM_SIZE_PRESETS,
  TMP_SIZE_PRESETS,
  fromConfig,
  hasMaskedSecrets,
  toNamedConfig,
  toRunSpec,
  validateLaunchForm,
} from '../lib/launchForm'
import type { LaunchForm, LaunchFormErrors, NamedConfigJson } from '../lib/launchForm'
import { decodePrefill } from '../lib/prefill'
import { showToast } from '../lib/toast'
import { t } from '../i18n/index'

/** Poll cadence for GET /api/runs/:id after a 202 (spec §7.5 cadence). */
const POLL_INTERVAL_MS = 500
/** Debounce before a form change hits POST /api/runs/preview. */
const PREVIEW_DEBOUNCE_MS = 400
/** States that stop the poller: `ready` is the steady success state. */
const SETTLED_STATES = new Set(['ready', 'failed', 'finished', 'detached'])

interface RunState {
  id: string
  state: 'launching' | 'building' | 'ready' | 'failed' | 'finished' | 'detached'
  image?: string
  started_at?: string
  novnc_url?: string
  container_name?: string
  exit_code?: number
  error?: string
}

interface PreviewResult {
  valid: boolean
  errors: string[]
  warnings: string[]
}

interface ConfigListItem {
  name: string
}

interface SelectOption {
  value: string
  labelKey: string
}

const CLIPBOARD_OPTIONS: SelectOption[] = [
  { value: 'on', labelKey: 'launcher.on' },
  { value: 'off', labelKey: 'launcher.off' },
]
const AUDIO_OPTIONS: SelectOption[] = [
  { value: 'none', labelKey: 'launcher.none' },
  { value: 'pulse', labelKey: 'launcher.audioPulse' },
  { value: 'pipewire', labelKey: 'launcher.audioPipewire' },
]
const INNER_SANDBOX_OPTIONS: SelectOption[] = [
  { value: 'none', labelKey: 'launcher.none' },
  { value: 'nono', labelKey: 'launcher.innerNono' },
]

type TabId = 'target' | 'sharing' | 'envpaths' | 'resources' | 'options'

interface TabDef {
  id: TabId
  labelKey: string
}

const TABS: TabDef[] = [
  { id: 'target', labelKey: 'launcher.tabTarget' },
  { id: 'sharing', labelKey: 'launcher.tabSharingIO' },
  { id: 'envpaths', labelKey: 'launcher.tabEnvPaths' },
  { id: 'resources', labelKey: 'launcher.tabResources' },
  { id: 'options', labelKey: 'launcher.tabOptions' },
]

type BrowseTarget = 'appPath' | 'envFiles' | 'workdir'

interface BrowseConfig {
  mode: ExplorerMode
  title: string
  initialPath: string | undefined
}

function parentDir(path: string): string | undefined {
  const trimmed = path.trim()
  if (trimmed === '') return undefined
  const idx = trimmed.lastIndexOf('/')
  if (idx <= 0) return '/'
  return trimmed.slice(0, idx)
}

function lastLine(value: string): string {
  const lines = value.split('\n').map((l) => l.trim()).filter((l) => l !== '')
  return lines[lines.length - 1] ?? ''
}

function messageOf(error: unknown): string {
  return error instanceof Error ? error.message : String(error)
}

function safeNovncUrl(url: string | undefined): string | null {
  return dashboardVncUrl(url)
}

/** Translate a stored i18n key (undefined stays undefined). */
function translated(key: string | undefined): string | undefined {
  return key === undefined ? undefined : t(key)
}

// ---------------------------------------------------------------------------
// Field primitives — plain controlled inputs, no form library
// ---------------------------------------------------------------------------

interface FieldShellProps {
  id: string
  label: string
  error?: string
  hint?: string
}

function FieldError(props: { id: string; error?: string }): JSX.Element {
  return (
    <Show when={props.error}>
      <p id={`${props.id}-error`} class="mt-1 text-xs text-rose-600 dark:text-rose-400">
        {props.error}
      </p>
    </Show>
  )
}

function FieldHint(props: { id: string; hint?: string }): JSX.Element {
  return (
    <Show when={props.hint}>
      <p id={`${props.id}-hint`} class="mt-1 text-xs text-[#64666a] dark:text-neutral-400">
        {props.hint}
      </p>
    </Show>
  )
}

const LABEL_CLASS = 'block text-sm font-medium text-[#3d4045] dark:text-neutral-300'
const CONTROL_CLASS = 'input mt-1 w-full rounded'

function TextField(
  props: FieldShellProps & { value: string; type?: string; onInput: (value: string) => void; onBrowse?: () => void },
): JSX.Element {
  return (
    <div>
      <div class="flex items-center justify-between gap-2">
        <label for={props.id} class={LABEL_CLASS}>
          {props.label}
        </label>
        <Show when={props.onBrowse}>
          <button type="button" class="btn btn-framed btn-xs gap-1" onClick={() => props.onBrowse?.()}>
            <FolderOpen class="size-3.5 shrink-0" aria-hidden="true" />
            {t('launcher.browse')}
          </button>
        </Show>
      </div>
      <input
        id={props.id}
        type={props.type ?? 'text'}
        value={props.value}
        class={`${CONTROL_CLASS}${props.error ? ' input-error' : ''}`}
        aria-invalid={props.error ? true : undefined}
        aria-describedby={props.error ? `${props.id}-error` : props.hint ? `${props.id}-hint` : undefined}
        onInput={(event) => props.onInput(event.currentTarget.value)}
      />
      <FieldHint id={props.id} hint={props.hint} />
      <FieldError id={props.id} error={props.error} />
    </div>
  )
}

function TextAreaField(
  props: FieldShellProps & { value: string; rows?: number; onInput: (value: string) => void; onBrowse?: () => void },
): JSX.Element {
  return (
    <div>
      <div class="flex items-center justify-between gap-2">
        <label for={props.id} class={LABEL_CLASS}>
          {props.label}
        </label>
        <Show when={props.onBrowse}>
          <button type="button" class="btn btn-framed btn-xs gap-1" onClick={() => props.onBrowse?.()}>
            <FolderOpen class="size-3.5 shrink-0" aria-hidden="true" />
            {t('launcher.browse')}
          </button>
        </Show>
      </div>
      <textarea
        id={props.id}
        rows={props.rows ?? 3}
        value={props.value}
        class={`textarea mt-1 w-full${props.error ? ' input-error' : ''}`}
        aria-invalid={props.error ? true : undefined}
        aria-describedby={props.error ? `${props.id}-error` : props.hint ? `${props.id}-hint` : undefined}
        onInput={(event) => props.onInput(event.currentTarget.value)}
      />
      <FieldHint id={props.id} hint={props.hint} />
      <FieldError id={props.id} error={props.error} />
    </div>
  )
}

function SelectField(
  props: FieldShellProps & {
    value: string
    options: SelectOption[]
    onInput: (value: string) => void
  },
): JSX.Element {
  const [open, setOpen] = createSignal(false)
  const selectedLabel = () => {
    const found = props.options.find((o) => o.value === props.value)
    return found ? t(found.labelKey) : props.value
  }
  return (
    <div>
      <label for={props.id} class={LABEL_CLASS}>
        {props.label}
      </label>
      <div
        class={`relative mt-1${open() ? ' combobox-open' : ''}`}
        onFocusOut={(e) => {
          const next = e.relatedTarget
          if (!(next instanceof Node) || !e.currentTarget.contains(next)) setOpen(false)
        }}
      >
        <button
          id={props.id}
          type="button"
          class="input flex w-full items-center justify-between gap-2 text-left"
          aria-haspopup="listbox"
          aria-expanded={open()}
          aria-invalid={props.error ? true : undefined}
          aria-describedby={props.error ? `${props.id}-error` : props.hint ? `${props.id}-hint` : undefined}
          onClick={() => setOpen((v) => !v)}
          onKeyDown={(e) => {
            if (e.key === 'Escape') {
              e.preventDefault()
              setOpen(false)
            }
          }}
        >
          <span class="truncate">{selectedLabel()}</span>
          <svg class="size-4 shrink-0 text-[#64666a]" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true">
            <path fill-rule="evenodd" d="M5.23 7.21a.75.75 0 011.06.02L10 11.168l3.71-3.938a.75.75 0 111.08 1.04l-4.25 4.5a.75.75 0 01-1.08 0l-4.25-4.5a.75.75 0 01.02-1.06z" clip-rule="evenodd" />
          </svg>
        </button>
        <ul class="combobox-list" role="listbox" aria-labelledby={props.id}>
          <For each={props.options}>
            {(option) => (
              <li
                role="option"
                aria-selected={props.value === option.value}
                class={`combobox-item${props.value === option.value ? ' combobox-item-active' : ''}`}
                onMouseDown={(e) => {
                  e.preventDefault()
                  props.onInput(option.value)
                  setOpen(false)
                }}
              >
                {t(option.labelKey)}
              </li>
            )}
          </For>
        </ul>
      </div>
      <FieldHint id={props.id} hint={props.hint} />
      <FieldError id={props.id} error={props.error} />
    </div>
  )
}

function CheckField(
  props: FieldShellProps & { checked: boolean; onChange: (checked: boolean) => void },
): JSX.Element {
  return (
    <div>
      <label for={props.id} class="flex items-center gap-2 text-sm text-[#3d4045] dark:text-neutral-300">
        <input
          id={props.id}
          type="checkbox"
          class="toggle toggle-sm"
          checked={props.checked}
          aria-describedby={props.error ? `${props.id}-error` : props.hint ? `${props.id}-hint` : undefined}
          onChange={(event) => props.onChange(event.currentTarget.checked)}
        />
        <span>{props.label}</span>
      </label>
      <FieldHint id={props.id} hint={props.hint} />
      <FieldError id={props.id} error={props.error} />
    </div>
  )
}

function Group(props: { id: string; legend: string; children: JSX.Element }): JSX.Element {
  return (
    <fieldset
      data-testid={props.id}
      class="rounded-xl border border-[#ebebec]/80 bg-white/90 p-5 shadow-sm dark:border-neutral-800/80 dark:bg-neutral-900/70"
    >
      <legend class="px-1 text-sm font-semibold tracking-tight text-[#000000] dark:text-neutral-100">
        {props.legend}
      </legend>
      <div class="mt-3 grid gap-4">{props.children}</div>
    </fieldset>
  )
}

// ---------------------------------------------------------------------------
// Page
// ---------------------------------------------------------------------------

type ShareKind = 'share' | 'input' | 'output'
interface ShareEntry {
  id: string
  kind: ShareKind
  path: string
  mode: 'ro' | 'rw'
}

function splitLines(value: string): string[] {
  return value
    .split(/\r?\n/)
    .map((s) => s.trim())
    .filter((s) => s.length > 0)
}

let shareRowSeq = 0
function newShareRow(kind: ShareKind, path = '', mode?: 'ro' | 'rw'): ShareEntry {
  return {
    id: `sr-${++shareRowSeq}`,
    kind,
    path,
    mode: mode ?? (kind === 'output' ? 'rw' : kind === 'input' ? 'ro' : 'rw'),
  }
}

function rowsFromForm(f: LaunchForm): ShareEntry[] {
  const rows: ShareEntry[] = []
  if (f.shareDir.trim() !== '') rows.push(newShareRow('share', f.shareDir, f.shareMode === 'ro' ? 'ro' : 'rw'))
  for (const p of splitLines(f.inputs)) rows.push(newShareRow('input', p, 'ro'))
  if (f.output.trim() !== '') rows.push(newShareRow('output', f.output, 'rw'))
  return rows
}

function formFromShareRows(f: LaunchForm, rows: ShareEntry[]): LaunchForm {
  const share = rows.find((r) => r.kind === 'share')
  const inputs = rows.filter((r) => r.kind === 'input').map((r) => r.path).filter((p) => p.trim() !== '')
  const output = rows.find((r) => r.kind === 'output')
  return {
    ...f,
    shareDir: share?.path ?? '',
    shareMode: share?.mode === 'ro' ? 'ro' : 'rw',
    inputs: inputs.join('\n'),
    output: output?.path ?? '',
  }
}

export default function Launcher(): JSX.Element {
  const defaultBind =
    typeof window !== 'undefined' && window.location?.hostname ? window.location.hostname : DEFAULT_FORM.bind
  const initialForm: LaunchForm = { ...DEFAULT_FORM, bind: defaultBind }
  const [form, setForm] = createSignal<LaunchForm>(initialForm)
  const [shareRows, setShareRows] = createSignal<ShareEntry[]>(rowsFromForm(initialForm))
  const [fieldErrors, setFieldErrors] = createSignal<LaunchFormErrors>({})

  function setFormAndShareRows(next: LaunchForm): void {
    setForm(next)
    setShareRows(rowsFromForm(next))
  }

  function updateShareRows(next: ShareEntry[]): void {
    setShareRows(next)
    setForm((prev) => formFromShareRows(prev, next))
  }
  const [configs, setConfigs] = createSignal<string[] | null>(null) // null = still loading
  const [images, setImages] = createSignal<ImageProfile[]>([])
  const [imageOpen, setImageOpen] = createSignal(false)
  const [selectedConfig, setSelectedConfig] = createSignal('')
  const [configName, setConfigName] = createSignal('')
  const [configFilter, setConfigFilter] = createSignal('')
  const [activeConfigName, setActiveConfigName] = createSignal<string | null>(null)

  const formSnap = (f: LaunchForm, n: string): string => JSON.stringify({ name: n.trim(), spec: toRunSpec(f) })
  const [cleanSnapshot, setCleanSnapshot] = createSignal(formSnap(initialForm, ''))
  const isDirty = (): boolean => formSnap(form(), configName()) !== cleanSnapshot()

  type PendingNav = { kind: 'select-config'; name: string } | { kind: 'new' } | { kind: 'leave'; retry: () => void }
  const [unsavedDialog, setUnsavedDialog] = createSignal<PendingNav | null>(null)
  const [newConfigOpen, setNewConfigOpen] = createSignal(false)
  const [newConfigMode, setNewConfigMode] = createSignal<'new' | 'save'>('new')
  const [newConfigName, setNewConfigName] = createSignal('')
  const [newConfigError, setNewConfigError] = createSignal<string | undefined>(undefined)
  const [renameOpen, setRenameOpen] = createSignal(false)
  const [renameValue, setRenameValue] = createSignal('')
  const [renameError, setRenameError] = createSignal<string | undefined>(undefined)
  const [duplicateOpen, setDuplicateOpen] = createSignal(false)
  const [duplicateValue, setDuplicateValue] = createSignal('')
  const [duplicateError, setDuplicateError] = createSignal<string | undefined>(undefined)
  const [loadedName, setLoadedName] = createSignal<string | null>(null)
  const [secretsMasked, setSecretsMasked] = createSignal(false)
  const [preview, setPreview] = createSignal<PreviewResult | null>(null)
  const [runState, setRunState] = createSignal<RunState | null>(null)
  const [launching, setLaunching] = createSignal(false)
  const [activeTab, setActiveTab] = createSignal<TabId>('target')
  const tabRefs: Partial<Record<TabId, HTMLButtonElement>> = {}
  const [browseTarget, setBrowseTarget] = createSignal<BrowseTarget | null>(null)
  const [browseRowId, setBrowseRowId] = createSignal<string | null>(null)
  const [confirmDeleteConfig, setConfirmDeleteConfig] = createSignal<string | null>(null)
  const [confirmRemoveRowId, setConfirmRemoveRowId] = createSignal<string | null>(null)
  const [prefilledFromCli, setPrefilledFromCli] = createSignal(false)
  const [monitorView, setMonitorView] = createSignal<{ title: string; loading: boolean; report: any | null; notFound: boolean; runId?: string } | null>(null)

  function browseConfig(target: BrowseTarget): BrowseConfig {
    const f = form()
    switch (target) {
      case 'appPath':
        return { mode: 'file', title: t('launcher.appPath'), initialPath: parentDir(f.appPath) }
      case 'envFiles':
        return { mode: 'multi', title: t('launcher.envFiles'), initialPath: parentDir(lastLine(f.envFiles)) }
      case 'workdir':
        return { mode: 'dir', title: t('launcher.workdir'), initialPath: f.workdir.trim() || undefined }
    }
  }

  function browseRowConfig(row: ShareEntry): BrowseConfig {
    if (row.kind === 'output') return { mode: 'dir', title: t('launcher.output'), initialPath: row.path.trim() || undefined }
    if (row.kind === 'share') return { mode: 'dir', title: t('launcher.shareDir'), initialPath: row.path.trim() || undefined }
    return { mode: 'file', title: t('launcher.inputs'), initialPath: parentDir(row.path) }
  }

  function appendLines(current: string, additions: string[]): string {
    const existing = current
      .split('\n')
      .map((l) => l.trim())
      .filter((l) => l !== '')
    const next = [...existing]
    for (const item of additions) {
      if (!next.includes(item)) next.push(item)
    }
    return next.join('\n')
  }

  function onBrowseSelect(value: string | string[]): void {
    const rowId = browseRowId()
    if (rowId !== null) {
      if (typeof value === 'string') {
        updateShareRows(shareRows().map((r) => (r.id === rowId ? { ...r, path: value } : r)))
      }
      setBrowseRowId(null)
      return
    }
    const target = browseTarget()
    if (target === null) return
    if (target === 'appPath' && typeof value === 'string') patch({ appPath: value })
    else if (target === 'workdir' && typeof value === 'string') patch({ workdir: value })
    else if (target === 'envFiles' && Array.isArray(value)) patch({ envFiles: appendLines(form().envFiles, value) })
    setBrowseTarget(null)
  }

  let previewTimer: ReturnType<typeof setTimeout> | undefined
  let pollTimer: ReturnType<typeof setTimeout> | undefined
  let previewSeq = 0
  /** Set in onCleanup: no timer may be re-armed and no poll may start after it. */
  let disposed = false
  /** Bumped per launch so an in-flight tick of an older run can never re-arm. */
  let pollEpoch = 0

  function err(key: keyof LaunchForm): string | undefined {
    return translated(fieldErrors()[key])
  }

  /** Apply a field change, refresh inline errors after the first submit, debounce a preview. */
  function patch(next: Partial<LaunchForm>): void {
    const merged = { ...form(), ...next }
    setForm(merged)
    if (Object.keys(fieldErrors()).length > 0) setFieldErrors(validateLaunchForm(merged))
    schedulePreview()
  }

  function schedulePreview(): void {
    if (previewTimer !== undefined) clearTimeout(previewTimer)
    previewTimer = setTimeout(() => {
      previewTimer = undefined
      void runPreview()
    }, PREVIEW_DEBOUNCE_MS)
  }

  async function runPreview(): Promise<void> {
    const seq = ++previewSeq
    try {
      const result = await apiPost<PreviewResult>('/api/runs/preview', toRunSpec(form()))
      if (seq === previewSeq) setPreview(result)
    } catch (error) {
      if (seq === previewSeq) {
        showToast({
          id: 'preview',
          type: 'error',
          title: t('launcher.toastPreviewFailed'),
          description: messageOf(error),
        })
      }
    }
  }

  async function openRunMonitor(runId: string): Promise<void> {
    const title = t('launcher.activityReportTitle')
    setMonitorView({ title, loading: true, report: null, notFound: false, runId })
    try {
      const report = await fetchRunMonitor(runId)
      if (disposed) return
      setMonitorView({ title, loading: false, report, notFound: false, runId })
    } catch (error) {
      if (disposed) return
      if (error instanceof ApiError && error.status === 404) {
        setMonitorView({ title, loading: false, report: null, notFound: true, runId })
      } else {
        setMonitorView(null)
        showToast({ id: 'run-monitor', type: 'error', title: t('launcher.monitorLoadFailed'), description: messageOf(error) })
      }
    }
  }

  function closeMonitorView(): void {
    setMonitorView(null)
  }

  function onDialogKey(event: KeyboardEvent): void {
    if (event.key === 'Escape' && monitorView() !== null) closeMonitorView()
  }

  function onTabKeyDown(event: KeyboardEvent, current: TabId): void {
    const ids = TABS.map((tab) => tab.id)
    const index = ids.indexOf(current)
    let nextIndex = index
    switch (event.key) {
      case 'ArrowRight':
        nextIndex = (index + 1) % ids.length
        break
      case 'ArrowLeft':
        nextIndex = (index - 1 + ids.length) % ids.length
        break
      case 'Home':
        nextIndex = 0
        break
      case 'End':
        nextIndex = ids.length - 1
        break
      default:
        return
    }
    event.preventDefault()
    const next = ids[nextIndex]!
    setActiveTab(next)
    tabRefs[next]?.focus()
  }

  // -- configs ---------------------------------------------------------------

  async function loadConfigList(): Promise<void> {
    try {
      const items = await apiGet<ConfigListItem[]>('/api/configs')
      setConfigs(items.map((item) => item.name))
    } catch (error) {
      // Stay in the loading state rather than implying "no configs": the
      // toast explains that the server could not be reached.
      showToast({
        id: 'configs',
        type: 'error',
        title: t('launcher.toastConfigFailed'),
        description: messageOf(error),
      })
      if (configs() === null) {
        setTimeout(() => { void loadConfigList() }, 2000)
      }
    }
  }

  async function loadImages(): Promise<void> {
    try {
      setImages(await listImages())
    } catch {
      // non-fatal: built-in default remains available
    }
  }

  function applyConfig(name: string, cfg: NamedConfigJson): void {
    const loaded = fromConfig(cfg)
    setFormAndShareRows(loaded)
    setFieldErrors({})
    setLoadedName(name)
    setConfigName(name)
    setActiveConfigName(name)
    setSelectedConfig(name)
    setSecretsMasked(hasMaskedSecrets(loaded.envVars))
    setPreview(null)
    setCleanSnapshot(formSnap(loaded, name))
    schedulePreview()
  }

  async function loadConfigByName(name: string): Promise<void> {
    try {
      const cfg = await apiGet<NamedConfigJson>(`/api/configs/${encodePathSegment(name)}`)
      applyConfig(name, cfg)
      showToast({ id: 'config', type: 'success', title: t('launcher.toastLoaded', { name }) })
    } catch (error) {
      showToast({
        id: 'config',
        type: 'error',
        title: t('launcher.toastConfigFailed'),
        description: messageOf(error),
      })
    }
  }

  function onSelectConfig(name: string): void {
    setSelectedConfig(name)
    if (name === activeConfigName()) return
    if (isDirty()) {
      setUnsavedDialog({ kind: 'select-config', name })
      return
    }
    void loadConfigByName(name)
  }

  function requestNewConfig(): void {
    if (isDirty()) {
      setUnsavedDialog({ kind: 'new' })
      return
    }
    setNewConfigMode('new')
    setNewConfigName('')
    setNewConfigError(undefined)
    setNewConfigOpen(true)
  }

  async function confirmNewConfig(): Promise<void> {
    const name = newConfigName().trim()
    if (name === '') { setNewConfigError('launcher.errConfigName'); return }
    if (newConfigMode() === 'save') {
      const saved = await saveConfig(name)
      if (saved === null) return
      setNewConfigOpen(false)
      return
    }
    const next = { ...DEFAULT_FORM, bind: defaultBind }
    setFormAndShareRows(next)
    setFieldErrors({})
    setSecretsMasked(false)
    setPreview(null)
    const saved = await saveConfig(name)
    if (saved === null) return
    setNewConfigOpen(false)
  }

  function openRenameDialog(): void {
    const name = activeConfigName() ?? selectedConfig()
    if (name === '') return
    setRenameValue(name)
    setRenameError(undefined)
    setRenameOpen(true)
  }

  async function confirmRename(): Promise<void> {
    const previous = activeConfigName() ?? selectedConfig()
    const next = renameValue().trim()
    if (next === '') { setRenameError('launcher.errConfigName'); return }
    if (previous === '') return
    if (next === previous) { setRenameOpen(false); return }
    // Save current form under new name, then delete old.
    const saved = await saveConfig(next)
    if (saved === null) return
    try {
      await apiDelete(`/api/configs/${encodePathSegment(previous)}`)
      if (loadedName() === previous) setLoadedName(saved)
      setActiveConfigName(saved)
      setSelectedConfig(saved)
      setConfigName(saved)
      await loadConfigList()
      setCleanSnapshot(formSnap(form(), saved))
      setRenameOpen(false)
      showToast({ id: 'config', type: 'success', title: t('launcher.toastRenamed', { name: saved }) })
    } catch (error) {
      showToast({ id: 'config', type: 'error', title: t('launcher.toastConfigFailed'), description: messageOf(error) })
    }
  }

  function openDuplicateDialog(): void {
    const name = activeConfigName() ?? selectedConfig()
    if (name === '') return
    setDuplicateValue(`${name}-copy`)
    setDuplicateError(undefined)
    setDuplicateOpen(true)
  }

  async function confirmDuplicate(): Promise<void> {
    const source = activeConfigName() ?? selectedConfig()
    const next = duplicateValue().trim()
    if (next === '') { setDuplicateError('launcher.errConfigName'); return }
    if (source === '') return
    try {
      const cfg = await apiGet<NamedConfigJson>(`/api/configs/${encodePathSegment(source)}`)
      const duplicated = { ...cfg, Name: next }
      await apiPut(`/api/configs/${encodePathSegment(next)}`, duplicated)
      await loadConfigList()
      setDuplicateOpen(false)
      showToast({ id: 'config', type: 'success', title: t('launcher.toastDuplicated', { name: next }) })
    } catch (error) {
      showToast({ id: 'config', type: 'error', title: t('launcher.toastConfigFailed'), description: messageOf(error) })
    }
  }

  function requestRemoveConfig(): void {
    const name = activeConfigName() ?? selectedConfig()
    if (name === '') return
    setConfirmDeleteConfig(name)
  }

  async function discardAndContinue(): Promise<void> {
    const pending = unsavedDialog()
    setUnsavedDialog(null)
    if (!pending) return
    if (pending.kind === 'select-config') {
      await loadConfigByName(pending.name)
    } else if (pending.kind === 'new') {
      setNewConfigMode('new')
      setNewConfigName('')
      setNewConfigError(undefined)
      setNewConfigOpen(true)
    } else if (pending.kind === 'leave') {
      setCleanSnapshot(formSnap(form(), configName())) // mark clean so retry doesn't loop
      pending.retry()
    }
  }

  async function saveAndContinue(): Promise<void> {
    const pending = unsavedDialog()
    if (!pending) return
    const name = configName().trim() || activeConfigName() || ''
    if (name === '') {
      showToast({ id: 'config', type: 'error', title: t('launcher.errConfigName') })
      return
    }
    const saved = await saveConfig(name)
    if (saved === null) return
    setUnsavedDialog(null)
    if (pending.kind === 'select-config') {
      await loadConfigByName(pending.name)
    } else if (pending.kind === 'new') {
      setNewConfigMode('new')
      setNewConfigName('')
      setNewConfigError(undefined)
      setNewConfigOpen(true)
    } else if (pending.kind === 'leave') {
      pending.retry()
    }
  }

  /** Save core: PUT under the name input's value. Returns the saved name. */
  async function saveConfig(nameOverride?: string): Promise<string | null> {
    const name = (nameOverride ?? configName()).trim()
    if (name === '') {
      showToast({ id: 'config', type: 'error', title: t('launcher.errConfigName') })
      return null
    }
    // Masked values are placeholders, not secrets — writing them would
    // corrupt the stored config, so reveal must happen first.
    if (hasMaskedSecrets(form().envVars)) {
      showToast({ id: 'config', type: 'error', title: t('launcher.errMasked') })
      return null
    }
    try {
      await apiPut(`/api/configs/${encodePathSegment(name)}`, toNamedConfig(name, form()))
      setLoadedName(name)
      setConfigName(name)
      setActiveConfigName(name)
      setSelectedConfig(name)
      setCleanSnapshot(formSnap(form(), name))
      await loadConfigList()
      showToast({ id: 'config', type: 'success', title: t('launcher.toastSaved', { name }) })
      return name
    } catch (error) {
      showToast({
        id: 'config',
        type: 'error',
        title: t('launcher.toastConfigFailed'),
        description: messageOf(error),
      })
      return null
    }
  }

  async function deleteConfigByName(name: string): Promise<boolean> {
    if (name.trim() === '') return false
    try {
      await apiDelete(`/api/configs/${encodePathSegment(name)}`)
      if (loadedName() === name) setLoadedName(null)
      if (activeConfigName() === name) {
        setActiveConfigName(null)
        setSelectedConfig('')
        // content remains in form but no longer corresponds to a saved config
        setCleanSnapshot('')
      }
      // secretsMasked stays as-is: without the config there is nothing left
      // to reveal, and unmasking would let placeholder values be saved.
      await loadConfigList()
      showToast({ id: 'config', type: 'success', title: t('launcher.toastDeleted', { name }) })
      return true
    } catch (error) {
      showToast({
        id: 'config',
        type: 'error',
        title: t('launcher.toastConfigFailed'),
        description: messageOf(error),
      })
      return false
    }
  }

  /** Re-read the loaded config with ?reveal=1 — the only way to see secrets. */
  async function onRevealSecrets(): Promise<void> {
    const name = loadedName()
    if (name === null) return
    try {
      const cfg = await apiGet<NamedConfigJson>(`/api/configs/${encodePathSegment(name)}`, { reveal: 1 })
      const revealed = fromConfig(cfg)
      setFormAndShareRows(revealed)
      setFieldErrors({})
      setSecretsMasked(hasMaskedSecrets(revealed.envVars))
      schedulePreview()
    } catch (error) {
      showToast({
        id: 'config',
        type: 'error',
        title: t('launcher.toastConfigFailed'),
        description: messageOf(error),
      })
    }
  }

  // -- launch ----------------------------------------------------------------

  function firstTabWithErrors(errors: LaunchFormErrors): TabId | null {
    const byTab: Record<TabId, (keyof LaunchForm)[]> = {
      target: ['appPath'],
      sharing: [],
      envpaths: ['envVars'],
      resources: ['resolution', 'shmSize', 'tmpSize', 'memory', 'pidsLimit'],
      options: [],
    }
    for (const tab of TABS) {
      if (byTab[tab.id].some((key) => errors[key] !== undefined)) return tab.id
    }
    return null
  }

  async function onLaunch(): Promise<void> {
    // Re-entrancy guard: a second click while the POST is in flight must not
    // fire a second POST or overwrite the pending poll registration.
    if (launching() || disposed) return
    if (previewTimer !== undefined) {
      clearTimeout(previewTimer)
      previewTimer = undefined
    }
    void runPreview()
    const current = form()
    const errors = validateLaunchForm(current)
    setFieldErrors(errors)
    if (Object.keys(errors).length > 0) {
      const tab = firstTabWithErrors(errors)
      if (tab) setActiveTab(tab)
      return
    }
    if (hasMaskedSecrets(current.envVars)) {
      showToast({ id: 'launch', type: 'error', title: t('launcher.errMasked') })
      return
    }
    if (previewTimer !== undefined) {
      clearTimeout(previewTimer)
      previewTimer = undefined
    }
    // Invalidate any previous poll loop before its in-flight tick can re-arm.
    pollEpoch += 1
    if (pollTimer !== undefined) {
      clearTimeout(pollTimer)
      pollTimer = undefined
    }
    setRunState(null)
    // Open synchronously inside the click gesture to avoid popup blockers;
    // the popup navigates to the run status page, which will redirect to VNC.
    const popup = window.open('about:blank', '_blank')
    if (popup) popup.opener = null
    setLaunching(true)
    try {
      const { id } = await apiPost<{ id: string }>('/api/runs', toRunSpec(current))
      // Unmounted during the POST → never start a poll loop (onCleanup
      // already ran, so nothing would ever clear it).
      if (disposed) {
        popup?.close()
        return
      }
      if (popup && !popup.closed) {
        popup.location.href = `/runs/${encodeURIComponent(id)}`
      }
      setRunState({ id, state: 'launching' })
      pollRun(id)
    } catch (error) {
      popup?.close()
      showToast({
        id: 'launch',
        type: 'error',
        title: t('launcher.toastLaunchFailed'),
        description: messageOf(error),
      })
    } finally {
      setLaunching(false)
    }
  }

  /** Poll GET /api/runs/:id every 500ms until a settled state is observed. */
  function pollRun(id: string): void {
    const epoch = ++pollEpoch
    const tick = async (): Promise<void> => {
      // Checked before every fetch AND after every await: a tick that
      // resolves after cleanup (or after a newer launch) must not re-arm.
      if (disposed || epoch !== pollEpoch) return
      try {
        const state = await apiGet<RunState>(`/api/runs/${id}`)
        if (disposed || epoch !== pollEpoch) return
        setRunState(state)
        if (SETTLED_STATES.has(state.state)) {
          return
        }
        pollTimer = setTimeout(() => void tick(), POLL_INTERVAL_MS)
      } catch (error) {
        if (disposed || epoch !== pollEpoch) return
        // HTTP error response (4xx/5xx): the server answered, so this is not a
        // transient network glitch. Settle as failed instead of retrying forever.
        if (error instanceof ApiError) {
          setRunState({ id, state: 'failed', error: messageOf(error) })
          showToast({
            id: 'run-poll',
            type: 'error',
            title: t('launcher.toastLaunchFailed'),
            description: messageOf(error),
          })
          return
        }
        // Transient network failure: keep last known state and retry.
        showToast({
          id: 'run-poll',
          type: 'error',
          title: t('launcher.toastLaunchFailed'),
          description: messageOf(error),
        })
        pollTimer = setTimeout(() => void tick(), POLL_INTERVAL_MS)
      }
    }
    void tick()
  }

  try {
    useBeforeLeave((e) => {
      if (!isDirty()) return
      e.preventDefault()
      setUnsavedDialog({ kind: 'leave', retry: () => e.retry(true) })
    })
  } catch {
    // no router context (e.g. unit tests)
  }

  onMount(() => {
    void loadConfigList()
    void loadImages()
    const prefilled = decodePrefill(window.location.search)
    if (prefilled) {
      setFormAndShareRows(prefilled)
      setFieldErrors({})
      setPreview(null)
      setSecretsMasked(false)
      setPrefilledFromCli(true)
      setCleanSnapshot(formSnap(prefilled, ''))
      schedulePreview()
    }
    document.addEventListener('keydown', onDialogKey)
  })

  onCleanup(() => {
    disposed = true
    document.removeEventListener('keydown', onDialogKey)
    if (previewTimer !== undefined) clearTimeout(previewTimer)
    if (pollTimer !== undefined) clearTimeout(pollTimer)
  })

  const errors = () => preview()?.errors ?? []
  const warnings = () => preview()?.warnings ?? []

  return (
    <section data-testid="page-launcher" class="flex flex-col gap-5">
      <div class="flex flex-wrap items-start justify-between gap-3">
        <div>
          <p class="text-xs font-semibold uppercase tracking-[0.18em] text-sky-700 dark:text-sky-400">app-sandbox</p>
          <div class="mt-1 flex flex-wrap items-center gap-3">
            <h1 class="text-2xl font-semibold tracking-tight text-neutral-950 dark:text-neutral-50">{t('nav.launcher')}</h1>
            <Show when={prefilledFromCli()}>
              <span class="inline-flex items-center rounded-full bg-sky-100 px-2.5 py-0.5 text-xs font-medium text-sky-800 dark:bg-sky-900/40 dark:text-sky-200" data-testid="prefilled-badge">
                {t('launcher.prefilledFromCli')}
              </span>
            </Show>
          </div>
          <p class="mt-1 max-w-2xl text-sm text-[#3d4045] dark:text-neutral-400">{t('launcher.subtitle')}</p>
        </div>
      </div>

      <Show when={runState()}>
        {(state) => (
          <div
            data-testid="run-status"
            role={state().state === 'failed' ? 'alert' : 'status'}
            class={`flex flex-wrap items-center gap-3 rounded-xl border px-4 py-3 text-sm shadow-sm ${
              state().state === 'failed'
                ? 'border-rose-200 bg-rose-50/80 text-rose-800 dark:border-rose-900/60 dark:bg-rose-950/20 dark:text-rose-200'
                : state().state === 'ready'
                  ? 'border-emerald-200 bg-emerald-50/70 text-emerald-900 dark:border-emerald-900/60 dark:bg-emerald-950/20 dark:text-emerald-100'
                  : 'border-[#ebebec] bg-white/90 text-neutral-800 dark:border-neutral-800 dark:bg-neutral-900/70 dark:text-neutral-200'
            }`}
          >
            <Show when={state().state === 'building' || state().state === 'launching'}>
              <LoaderCircle class="size-4 animate-spin text-sky-600 dark:text-sky-400" aria-hidden="true" />
              <span class="font-medium">{state().state === 'building' ? t('launcher.statusBuilding') : t('launcher.statusLaunching')}</span>
            </Show>
            <Show when={state().state === 'ready'}>
              <span class="font-medium text-emerald-700 dark:text-emerald-400">
                {t('launcher.statusReady')}
              </span>
              <Show when={safeNovncUrl(state().novnc_url)}>
                <a
                  href={safeNovncUrl(state().novnc_url) ?? undefined}
                  target="_blank"
                  rel="noopener noreferrer"
                  class="font-medium text-sky-700 underline decoration-sky-300 underline-offset-2 dark:text-sky-300"
                >
                  {t('launcher.openNoVNC')}
                </a>
              </Show>
            </Show>
            <Show when={state().state === 'failed'}>
              <span class="font-medium text-rose-700 dark:text-rose-300">
                {t('launcher.statusFailed')}
              </span>
              <Show when={state().error}>
                <span class="text-rose-700/90 dark:text-rose-200/90">{state().error}</span>
              </Show>
            </Show>
            <Show when={state().state === 'finished'}>
              <span class="font-medium">{t('launcher.statusFinished')}</span>
            </Show>
            <Show when={state().state === 'detached'}>
              <span class="font-medium">{t('launcher.statusDetached')}</span>
            </Show>
            <button
              type="button"
              class="btn btn-sm btn-framed ml-auto"
              aria-label={t('launcher.activityReport')}
              title={t('launcher.activityReport')}
              onClick={() => void openRunMonitor(state().id)}
            >
              <Activity class="size-4 shrink-0" aria-hidden="true" />
            </button>
          </div>
        )}
      </Show>

      <div class="grid gap-5 xl:grid-cols-[320px_minmax(0,1fr)]">
        <aside data-testid="group-config" class="rounded-xl border border-[#ebebec]/80 bg-white/70 p-4 shadow-sm dark:border-neutral-800/80 dark:bg-neutral-900/50">
          <div class="flex items-center justify-between gap-2">
            <h2 class="text-sm font-semibold text-[#000000] dark:text-neutral-100">{t('launcher.savedConfigs')}</h2>
            <Show when={isDirty()}>
              <span class="rounded-full bg-amber-100 px-2 py-0.5 text-[10px] font-semibold uppercase tracking-wide text-amber-800 dark:bg-amber-900/40 dark:text-amber-200">{t('launcher.unsaved')}</span>
            </Show>
          </div>

          <div class="mt-3">
            <input
              id="config-filter"
              type="search"
              class="input w-full"
              placeholder={t('launcher.filterConfigs')}
              aria-label={t('launcher.filterConfigs')}
              value={configFilter()}
              onInput={(e) => setConfigFilter(e.currentTarget.value)}
            />
          </div>

          <div class="mt-3 flex flex-wrap items-center gap-1">
            <button type="button" class="btn btn-sm btn-icon btn-ghost" title={t('launcher.newConfig')} aria-label={t('launcher.newConfig')} on:click={requestNewConfig}>
              <IconPlus class="size-4" aria-hidden="true" />
            </button>
            <button type="button" class="btn btn-sm btn-icon btn-ghost" title={t('launcher.saveConfig')} aria-label={t('launcher.saveConfig')} on:click={() => {
                const name = configName().trim() || activeConfigName() || ''
                if (name === '') {
                  setNewConfigMode('save')
                  setNewConfigName('')
                  setNewConfigError(undefined)
                  setNewConfigOpen(true)
                  return
                }
                void saveConfig(name)
              }}>
              <Save class="size-4" aria-hidden="true" />
            </button>
            <button type="button" class="btn btn-sm btn-icon btn-ghost" title={t('launcher.rename')} aria-label={t('launcher.rename')} disabled={(activeConfigName() ?? selectedConfig()) === ''} on:click={openRenameDialog}>
              <Pencil class="size-4" aria-hidden="true" />
            </button>
            <button type="button" class="btn btn-sm btn-icon btn-ghost" title={t('launcher.duplicateConfig')} aria-label={t('launcher.duplicateConfig')} disabled={(activeConfigName() ?? selectedConfig()) === ''} on:click={openDuplicateDialog}>
              <IconCopy class="size-4" aria-hidden="true" />
            </button>
            <button type="button" class="btn btn-sm btn-icon btn-ghost btn-danger-hover" title={t('launcher.delete')} aria-label={t('launcher.delete')} disabled={(activeConfigName() ?? selectedConfig()) === ''} on:click={requestRemoveConfig}>
              <Trash2 class="size-4" aria-hidden="true" />
            </button>
          </div>


          <div class="mt-4">
            <p class="mb-2 text-xs font-medium uppercase tracking-wide text-[#64666a] dark:text-neutral-400">{t('launcher.savedConfigsList')}</p>
            <Show
              when={configs()}
              fallback={<p class="text-sm text-[#64666a] dark:text-neutral-400">{t('launcher.loading')}</p>}
            >
              {(list) => {
                const filtered = () => {
                  const q = configFilter().trim().toLowerCase()
                  const items = list()
                  return q === '' ? items : items.filter((n) => n.toLowerCase().includes(q))
                }
                return (
                  <Show
                    when={filtered().length > 0}
                    fallback={<p class="text-sm text-[#64666a] dark:text-neutral-400">{t('launcher.noSavedConfigs')}</p>}
                  >
                    <ul class="max-h-[28rem] space-y-1 overflow-auto pr-1" role="listbox" aria-label={t('launcher.savedConfigsList')}>
                      <For each={filtered()}>
                        {(name) => {
                          const selected = () => (activeConfigName() ?? selectedConfig()) === name
                          return (
                            <li>
                              <button
                                type="button"
                                role="option"
                                aria-selected={selected()}
                                class={`flex w-full items-center justify-between gap-2 rounded-lg px-3 py-2 text-left text-sm transition-colors ${
                                  selected()
                                    ? 'bg-sky-100 font-medium text-sky-900 dark:bg-sky-900/40 dark:text-sky-100'
                                    : 'text-[#3d4045] hover:bg-neutral-100 dark:text-neutral-300 dark:hover:bg-neutral-800'
                                }`}
                                on:click={() => onSelectConfig(name)}
                              >
                                <span class="truncate">{name}</span>
                              </button>
                            </li>
                          )
                        }}
                      </For>
                    </ul>
                  </Show>
                )
              }}
            </Show>
          </div>

          <Show when={secretsMasked() && loadedName() !== null}>
            <button type="button" class="btn btn-warning mt-4 w-full gap-2" onClick={() => void onRevealSecrets()}>
              <Eye class="size-4 shrink-0" aria-hidden="true" />
              {t('launcher.reveal')}
            </button>
          </Show>
        </aside>

        <div class="min-w-0 flex flex-col gap-5">
      <div class="rounded-xl border border-[#ebebec]/80 bg-white/70 p-2 shadow-sm dark:border-neutral-800/80 dark:bg-neutral-900/50">
        <div
          role="tablist"
          aria-label={t('nav.launcher')}
          class="flex flex-wrap gap-1"
        >
          <For each={TABS}>
            {(tab) => {
              const selected = () => activeTab() === tab.id
              return (
                <button
                  ref={(el) => {
                    tabRefs[tab.id] = el
                  }}
                  type="button"
                  role="tab"
                  id={`launcher-tab-${tab.id}`}
                  aria-selected={selected()}
                  aria-controls={`launcher-panel-${tab.id}`}
                  tabindex={selected() ? 0 : -1}
                  class={`rounded-lg px-3 py-2 text-sm font-medium transition-colors ${
                    selected()
                      ? 'bg-sky-600 text-white shadow-sm dark:bg-sky-500 dark:text-white'
                      : 'text-[#3d4045] hover:bg-neutral-100 hover:text-[#000000] dark:text-neutral-400 dark:hover:bg-neutral-800 dark:hover:text-neutral-100'
                  }`}
                  onClick={() => setActiveTab(tab.id)}
                  onKeyDown={(event) => onTabKeyDown(event, tab.id)}
                >
                  {t(tab.labelKey)}
                </button>
              )
            }}
          </For>
        </div>

        <div
          role="tabpanel"
          id="launcher-panel-target"
          aria-labelledby="launcher-tab-target"
          hidden={activeTab() !== 'target'}
          class="pt-3"
        >
          <div class="grid gap-4">
            <Group id="group-app" legend={t('launcher.groupApp')}>
              <CheckField
                id="shell-mode"
                label={t('launcher.shellMode')}
                checked={form().shellMode}
                onChange={(checked) => patch({ shellMode: checked, ...(checked ? { appPath: '', appArgs: '' } : {}) })}
              />
              <Show when={!form().shellMode}>
                <TextField
                  id="app-path"
                  label={t('launcher.appPath')}
                  value={form().appPath}
                  error={err('appPath')}
                  onInput={(value) => patch({ appPath: value })}
                  onBrowse={() => setBrowseTarget('appPath')}
                />
                <TextAreaField
                  id="app-args"
                  label={t('launcher.appArgs')}
                  rows={2}
                  value={form().appArgs}
                  onInput={(value) => patch({ appArgs: value })}
                />
              </Show>
            </Group>
          </div>
        </div>

        <div
          role="tabpanel"
          id="launcher-panel-sharing"
          aria-labelledby="launcher-tab-sharing"
          hidden={activeTab() !== 'sharing'}
          class="pt-3"
        >
          <div class="grid gap-4">
            <Group id="group-share" legend={t('launcher.groupShare')}>
              <Show
                when={shareRows().length > 0}
                fallback={
                  <p class="text-sm text-[#64666a] dark:text-neutral-400">{t('launcher.shareListEmpty')}</p>
                }
              >
                <div class="space-y-3">
                  <For each={shareRows()}>
                    {(row) => (
                      <div class="rounded-lg border border-[#ebebec]/80 bg-neutral-50/20 p-4 dark:border-neutral-800 dark:bg-neutral-950/30">
                        <div class="grid gap-3">
                          <div class="grid gap-3 sm:grid-cols-[minmax(0,14rem)_minmax(0,12rem)_auto] sm:items-end">
                            <div>
                              <label class={LABEL_CLASS} for={`${row.id}-kind`}>{t('launcher.shareKind')}</label>
                              <select
                                id={`${row.id}-kind`}
                                class="select mt-1 w-full"
                                value={row.kind}
                                onChange={(e) => {
                                  const kind = e.currentTarget.value as ShareKind
                                  updateShareRows(
                                    shareRows().map((r) =>
                                      r.id === row.id
                                        ? { ...r, kind, mode: kind === 'output' ? 'rw' : kind === 'input' ? 'ro' : r.mode }
                                        : r,
                                    ),
                                  )
                                }}
                              >
                                <option value="share">{t('launcher.shareKindShare')}</option>
                                <option value="input">{t('launcher.shareKindInput')}</option>
                                <option value="output">{t('launcher.shareKindOutput')}</option>
                              </select>
                            </div>
                            <div>
                              <label class={LABEL_CLASS} for={`${row.id}-mode`}>{t('launcher.shareMode')}</label>
                              <select
                                id={`${row.id}-mode`}
                                class="select mt-1 w-full"
                                value={row.kind === 'input' ? 'ro' : row.kind === 'output' ? 'rw' : row.mode}
                                disabled={row.kind !== 'share'}
                                onChange={(e) =>
                                  updateShareRows(
                                    shareRows().map((r) =>
                                      r.id === row.id ? { ...r, mode: e.currentTarget.value as 'ro' | 'rw' } : r,
                                    ),
                                  )
                                }
                              >
                                <option value="rw">{t('launcher.shareRw')}</option>
                                <option value="ro">{t('launcher.shareRo')}</option>
                              </select>
                            </div>
                            <div class="sm:justify-self-end">
                              <button
                                type="button"
                                class="btn btn-framed btn-danger-hover gap-2"
                                aria-label={`${t('launcher.removePath')} ${row.path || row.kind}`}
                                onClick={() => setConfirmRemoveRowId(row.id)}
                              >
                                <Trash2 class="size-4 shrink-0" aria-hidden="true" />
                                {t('launcher.removePath')}
                              </button>
                            </div>
                          </div>

                          <div>
                            <div class="flex items-center justify-between gap-2">
                              <label class={LABEL_CLASS} for={`${row.id}-path`}>
                                {row.kind === 'output'
                                  ? t('launcher.output')
                                  : row.kind === 'input'
                                    ? t('launcher.inputs')
                                    : t('launcher.shareDir')}
                              </label>
                              <button type="button" class="btn btn-framed btn-xs gap-1" onClick={() => setBrowseRowId(row.id)}>
                                <FolderOpen class="size-3.5 shrink-0" aria-hidden="true" />
                                {t('launcher.browse')}
                              </button>
                            </div>
                            <input
                              id={`${row.id}-path`}
                              type="text"
                              class="input mt-1 w-full"
                              value={row.path}
                              onInput={(e) =>
                                updateShareRows(
                                  shareRows().map((r) => (r.id === row.id ? { ...r, path: e.currentTarget.value } : r)),
                                )
                              }
                            />
                            <p class="mt-1 text-xs leading-5 text-[#64666a] dark:text-neutral-400">
                              {row.kind === 'output'
                                ? t('launcher.outputHint')
                                : row.kind === 'input'
                                  ? t('launcher.inputsHint')
                                  : t('launcher.shareMode')}
                            </p>
                          </div>
                        </div>
                      </div>
                    )}
                  </For>
                </div>
              </Show>
              <div class="mt-3">
                <button type="button" class="btn btn-framed gap-2" onClick={() => updateShareRows([...shareRows(), newShareRow('share')])}>
                  {t('launcher.addPath')}
                </button>
              </div>
            </Group>
          </div>
        </div>

        <div
          role="tabpanel"
          id="launcher-panel-envpaths"
          aria-labelledby="launcher-tab-envpaths"
          hidden={activeTab() !== 'envpaths'}
          class="pt-3"
        >
          <div class="grid gap-4">
            <Group id="group-env" legend={t('launcher.groupEnv')}>
              <TextAreaField
                id="env-vars"
                label={t('launcher.envVars')}
                rows={4}
                value={form().envVars}
                error={err('envVars')}
                onInput={(value) => patch({ envVars: value })}
              />
              <TextAreaField
                id="env-files"
                label={t('launcher.envFiles')}
                rows={2}
                value={form().envFiles}
                onInput={(value) => patch({ envFiles: value })}
                onBrowse={() => setBrowseTarget('envFiles')}
              />
              <TextField
                id="workdir"
                label={t('launcher.workdir')}
                value={form().workdir}
                onInput={(value) => patch({ workdir: value })}
                onBrowse={() => setBrowseTarget('workdir')}
              />
            </Group>
          </div>
        </div>

        <div
          role="tabpanel"
          id="launcher-panel-resources"
          aria-labelledby="launcher-tab-resources"
          hidden={activeTab() !== 'resources'}
          class="pt-3"
        >
          <div class="grid gap-4 lg:grid-cols-2">
            <Group id="group-display" legend={t('launcher.groupDisplay')}>
              <ComboboxField
                id="resolution"
                label={t('launcher.resolution')}
                value={form().resolution}
                error={err('resolution')}
                presets={RESOLUTION_PRESETS}
                storageKey="resolution"
                onInput={(value) => patch({ resolution: value })}
              />
              <ComboboxField
                id="dpi"
                label={t('launcher.dpi')}
                value={form().dpi}
                presets={DPI_PRESETS}
                storageKey="dpi"
                onInput={(value) => patch({ dpi: value })}
              />
            </Group>

            <Group id="group-resources" legend={t('launcher.groupResources')}>
              <div class="grid gap-3 sm:grid-cols-2">
                <ComboboxField
                  id="shm-size"
                  label={t('launcher.shmSize')}
                  value={form().shmSize}
                  error={err('shmSize')}
                  presets={SHM_SIZE_PRESETS}
                  storageKey="shm-size"
                  onInput={(value) => patch({ shmSize: value })}
                />
                <ComboboxField
                  id="tmp-size"
                  label={t('launcher.tmpSize')}
                  value={form().tmpSize}
                  error={err('tmpSize')}
                  presets={TMP_SIZE_PRESETS}
                  storageKey="tmp-size"
                  onInput={(value) => patch({ tmpSize: value })}
                />
                <ComboboxField
                  id="memory"
                  label={t('launcher.memory')}
                  value={form().memory}
                  error={err('memory')}
                  presets={MEMORY_PRESETS}
                  storageKey="memory"
                  onInput={(value) => patch({ memory: value })}
                />
                <ComboboxField
                  id="cpus"
                  label={t('launcher.cpus')}
                  value={form().cpus}
                  presets={CPU_PRESETS}
                  storageKey="cpus"
                  onInput={(value) => patch({ cpus: value })}
                />
                <ComboboxField
                  id="pids-limit"
                  label={t('launcher.pidsLimit')}
                  value={form().pidsLimit}
                  error={err('pidsLimit')}
                  presets={PIDS_LIMIT_PRESETS}
                  storageKey="pids-limit"
                  onInput={(value) => patch({ pidsLimit: value })}
                />
              </div>
            </Group>

            <Group id="group-runtime" legend={t('launcher.groupRuntime')}>
              <div>
                <label for="image" class={LABEL_CLASS}>
                  {t('launcher.image')}
                </label>
                <div
                  class={`relative mt-1${imageOpen() ? ' combobox-open' : ''}`}
                  onFocusOut={(e) => {
                    const next = e.relatedTarget
                    if (!(next instanceof Node) || !e.currentTarget.contains(next)) setImageOpen(false)
                  }}
                >
                  <button
                    id="image"
                    type="button"
                    class="input flex w-full items-center justify-between gap-2 text-left"
                    aria-haspopup="listbox"
                    aria-expanded={imageOpen()}
                    onClick={() => setImageOpen((v) => !v)}
                    onKeyDown={(e) => {
                      if (e.key === 'Escape') {
                        e.preventDefault()
                        setImageOpen(false)
                      }
                    }}
                  >
                    <span class="truncate">
                      {form().image === ''
                        ? t('launcher.imageBuiltin')
                        : !images().some((img) => img.name === form().image)
                          ? `${form().image} (${t('launcher.imageMissing')})`
                          : form().image}
                    </span>
                    <svg class="size-4 shrink-0 text-[#64666a]" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true">
                      <path fill-rule="evenodd" d="M5.23 7.21a.75.75 0 011.06.02L10 11.168l3.71-3.938a.75.75 0 111.08 1.04l-4.25 4.5a.75.75 0 01-1.08 0l-4.25-4.5a.75.75 0 01.02-1.06z" clip-rule="evenodd" />
                    </svg>
                  </button>
                  <ul class="combobox-list" role="listbox" aria-labelledby="image">
                    <li
                      role="option"
                      aria-selected={form().image === ''}
                      class={`combobox-item${form().image === '' ? ' combobox-item-active' : ''}`}
                      onMouseDown={(e) => {
                        e.preventDefault()
                        patch({ image: '' })
                        setImageOpen(false)
                      }}
                    >
                      {t('launcher.imageBuiltin')}
                    </li>
                    <Show when={form().image !== '' && !images().some((img) => img.name === form().image)}>
                      <li
                        role="option"
                        aria-selected={true}
                        class="combobox-item combobox-item-active"
                        onMouseDown={(e) => {
                          e.preventDefault()
                          setImageOpen(false)
                        }}
                      >
                        {form().image} ({t('launcher.imageMissing')})
                      </li>
                    </Show>
                    <For each={images()}>
                      {(img) => (
                        <li
                          role="option"
                          aria-selected={form().image === img.name}
                          class={`combobox-item${form().image === img.name ? ' combobox-item-active' : ''}`}
                          onMouseDown={(e) => {
                            e.preventDefault()
                            patch({ image: img.name })
                            setImageOpen(false)
                          }}
                        >
                          {img.name}
                        </li>
                      )}
                    </For>
                  </ul>
                </div>
              </div>
              <ComboboxField
                id="docker-host"
                label={t('launcher.dockerHost')}
                value={form().dockerHost}
                presets={DOCKER_HOST_PRESETS}
                storageKey="docker-host"
                onInput={(value) => patch({ dockerHost: value })}
              />
              <ComboboxField
                id="runtime"
                label={t('launcher.runtime')}
                value={form().runtime}
                presets={RUNTIME_PRESETS}
                storageKey="runtime"
                onInput={(value) => patch({ runtime: value })}
              />
              <SelectField
                id="inner-sandbox"
                label={t('launcher.innerSandbox')}
                value={form().innerSandbox}
                options={INNER_SANDBOX_OPTIONS}
                onInput={(value) => patch({ innerSandbox: value })}
              />
            </Group>
          </div>
        </div>

        <div
          role="tabpanel"
          id="launcher-panel-options"
          aria-labelledby="launcher-tab-options"
          hidden={activeTab() !== 'options'}
          class="pt-4"
        >
          <div class="grid gap-4 lg:grid-cols-2">
            <Group id="group-devices" legend={t('launcher.groupDevices')}>
              <SelectField
                id="clipboard"
                label={t('launcher.clipboard')}
                value={form().clipboard}
                options={CLIPBOARD_OPTIONS}
                onInput={(value) => patch({ clipboard: value })}
              />
              <SelectField
                id="audio"
                label={t('launcher.audio')}
                value={form().audio}
                options={AUDIO_OPTIONS}
                onInput={(value) => patch({ audio: value })}
              />
              <CheckField
                id="gpu"
                label={t('launcher.gpu')}
                checked={form().gpu}
                onChange={(checked) => patch({ gpu: checked })}
              />
            </Group>

            <Group id="group-network" legend={t('launcher.groupNetwork')}>
              <div class="grid gap-3 sm:grid-cols-2">
                <ComboboxField
                  id="port"
                  label={t('launcher.port')}
                  value={form().port}
                  presets={PORT_PRESETS}
                  storageKey="port"
                  onInput={(value) => patch({ port: value })}
                />
                <ComboboxField
                  id="bind"
                  label={t('launcher.bind')}
                  value={form().bind}
                  presets={BIND_PRESETS}
                  storageKey="bind"
                  onInput={(value) => patch({ bind: value })}
                />
              </div>
            </Group>

            <Group id="group-identity" legend={t('launcher.groupIdentity')}>
              <TextField
                id="run-name"
                label={t('launcher.name')}
                value={form().name}
                onInput={(value) => patch({ name: value })}
              />
            </Group>

            <Group id="group-lifecycle" legend={t('launcher.groupLifecycle')}>
              <CheckField
                id="keep"
                label={t('launcher.keep')}
                checked={form().keep}
                onChange={(checked) => patch({ keep: checked })}
              />
              <CheckField
                id="keep-on-failure"
                label={t('launcher.keepOnFailure')}
                checked={form().keepOnFailure}
                onChange={(checked) => patch({ keepOnFailure: checked })}
              />
              <CheckField
                id="audit"
                label={t('launcher.audit')}
                checked={form().audit}
                onChange={(checked) => patch({ audit: checked })}
              />
              <CheckField
                id="monitor-network"
                label={t('launcher.monitorNetwork')}
                checked={form().monitor}
                onChange={(checked) => patch({ monitor: checked })}
              />
              <CheckField
                id="monitor-fs"
                label={t('launcher.monitorFs')}
                checked={form().monitorFs}
                hint={t('launcher.monitorFsHint')}
                onChange={(checked) => patch({ monitorFs: checked })}
              />
            </Group>
          </div>
        </div>

      </div>

      <div class="flex flex-col gap-4">
        <div class="flex flex-wrap items-center gap-2">
          <button
            type="button"
            class="btn btn-primary btn-primary-hover-outline gap-2"
            disabled={launching()}
            onClick={() => void onLaunch()}
          >
            <Rocket class="size-4" aria-hidden="true" />
            {t('launcher.launch')}
          </button>
        </div>

        <Show when={errors().length > 0}>
          <div
            data-testid="preview-errors"
            role="alert"
            class="rounded-xl border border-rose-200 bg-rose-50/80 p-4 text-sm dark:border-rose-900/60 dark:bg-rose-950/20"
          >
            <p class="font-semibold text-rose-800 dark:text-rose-200">{t('launcher.previewErrors')}</p>
            <ul class="mt-2 list-disc space-y-1 pl-5 text-rose-700 dark:text-rose-300">
              <For each={errors()}>{(error) => <li>{error}</li>}</For>
            </ul>
          </div>
        </Show>

        <Show when={warnings().length > 0}>
          <section
            data-testid="warnings-panel"
            aria-label={t('launcher.warningsTitle')}
            class="rounded-xl border border-amber-200 bg-amber-50/80 p-4 text-sm dark:border-amber-900/60 dark:bg-amber-950/20"
          >
            <h2 class="font-semibold text-amber-900 dark:text-amber-200">
              {t('launcher.warningsTitle')}
            </h2>
            <ul class="mt-2 list-disc space-y-1 pl-5 text-amber-800 dark:text-amber-300">
              <For each={warnings()}>{(warning) => <li>{warning}</li>}</For>
            </ul>
          </section>
        </Show>
      </div>
        </div>
      </div>

      <ConfirmDialog
        open={confirmDeleteConfig() !== null}
        title={t('launcher.deleteConfirmTitle')}
        message={t('launcher.deleteConfirmMessage', { name: confirmDeleteConfig() ?? '' })}
        confirmLabel={t('launcher.delete')}
        danger={true}
        onCancel={() => setConfirmDeleteConfig(null)}
        onConfirm={() => {
          const name = confirmDeleteConfig()
          setConfirmDeleteConfig(null)
          if (name) void deleteConfigByName(name)
        }}
      />

      <Show when={unsavedDialog() !== null}>
        <div class="fixed inset-0 z-50 flex items-center justify-center bg-black/50 p-4" onClick={(e) => { if (e.target === e.currentTarget) setUnsavedDialog(null) }}>
          <div role="dialog" aria-modal="true" aria-label={t('launcher.unsavedTitle')} class="w-full max-w-md rounded-lg border border-[#ebebec] bg-white p-4 shadow-lg dark:border-neutral-800 dark:bg-neutral-900">
            <h2 class="text-base font-semibold text-[#000000] dark:text-neutral-100">{t('launcher.unsavedTitle')}</h2>
            <p class="mt-2 text-sm text-[#3d4045] dark:text-neutral-400">{t('launcher.unsavedMessage')}</p>
            <div class="mt-4 flex flex-wrap justify-end gap-2">
              <button type="button" class="btn btn-sm" onClick={() => setUnsavedDialog(null)}>{t('launcher.cancel')}</button>
              <button type="button" class="btn btn-sm btn-error" onClick={() => void discardAndContinue()}>{t('launcher.discardAndContinue')}</button>
              <button type="button" class="btn btn-sm btn-primary" onClick={() => void saveAndContinue()}>{t('launcher.saveAndContinue')}</button>
            </div>
          </div>
        </div>
      </Show>

      <Show when={newConfigOpen()}>
        <div class="fixed inset-0 z-50 flex items-center justify-center bg-black/50 p-4" onClick={(e) => { if (e.target === e.currentTarget) setNewConfigOpen(false) }}>
          <div role="dialog" aria-modal="true" aria-label={newConfigMode() === 'save' ? t('launcher.saveConfig') : t('launcher.newConfigTitle')} class="w-full max-w-md rounded-lg border border-[#ebebec] bg-white p-4 shadow-lg dark:border-neutral-800 dark:bg-neutral-900">
            <h2 class="text-base font-semibold text-[#000000] dark:text-neutral-100">{newConfigMode() === 'save' ? t('launcher.saveConfig') : t('launcher.newConfigTitle')}</h2>
            <div class="mt-3">
              <TextField
                id="new-config-name"
                label={t('launcher.configName')}
                value={newConfigName()}
                error={translated(newConfigError())}
                onInput={(v) => { setNewConfigName(v); if (newConfigError()) setNewConfigError(undefined) }}
              />
            </div>
            <div class="mt-4 flex flex-wrap justify-end gap-2">
              <button type="button" class="btn btn-sm" onClick={() => setNewConfigOpen(false)}>{t('launcher.cancel')}</button>
              <button type="button" class="btn btn-sm btn-primary" onClick={() => void confirmNewConfig()}>{newConfigMode() === 'save' ? t('launcher.saveConfig') : t('launcher.create')}</button>
            </div>
          </div>
        </div>
      </Show>

      <Show when={renameOpen()}>
        <div class="fixed inset-0 z-50 flex items-center justify-center bg-black/50 p-4" onClick={(e) => { if (e.target === e.currentTarget) setRenameOpen(false) }}>
          <div role="dialog" aria-modal="true" aria-label={t('launcher.renameConfigTitle')} class="w-full max-w-md rounded-lg border border-[#ebebec] bg-white p-4 shadow-lg dark:border-neutral-800 dark:bg-neutral-900">
            <h2 class="text-base font-semibold text-[#000000] dark:text-neutral-100">{t('launcher.renameConfigTitle')}</h2>
            <div class="mt-3">
              <TextField
                id="rename-config-name"
                label={t('launcher.configName')}
                value={renameValue()}
                error={translated(renameError())}
                onInput={(v) => { setRenameValue(v); if (renameError()) setRenameError(undefined) }}
              />
            </div>
            <div class="mt-4 flex flex-wrap justify-end gap-2">
              <button type="button" class="btn btn-sm" onClick={() => setRenameOpen(false)}>{t('launcher.cancel')}</button>
              <button type="button" class="btn btn-sm btn-primary" onClick={() => void confirmRename()}>{t('launcher.rename')}</button>
            </div>
          </div>
        </div>
      </Show>

      <Show when={duplicateOpen()}>
        <div class="fixed inset-0 z-50 flex items-center justify-center bg-black/50 p-4" onClick={(e) => { if (e.target === e.currentTarget) setDuplicateOpen(false) }}>
          <div role="dialog" aria-modal="true" aria-label={t('launcher.duplicateConfigTitle')} class="w-full max-w-md rounded-lg border border-[#ebebec] bg-white p-4 shadow-lg dark:border-neutral-800 dark:bg-neutral-900">
            <h2 class="text-base font-semibold text-[#000000] dark:text-neutral-100">{t('launcher.duplicateConfigTitle')}</h2>
            <div class="mt-3">
              <TextField
                id="duplicate-config-name"
                label={t('launcher.configName')}
                value={duplicateValue()}
                error={translated(duplicateError())}
                onInput={(v) => { setDuplicateValue(v); if (duplicateError()) setDuplicateError(undefined) }}
              />
            </div>
            <div class="mt-4 flex flex-wrap justify-end gap-2">
              <button type="button" class="btn btn-sm" onClick={() => setDuplicateOpen(false)}>{t('launcher.cancel')}</button>
              <button type="button" class="btn btn-sm btn-primary" onClick={() => void confirmDuplicate()}>{t('launcher.duplicate')}</button>
            </div>
          </div>
        </div>
      </Show>
      <ConfirmDialog
        open={confirmRemoveRowId() !== null}
        title={t('launcher.removeConfirmTitle')}
        message={t('launcher.removeConfirmMessage')}
        confirmLabel={t('launcher.removePath')}
        danger={true}
        onCancel={() => setConfirmRemoveRowId(null)}
        onConfirm={() => {
          const id = confirmRemoveRowId()
          if (id) updateShareRows(shareRows().filter((r) => r.id !== id))
          setConfirmRemoveRowId(null)
        }}
      />

      <Show
        when={(() => {
          const target = browseTarget()
          if (target) return browseConfig(target)
          const rowId = browseRowId()
          if (!rowId) return null
          const row = shareRows().find((r) => r.id === rowId)
          return row ? browseRowConfig(row) : null
        })()}
      >
        {(cfg) => (
          <FileExplorerModal
            open={true}
            mode={cfg().mode}
            title={cfg().title}
            initialPath={cfg().initialPath}
            onSelect={onBrowseSelect}
            onClose={() => {
              setBrowseTarget(null)
              setBrowseRowId(null)
            }}
          />
        )}
      </Show>

      <Show when={monitorView()}>
        {(view) => (
          <div
            class="fixed inset-0 z-50 flex items-center justify-center bg-black/50 p-4"
            onClick={(event) => {
              if (event.target === event.currentTarget) closeMonitorView()
            }}
          >
            <div
              role="dialog"
              aria-modal="true"
              aria-label={view().title}
              data-testid="monitor-modal"
              class="flex max-h-[85vh] w-full max-w-4xl flex-col gap-3 rounded-lg border border-[#ebebec] bg-white p-4 shadow-lg font-sans dark:border-neutral-800 dark:bg-neutral-900"
            >
              <div class="flex items-center justify-between gap-3">
                <h2 class="text-base font-semibold">{view().title}</h2>
                <button type="button" class="btn btn-sm" aria-label={t('sessions.close')} onClick={closeMonitorView}>
                  {t('sessions.close')}
                </button>
              </div>
              <Show when={view().loading}>
                <p class="text-sm text-[#3d4045] dark:text-neutral-400">{t('launcher.monitorLoading')}</p>
              </Show>
              <Show when={view().notFound}>
                <p class="text-sm text-[#3d4045] dark:text-neutral-400">{t('launcher.monitorNoReport')}</p>
              </Show>
              <Show when={view().report}>
                {(report) => {
                  const rid = view().runId ?? runState()?.id
                  return (
                    <MonitorReportView
                      report={report()}
                      rawLinks={rid ? {
                        events: `/api/runs/${encodePathSegment(rid)}/monitor/raw/events.jsonl`,
                        fsTrace: `/api/runs/${encodePathSegment(rid)}/monitor/raw/fs.trace`,
                        report: `/api/runs/${encodePathSegment(rid)}/monitor/raw/monitor-report.json`,
                      } : undefined}
                    />
                  )
                }}
              </Show>
            </div>
          </div>
        )}
      </Show>
    </section>
  )
}
