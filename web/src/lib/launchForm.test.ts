import { describe, expect, it } from 'vitest'
import {
  DEFAULT_FORM,
  applyPreset,
  fromConfig,
  fromRunSpec,
  hasMaskedSecrets,
  maskEnvVars,
  toNamedConfig,
  toRunSpec,
  validateLaunchForm,
  type LaunchForm,
  type NamedConfigJson,
} from './launchForm'

/** A form with every field filled with distinctive, valid values. */
const FULL: LaunchForm = {
  ...DEFAULT_FORM,
  name: 'demo-run',
  description: 'demo config',
  appPath: '/opt/apps/Demo.AppImage',
  appArgs: '--flag\nvalue',
  shareDir: '/home/u/share',
  shareMode: 'ro',
  inputs: '/tmp/a.txt\n/tmp/b.txt',
  output: '/tmp/out',
  profile: 'myprofile',
  image: 'my-image',
  resolution: '1920x1080x32',
  dpi: '120',
  shmSize: '1g',
  tmpSize: '4g',
  memory: '2g',
  cpus: '2.5',
  pidsLimit: '256',
  runtime: 'runc',
  innerSandbox: 'nono',
  envVars: 'FOO=bar\nBAZ=qux',
  envFiles: '/home/u/.env',
  workdir: '/work',
  clipboard: 'off',
  audio: 'pulse',
  gpu: true,
  port: '6081',
  bind: '0.0.0.0',
  preset: 'inspect',
  keep: true,
  keepOnFailure: true,
  audit: true,
  monitor: true,
  monitorFs: false,
}

describe('toRunSpec', () => {
  it('serializes a filled form to the exact RunSpec JSON', () => {
    expect(toRunSpec(FULL)).toEqual({
      shell_mode: false,
      monitor: true,
      monitor_fs: false,
      share_dir: '/home/u/share',
      share_mode: 'ro',
      inputs: ['/tmp/a.txt', '/tmp/b.txt'],
      output: '/tmp/out',
      profile: 'myprofile',
      image: 'my-image',
      docker_host: null,
      resolution: '1920x1080x32',
      dpi: '120',
      shm_size: '1g',
      tmp_size: '4g',
      memory: '2g',
      cpus: '2.5',
      pids_limit: 256,
      env_vars: ['FOO=bar', 'BAZ=qux'],
      env_files: ['/home/u/.env'],
      workdir: '/work',
      runtime: 'runc',
      inner_sandbox: 'nono',
      preset: 'inspect',
      keep: true,
      keep_on_failure: true,
      audit: true,
      audit_report: null,
      clipboard: 'off',
      audio: 'pulse',
      gpu: true,
      verbose: false,
      diagnose: false,
      port: 6081,
      bind: '0.0.0.0',
      name: 'demo-run',
      build: false,
      app_path: '/opt/apps/Demo.AppImage',
      app_args: ['--flag', 'value'],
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
    })
  })

  it('maps empty optionals to null and keeps the server defaults', () => {
    expect(toRunSpec(DEFAULT_FORM)).toEqual({
      shell_mode: false,
      monitor: true,
      monitor_fs: false,
      share_dir: null,
      share_mode: 'rw',
      inputs: [],
      output: null,
      profile: null,
      image: null,
      docker_host: null,
      resolution: '1280x800x24',
      dpi: null,
      shm_size: '512m',
      tmp_size: '1g',
      memory: null,
      cpus: null,
      pids_limit: 512,
      env_vars: [],
      env_files: [],
      workdir: null,
      runtime: null,
      inner_sandbox: 'none',
      preset: null,
      keep: false,
      keep_on_failure: true,
      audit: true,
      audit_report: null,
      clipboard: 'on',
      audio: 'none',
      gpu: false,
      verbose: false,
      diagnose: false,
      port: null,
      bind: '127.0.0.1',
      name: null,
      build: false,
      app_path: null,
      app_args: [],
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
    })
  })

  it('drops app path and args in shell mode', () => {
    const spec = toRunSpec({ ...DEFAULT_FORM, shellMode: true, appPath: '/bin/sh', appArgs: 'x' })
    expect(spec.shell_mode).toBe(true)
    expect(spec.app_path).toBeNull()
    expect(spec.app_args).toEqual([])
  })
})

describe('validateLaunchForm', () => {
  it('accepts a form with a valid app path', () => {
    expect(validateLaunchForm({ ...DEFAULT_FORM, appPath: '/bin/true' })).toEqual({})
  })

  it('flags a malformed resolution', () => {
    expect(validateLaunchForm({ ...FULL, resolution: '1920x1080' })).toEqual({
      resolution: 'launcher.errResolution',
    })
  })

  it('flags bad size strings on shm_size and memory', () => {
    expect(validateLaunchForm({ ...FULL, shmSize: '2g!' })).toEqual({
      shmSize: 'launcher.errSize',
    })
    expect(validateLaunchForm({ ...FULL, tmpSize: '2g!' })).toEqual({
      tmpSize: 'launcher.errSize',
    })
    expect(validateLaunchForm({ ...FULL, memory: '2g!' })).toEqual({
      memory: 'launcher.errSize',
    })
  })

  it('flags a bad env key', () => {
    expect(validateLaunchForm({ ...FULL, envVars: '1A=b' })).toEqual({
      envVars: 'launcher.errEnvKey',
    })
  })

  // A negative pids limit would reach docker as "no --pids-limit at all"
  // (runargs only emits it when > 0), silently dropping the guardrail.
  it('flags a negative pids limit', () => {
    expect(validateLaunchForm({ ...FULL, pidsLimit: '-5' })).toEqual({
      pidsLimit: 'launcher.errPidsLimit',
    })
    expect(validateLaunchForm({ ...FULL, pidsLimit: '256' })).toEqual({})
  })

  it('requires an app path unless shell mode is on', () => {
    expect(validateLaunchForm({ ...FULL, appPath: '   ' })).toEqual({
      appPath: 'launcher.errAppPath',
    })
    expect(validateLaunchForm({ ...FULL, shellMode: true, appPath: '' })).toEqual({})
  })
})

describe('applyPreset (port of RunSpec::apply_preset, GUI parity)', () => {
  it('applies the inspect table at selection', () => {
    expect(applyPreset(DEFAULT_FORM, 'inspect')).toEqual({
      ...DEFAULT_FORM,
      preset: 'inspect',
      keepOnFailure: true,
      pidsLimit: '256',
      memory: '2g',
      shmSize: '512m',
      audit: true,
    })
  })

  it('applies the shell table at selection', () => {
    expect(applyPreset(DEFAULT_FORM, 'shell')).toEqual({
      ...DEFAULT_FORM,
      preset: 'shell',
      shellMode: true,
      keepOnFailure: true,
      shmSize: '512m',
    })
  })

  it('applies the trusted table at selection', () => {
    expect(applyPreset(DEFAULT_FORM, 'trusted')).toEqual({
      ...DEFAULT_FORM,
      preset: 'trusted',
      shmSize: '1g',
    })
  })

  it('is a no-op for an unknown or cleared preset — no revert', () => {
    expect(applyPreset(DEFAULT_FORM, '')).toEqual(DEFAULT_FORM)
    expect(applyPreset(DEFAULT_FORM, 'mystery')).toEqual({
      ...DEFAULT_FORM,
      preset: 'mystery',
    })
  })

  it('never re-applies during serialization — user edits survive', () => {
    const edited = applyPreset(DEFAULT_FORM, 'inspect')
    const spec = toRunSpec({ ...edited, memory: '4g' })
    expect(spec).toMatchObject({
      preset: 'inspect',
      pids_limit: 256,
      shm_size: '512m',
      keep_on_failure: true,
      audit: true,
      memory: '4g',
    })
  })
})



describe('monitor fields', () => {
  it('defaults monitor on and monitorFs off', () => {
    expect(DEFAULT_FORM.monitor).toBe(true)
    expect(DEFAULT_FORM.monitorFs).toBe(false)
  })

  it('maps monitor flags to RunSpec JSON', () => {
    const spec = toRunSpec({ ...DEFAULT_FORM, monitor: false, monitorFs: true })
    expect(spec.monitor).toBe(false)
    expect(spec.monitor_fs).toBe(true)
  })

  it('defaults missing monitor fields when loading old config/spec (monitor on, monitorFs off)', () => {
    const oldSpec = toRunSpec(DEFAULT_FORM) as unknown as Record<string, unknown>
    delete oldSpec.monitor
    delete oldSpec.monitor_fs
    const form = fromRunSpec(oldSpec as Partial<import('./launchForm').RunSpecJson>)
    expect(form.monitor).toBe(true)
    expect(form.monitorFs).toBe(false)
  })
})

describe('image field', () => {
  it('maps image: empty/whitespace to null, trimmed value to string in toRunSpec', () => {
    expect(toRunSpec({ ...FULL, image: '' }).image).toBeNull()
    expect(toRunSpec({ ...FULL, image: '   ' }).image).toBeNull()
    expect(toRunSpec({ ...FULL, image: '  my-img  ' }).image).toBe('my-img')
  })

  it('round-trips image through toRunSpec/fromRunSpec', () => {
    const spec = toRunSpec({ ...FULL, image: 'custom:v1' })
    expect(spec.image).toBe('custom:v1')
    const form = fromRunSpec(spec)
    expect(form.image).toBe('custom:v1')
  })

  it('normalizes missing/empty/whitespace image to empty string in fromRunSpec', () => {
    expect(fromRunSpec({ ...toRunSpec(FULL), image: null }).image).toBe('')
    expect(fromRunSpec({ ...toRunSpec(FULL), image: undefined }).image).toBe('')
    expect(fromRunSpec({ ...toRunSpec(FULL), image: '   ' }).image).toBe('')
  })

  it('round-trips image through config', () => {
    const cfg = toNamedConfig('img-test', { ...FULL, image: 'my-image' })
    expect(cfg.Options.image).toBe('my-image')
    const form = fromConfig(cfg)
    expect(form.image).toBe('my-image')
  })

  it('normalizes whitespace image from config to empty string', () => {
    const cfg = toNamedConfig('img-test', { ...FULL, image: '  ' })
    expect(cfg.Options.image).toBeNull()
    const form = fromConfig({ ...cfg, Options: { ...cfg.Options, image: '   ' } as NamedConfigJson['Options'] })
    expect(form.image).toBe('')
  })
})

describe('config mapping', () => {
  it('fills the form from a named config', () => {
    const cfg: NamedConfigJson = {
      Version: 1,
      Name: 'demo',
      Description: 'demo config',
      Target: { Kind: 'app', Path: '/opt/Demo.AppImage', Args: ['--fast'] },
      Options: {
        ...toRunSpec(DEFAULT_FORM),
        resolution: '1024x768x16',
        shm_size: '256m',
        keep: true,
        preset: 'inspect',
        name: 'demo-run',
        env_vars: ['API_TOKEN=s3cr3t-value'],
      },
      Env: { Vars: { API_TOKEN: 's3cr3t-value' }, Files: ['/home/u/.env'] },
    }

    const form = fromConfig(cfg)

    expect(form).toMatchObject({
      shellMode: false,
      appPath: '/opt/Demo.AppImage',
      appArgs: '--fast',
      resolution: '1024x768x16',
      shmSize: '256m',
      keep: true,
      preset: 'inspect',
      name: 'demo-run',
      envFiles: '/home/u/.env',
      description: 'demo config',
    })
    // Map entries come first; the duplicate from Options.env_vars is dropped.
    expect(form.envVars).toBe('API_TOKEN=s3cr3t-value')
  })

  it('masks redacted env values and detects them', () => {
    expect(maskEnvVars('A=1\nTOKEN=<redacted>')).toBe('A=1\nTOKEN=••••')
    expect(hasMaskedSecrets('A=1\nTOKEN=••••')).toBe(true)
    expect(hasMaskedSecrets('A=1\nTOKEN=real')).toBe(false)
  })

  it('masks redacted values when loading a config', () => {
    const form = fromConfig({
      Version: 1,
      Name: 'secret',
      Description: null,
      Target: { Kind: 'app', Path: '/opt/App.AppImage', Args: [] },
      Options: { ...toRunSpec(DEFAULT_FORM), env_vars: ['API_TOKEN=<redacted>'] },
      Env: { Vars: { API_TOKEN: '<redacted>' }, Files: [] },
    })
    expect(form.envVars).toBe('API_TOKEN=••••')
    expect(hasMaskedSecrets(form.envVars)).toBe(true)
  })

  it('composes the named-config envelope for save-as', () => {
    const cfg = toNamedConfig('gaming', {
      ...FULL,
      shellMode: false,
      envVars: 'FOO=bar',
      envFiles: '/home/u/.env',
    })
    expect(cfg).toEqual({
      Version: 1,
      Name: 'gaming',
      Description: 'demo config',
      Target: { Kind: 'app', Path: '/opt/apps/Demo.AppImage', Args: ['--flag', 'value'] },
      Options: toRunSpec({ ...FULL, envVars: 'FOO=bar', envFiles: '/home/u/.env' }),
      Env: { Vars: { FOO: 'bar' }, Files: ['/home/u/.env'] },
    })
  })
})
