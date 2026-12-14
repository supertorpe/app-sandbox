import type { JSX } from 'solid-js'
import { For, Show, createSignal, onMount } from 'solid-js'
import { t } from '../i18n/index'

export interface ComboboxFieldProps {
  id: string
  label: string
  value: string
  error?: string
  hint?: string
  presets: string[] // suggested values; empty string allowed as "(default)" option when passed
  placeholder?: string
  allowEmpty?: boolean
  storageKey: string // localStorage key suffix
  onInput: (value: string) => void
}

const LABEL_CLASS = 'block text-sm font-medium text-[#3d4045] dark:text-neutral-300'
const CONTROL_CLASS = 'input mt-1 w-full'
const MAX_CUSTOM = 10

function storageKeyFor(suffix: string): string {
  return `app-sandbox.custom.${suffix}`
}

function loadCustom(key: string): string[] {
  try {
    const raw = localStorage.getItem(key)
    if (!raw) return []
    const parsed = JSON.parse(raw)
    if (!Array.isArray(parsed)) return []
    return parsed.filter((v): v is string => typeof v === 'string' && v !== '')
  } catch {
    return []
  }
}

function saveCustom(key: string, values: string[]): void {
  try {
    localStorage.setItem(key, JSON.stringify(values.slice(0, MAX_CUSTOM)))
  } catch {
    // Ignore storage errors (quota, disabled, etc.)
  }
}

function mergeOptions(presets: string[], custom: string[]): string[] {
  const seen = new Set<string>()
  const out: string[] = []
  for (const v of [...presets, ...custom]) {
    if (seen.has(v)) continue
    seen.add(v)
    out.push(v)
  }
  return out
}

export default function ComboboxField(props: ComboboxFieldProps): JSX.Element {
  const [customValues, setCustomValues] = createSignal<string[]>([])

  onMount(() => {
    setCustomValues(loadCustom(storageKeyFor(props.storageKey)))
  })

  const options = () => mergeOptions(props.presets, customValues())

  function persistIfCustom(value: string): void {
    const trimmed = value
    if (trimmed === '' && !props.allowEmpty) return
    if (trimmed === '') return
    // Don't persist values that are already in presets.
    if (props.presets.includes(trimmed)) return
    const key = storageKeyFor(props.storageKey)
    const existing = loadCustom(key)
    if (existing.includes(trimmed)) {
      // Still refresh signal in case it was out of sync.
      setCustomValues(existing)
      return
    }
    const next = [trimmed, ...existing].slice(0, MAX_CUSTOM)
    saveCustom(key, next)
    setCustomValues(next)
  }

  const listId = () => `${props.id}-list`

  return (
    <div>
      <label for={props.id} class={LABEL_CLASS}>
        {props.label}
      </label>
      <input
        id={props.id}
        list={listId()}
        type="text"
        value={props.value}
        placeholder={props.placeholder}
        class={`${CONTROL_CLASS}${props.error ? ' input-error' : ''}`}
        aria-invalid={props.error ? true : undefined}
        aria-describedby={props.error ? `${props.id}-error` : props.hint ? `${props.id}-hint` : undefined}
        onInput={(event) => props.onInput(event.currentTarget.value)}
        onBlur={(event) => persistIfCustom(event.currentTarget.value)}
        onChange={(event) => persistIfCustom(event.currentTarget.value)}
      />
      <datalist id={listId()}>
        <For each={options()}>
          {(option) => <option value={option}>{option === '' ? t('launcher.defaultValue') : option}</option>}
        </For>
      </datalist>
      <Show when={props.hint}>
        <p id={`${props.id}-hint`} class="mt-1 text-xs text-[#64666a] dark:text-neutral-400">
          {props.hint}
        </p>
      </Show>
      <Show when={props.error}>
        <p id={`${props.id}-error`} class="mt-1 text-xs text-rose-600 dark:text-rose-400">
          {props.error}
        </p>
      </Show>
    </div>
  )
}
