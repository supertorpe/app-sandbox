/**
 * Launcher form model: a flat, stringly-typed `LaunchForm` the page binds to
 * (plain signals, no form library) plus its mappings onto the wire formats:
 *
 * - `toRunSpec` → `domain.RunSpec` JSON (exact snake_case keys, the body of
 *   POST /api/runs and POST /api/runs/preview);
 * - `toNamedConfig` / `fromConfig` → `config.NamedConfig` JSON (Go field
 *   names — the struct has no json tags — with RunSpec's snake_case keys
 *   underneath, the body of PUT/GET /api/configs/:name).
 *
 * `validateLaunchForm` mirrors the server's top validation rules for instant
 * per-field feedback (resolution, size, env key, required app path). It
 * returns i18n keys, not sentences. The server stays the authority: errors
 * from preview/launch render verbatim wherever they surface.
 *
 * `applyPreset` ports RunSpec::apply_preset for selection-time use — the
 * dashboard's GUI-parity equivalent of the Rust GUI's apply-at-selection
 * behavior (the server never applies presets for API launches).
 */

export interface LaunchForm {
  /** RunSpec `name` (container name); the config picker name lives in the page. */
  name: string
  description: string
  shellMode: boolean
  appPath: string
  /** Newline-separated → `app_args`. */
  appArgs: string
  shareDir: string
  shareMode: string
  /** Newline-separated → `inputs`. */
  inputs: string
  output: string
  profile: string
  /** Image profile name; `""` = built-in default. */
  image: string
  dockerHost: string
  resolution: string
  dpi: string
  shmSize: string
  tmpSize: string
  memory: string
  cpus: string
  pidsLimit: string
  runtime: string
  innerSandbox: string
  /** Newline-separated `KEY=VALUE` → `env_vars`. */
  envVars: string
  /** Newline-separated → `env_files`. */
  envFiles: string
  workdir: string
  clipboard: string
  audio: string
  gpu: boolean
  port: string
  bind: string
  preset: string
  keep: boolean
  keepOnFailure: boolean
  audit: boolean
  monitor: boolean
  monitorFs: boolean
}

/** The form as shipped when the page opens — mirrors DefaultRunSpec(). */
export const DEFAULT_FORM: LaunchForm = {
  name: '',
  description: '',
  shellMode: false,
  appPath: '',
  appArgs: '',
  shareDir: '',
  shareMode: 'rw',
  inputs: '',
  output: '',
  profile: '',
  image: '',
  dockerHost: '',
  resolution: '1280x800x24',
  dpi: '',
  shmSize: '512m',
  tmpSize: '1g',
  memory: '',
  cpus: '',
  pidsLimit: '512',
  runtime: '',
  innerSandbox: 'none',
  envVars: '',
  envFiles: '',
  workdir: '',
  clipboard: 'on',
  audio: 'none',
  gpu: false,
  port: '',
  bind: '127.0.0.1',
  preset: '',
  keep: false,
  keepOnFailure: true,
  audit: true,
  monitor: true,
  monitorFs: false,
}

/** Common preset options for combobox fields. Empty string means "default/none" where applicable. */
export const RESOLUTION_PRESETS = ['1280x800x24', '1280x720x24', '1366x768x24', '1600x900x24', '1920x1080x24', '2560x1440x24']
export const BIND_PRESETS = ['127.0.0.1', '0.0.0.0']
export const PROFILE_PRESETS = ['']
export const RUNTIME_PRESETS = ['', 'podman', 'docker', 'kata']
export const DOCKER_HOST_PRESETS = ['', 'unix:///var/run/docker.sock', 'unix:///run/docker-kata.sock']
export const SHM_SIZE_PRESETS = ['256m', '512m', '1g', '2g']
export const TMP_SIZE_PRESETS = ['512m', '1g', '2g', '4g', '8g']
export const MEMORY_PRESETS = ['', '1g', '2g', '4g', '8g']
export const CPU_PRESETS = ['', '1', '2', '4', '8']
export const PIDS_LIMIT_PRESETS = ['256', '512', '1024', '2048']
export const DPI_PRESETS = ['', '96', '120', '144', '192']
export const PORT_PRESETS = ['', '6080', '8080', '8443']

/** ExplicitFlags JSON — the client always sends all-false: the Rust GUI's
 * explicit flags are all false too, so presets apply unconditionally
 * (see `applyPreset`, applied at selection time, never at launch). */
export interface ExplicitFlagsJson {
  shell_mode: boolean
  shm_size: boolean
  tmp_size: boolean
  memory: boolean
  pids_limit: boolean
  keep: boolean
  keep_on_failure: boolean
  audit: boolean
  monitor: boolean
  monitor_fs: boolean
}

/** domain.RunSpec on the wire: snake_case keys, pointers → null, slices → []|null. */
export interface RunSpecJson {
  shell_mode: boolean
  monitor: boolean
  monitor_fs: boolean
  share_dir: string | null
  share_mode: string
  inputs: string[] | null
  output: string | null
  profile: string | null
  image: string | null
  docker_host: string | null
  resolution: string
  dpi: string | null
  shm_size: string
  tmp_size: string
  memory: string | null
  cpus: string | null
  pids_limit: number
  env_vars: string[] | null
  env_files: string[] | null
  workdir: string | null
  runtime: string | null
  inner_sandbox: string
  preset: string | null
  keep: boolean
  keep_on_failure: boolean
  audit: boolean
  audit_report: string | null
  clipboard: string
  audio: string
  gpu: boolean
  verbose: boolean
  diagnose: boolean
  port: number | null
  bind: string
  name: string | null
  build: boolean
  app_path: string | null
  app_args: string[] | null
  explicit: ExplicitFlagsJson
}

/** config.ConfigTarget — toml tags only, so JSON uses the Go field names. */
export interface ConfigTargetJson {
  Kind: string
  Path: string
  Args: string[] | null
}

/** config.ConfigEnv — toml tags only → Go field names. */
export interface ConfigEnvJson {
  Vars: Record<string, string> | null
  Files: string[] | null
}

/** config.NamedConfig — toml tags only → Go field names, Options keeps RunSpec keys. */
export interface NamedConfigJson {
  Version: number
  Name: string
  Description: string | null
  Target: ConfigTargetJson
  Options: RunSpecJson
  Env: ConfigEnvJson
}

/** Server redaction placeholder and the masked value the form displays. */
const REDACTED = '<redacted>'
const MASK = '••••'

/** Split a newline list: trimmed, blank lines dropped. */
function lines(text: string): string[] {
  return text
    .split('\n')
    .map((line) => line.trim())
    .filter((line) => line !== '')
}

/** Empty optional string → null (the Go pointer shape). */
function optional(text: string): string | null {
  const trimmed = text.trim()
  return trimmed === '' ? null : trimmed
}

function parseIntOrNull(text: string): number | null {
  const value = Number.parseInt(text, 10)
  return Number.isNaN(value) ? null : value
}

/** Form → domain.RunSpec JSON: every key present, defaults from DefaultRunSpec. */
export function toRunSpec(form: LaunchForm): RunSpecJson {
  return {
    shell_mode: form.shellMode,
    monitor: form.monitor,
    monitor_fs: form.monitorFs,
    share_dir: optional(form.shareDir),
    share_mode: form.shareMode,
    inputs: lines(form.inputs),
    output: optional(form.output),
    profile: optional(form.profile),
    image: optional(form.image),
    docker_host: optional(form.dockerHost),
    resolution: form.resolution,
    dpi: optional(form.dpi),
    shm_size: form.shmSize,
    tmp_size: form.tmpSize,
    memory: optional(form.memory),
    cpus: optional(form.cpus),
    pids_limit: parseIntOrNull(form.pidsLimit) ?? 0,
    env_vars: lines(form.envVars),
    env_files: lines(form.envFiles),
    workdir: optional(form.workdir),
    runtime: optional(form.runtime),
    inner_sandbox: form.innerSandbox,
    preset: optional(form.preset),
    keep: form.keep,
    keep_on_failure: form.keepOnFailure,
    audit: form.audit,
    audit_report: null,
    clipboard: form.clipboard,
    audio: form.audio,
    gpu: form.gpu,
    verbose: false,
    diagnose: false,
    port: parseIntOrNull(form.port),
    bind: form.bind,
    name: optional(form.name),
    build: false,
    app_path: form.shellMode ? null : optional(form.appPath),
    app_args: form.shellMode ? [] : lines(form.appArgs),
    explicit: {
      shell_mode: false,
      shm_size: false,
      tmp_size: false,
      memory: false,
      pids_limit: false,
      keep: false,
      keep_on_failure: false,
      audit: false,
      monitor: false,
      monitor_fs: false,
    },
  }
}

// ---------------------------------------------------------------------------
// Presets — port of RunSpec::apply_preset (src/domain/run_spec.rs), applied
// at SELECTION time exactly like the Rust GUI's LauncherModel::apply_preset:
// the GUI's explicit flags are all false (same as our serialized JSON), so
// the table applies unconditionally. Effects are written into the visible
// form once; they are never re-applied at launch, so later user edits win.
// ---------------------------------------------------------------------------

/**
 * Apply `preset`'s effects to the form (setting `preset` itself as
 * provenance). Unknown or empty presets only set the provenance value —
 * clearing never reverts previously applied effects, matching Rust.
 */
export function applyPreset(form: LaunchForm, preset: string): LaunchForm {
  switch (preset) {
    case 'inspect':
      return {
        ...form,
        preset,
        keepOnFailure: true,
        pidsLimit: '256',
        memory: '2g',
        shmSize: '512m',
        audit: true,
      }
    case 'shell':
      return { ...form, preset, shellMode: true, keepOnFailure: true, shmSize: '512m' }
    case 'trusted':
      return { ...form, preset, shmSize: '1g' }
    default:
      return { ...form, preset }
  }
}

// ---------------------------------------------------------------------------
// Client-side validation (top server rules only; per-field i18n keys)
// ---------------------------------------------------------------------------

/** Mirrors domain.validateResolution's shape check (depth 8|16|24|32). */
const RESOLUTION_RE = /^\d+x\d+x(8|16|24|32)$/
/** Mirrors domain.sizeRe. */
const SIZE_RE = /^\d+([kKmMgG]|[kKmMgG][bB])?$/
/** Mirrors domain.envKeyRe. */
const ENV_KEY_RE = /^[A-Za-z_][A-Za-z0-9_]*$/

export type LaunchFormErrors = Partial<Record<keyof LaunchForm, string>>

export function validateLaunchForm(form: LaunchForm): LaunchFormErrors {
  const errors: LaunchFormErrors = {}
  if (!RESOLUTION_RE.test(form.resolution)) {
    errors.resolution = 'launcher.errResolution'
  }
  if (!SIZE_RE.test(form.shmSize)) {
    errors.shmSize = 'launcher.errSize'
  }
  if (!SIZE_RE.test(form.tmpSize)) {
    errors.tmpSize = 'launcher.errSize'
  }
  if (form.memory.trim() !== '' && !SIZE_RE.test(form.memory)) {
    errors.memory = 'launcher.errSize'
  }
  for (const line of lines(form.envVars)) {
    const eq = line.indexOf('=')
    const key = eq === -1 ? line : line.slice(0, eq)
    if (!ENV_KEY_RE.test(key)) {
      errors.envVars = 'launcher.errEnvKey'
      break
    }
  }
  // A negative limit would reach docker as "no --pids-limit at all"
  // (runargs.go only emits it when > 0) — the guardrail would vanish.
  const pids = Number.parseInt(form.pidsLimit, 10)
  if (!Number.isNaN(pids) && pids < 0) {
    errors.pidsLimit = 'launcher.errPidsLimit'
  }
  if (!form.shellMode && form.appPath.trim() === '') {
    errors.appPath = 'launcher.errAppPath'
  }
  return errors
}

// ---------------------------------------------------------------------------
// Secret masking (the API redacts env values unless ?reveal=1)
// ---------------------------------------------------------------------------

/** Replace `<redacted>` values with `••••` for display. Untouched otherwise. */
export function maskEnvVars(text: string): string {
  return lines(text)
    .map((line) => {
      const eq = line.indexOf('=')
      if (eq === -1) return line
      return line.slice(eq + 1) === REDACTED ? `${line.slice(0, eq)}=${MASK}` : line
    })
    .join('\n')
}

/** True when any line still carries a masked value (reveal never happened). */
export function hasMaskedSecrets(text: string): boolean {
  return lines(text).some((line) => {
    const eq = line.indexOf('=')
    return eq !== -1 && line.slice(eq + 1) === MASK
  })
}

// ---------------------------------------------------------------------------
// Named-config mapping (load fills the form; save-as/rename compose the PUT)
// ---------------------------------------------------------------------------

/**
 * RunSpec-shaped object → form. Maps the RunSpec fields the same way
 * `fromConfig` maps `Options` (defaults, null-handling, list joining).
 * Secret-bearing fields (`env_vars`) are intentionally ignored so a prefill
 * payload can never populate secrets.
 */
export function fromRunSpec(spec: Partial<RunSpecJson>): LaunchForm {
  const shellMode = spec.shell_mode ?? false
  return {
    name: spec.name ?? '',
    description: '',
    shellMode,
    appPath: shellMode ? '' : (spec.app_path ?? ''),
    appArgs: (spec.app_args ?? []).join('\n'),
    shareDir: spec.share_dir ?? '',
    shareMode: spec.share_mode || 'rw',
    inputs: (spec.inputs ?? []).join('\n'),
    output: spec.output ?? '',
    profile: spec.profile ?? '',
    image: (spec.image ?? '').trim(),
    dockerHost: (spec.docker_host ?? '').trim(),
    resolution: spec.resolution || '1280x800x24',
    dpi: spec.dpi ?? '',
    shmSize: spec.shm_size || '512m',
    tmpSize: spec.tmp_size || '1g',
    memory: spec.memory ?? '',
    cpus: spec.cpus ?? '',
    pidsLimit: spec.pids_limit === undefined ? '512' : String(spec.pids_limit),
    runtime: spec.runtime ?? '',
    innerSandbox: spec.inner_sandbox || 'none',
    envVars: '',
    envFiles: (spec.env_files ?? []).join('\n'),
    workdir: spec.workdir ?? '',
    clipboard: spec.clipboard || 'on',
    audio: spec.audio || 'none',
    gpu: spec.gpu ?? false,
    port: spec.port === null || spec.port === undefined ? '' : String(spec.port),
    bind: spec.bind || '127.0.0.1',
    preset: spec.preset ?? '',
    keep: spec.keep ?? false,
    keepOnFailure: spec.keep_on_failure ?? false,
    audit: spec.audit ?? false,
    monitor: spec.monitor ?? true,
    monitorFs: spec.monitor_fs ?? false,
  }
}

/**
 * NamedConfig JSON → form. Target carries the app identity (the config's
 * launch semantics); Options carries the RunSpec fields; Env's map comes
 * first so a key appearing in both places yields one line — the same merge
 * the Rust GUI's `from_config` performs. Redacted values are masked for
 * display; `?reveal=1` reads come back real and pass through untouched.
 */
export function fromConfig(cfg: NamedConfigJson): LaunchForm {
  const options = cfg.Options
  const base = fromRunSpec(options)
  const shellMode = cfg.Target.Kind === 'shell'
  const pairs: string[] = []
  const seen = new Set<string>()
  for (const [key, value] of Object.entries(cfg.Env.Vars ?? {})) {
    pairs.push(`${key}=${value}`)
    seen.add(key)
  }
  for (const entry of options.env_vars ?? []) {
    const eq = entry.indexOf('=')
    const key = eq === -1 ? entry : entry.slice(0, eq)
    if (!seen.has(key)) {
      pairs.push(entry)
      seen.add(key)
    }
  }
  return {
    ...base,
    description: cfg.Description ?? '',
    shellMode,
    appPath: shellMode ? '' : (cfg.Target.Path ?? ''),
    appArgs: (cfg.Target.Args ?? []).join('\n'),
    envVars: maskEnvVars(pairs.join('\n')),
    envFiles: (cfg.Env.Files ?? options.env_files ?? []).join('\n'),
  }
}

/**
 * Form → NamedConfig JSON for PUT /api/configs/:name (Save As and Rename
 * both go through here; Rename additionally DELETEs the old name). Env vars
 * land in both places the Rust GUI writes them — `Env.Vars` (map) and
 * `Options.EnvVars` (list) — so redaction and LaunchSpec's merge behave the
 * same as on the CLI.
 */
export function toNamedConfig(configName: string, form: LaunchForm): NamedConfigJson {
  const vars: Record<string, string> = {}
  for (const line of lines(form.envVars)) {
    const eq = line.indexOf('=')
    if (eq > 0) vars[line.slice(0, eq)] = line.slice(eq + 1)
  }
  return {
    Version: 1,
    Name: configName,
    Description: form.description === '' ? null : form.description,
    Target: {
      Kind: form.shellMode ? 'shell' : 'app',
      Path: form.shellMode ? '' : form.appPath.trim(),
      Args: lines(form.appArgs),
    },
    Options: toRunSpec(form),
    Env: { Vars: vars, Files: lines(form.envFiles) },
  }
}
