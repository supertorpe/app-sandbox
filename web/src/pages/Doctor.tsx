import type { JSX } from 'solid-js'
import { For, Show, createSignal, onCleanup, onMount } from 'solid-js'
import { apiPost } from '../lib/api'
import { showToast } from '../lib/toast'
import { t } from '../i18n/index'

/** `GET /api/doctor` — the CLI report split into lines plus the ok flag. */
interface DoctorReport {
  ok: boolean
  lines: string[]
}

/**
 * Per-line classification mirrors `internal/doctor/doctor.go`: only four
 * markers flip its `ok` flag — `docker: missing`, `docker daemon:
 * unreachable`, `cache writable: failed`, and the trailing `issues found`.
 * Everything else that reads as a problem (e.g. browser-opener `missing`,
 * `image`/`kvm` `not present`, `(info only)`) is informational and gets a
 * distinct neutral treatment — never red.
 *
 * Fail styling is additionally gated on the response's `ok`: a healthy
 * report can never paint a red line under its green badge, and a failing
 * line with wording this list does not know degrades to neutral while the
 * badge (server truth) still says failed. Checked before the info rule so
 * the specific ok-flipping wording wins over the generic `missing` match.
 */
const FAIL_MARKERS = [
  'docker: missing',
  'docker daemon: unreachable',
  'cache writable: failed',
  'issues found',
] as const

/** Problem wording that never flips `doctor.Report`'s ok (informational). */
const INFO_LINE = /missing|not present|info only/

type LineStatus = 'pass' | 'info' | 'fail'

function lineStatus(line: string, ok: boolean): LineStatus {
  if (!ok && FAIL_MARKERS.some((marker) => line.includes(marker))) return 'fail'
  if (INFO_LINE.test(line)) return 'info'
  return 'pass'
}

const PASS_CLASS = 'text-emerald-700 dark:text-emerald-400'
const FAIL_CLASS = 'text-rose-600 dark:text-rose-400'
const INFO_CLASS = 'text-amber-700 dark:text-amber-400'
const LINE_CLASS: Record<LineStatus, string> = {
  pass: PASS_CLASS,
  info: INFO_CLASS,
  fail: FAIL_CLASS,
}

function messageOf(error: unknown): string {
  return error instanceof Error ? error.message : String(error)
}

export default function Doctor(): JSX.Element {
  const [report, setReport] = createSignal<DoctorReport | null>(null) // null = loading
  /** null = unknown; true/false once install/uninstall answered. */
  const [installed, setInstalled] = createSignal<boolean | null>(null)

  let disposed = false

  async function load(): Promise<void> {
    try {
      const next = await getReport()
      if (disposed) return
      setReport(next)
    } catch (error) {
      if (disposed) return
      if (report() === null) {
        // Keep loading state but retry automatically after a transient failure.
        showToast({
          id: 'doctor-report',
          type: 'error',
          title: t('doctor.toastLoadFailed'),
          description: messageOf(error),
        })
        setTimeout(() => {
          if (!disposed && report() === null) void load()
        }, 2000)
        return
      }
    }
  }

  async function getReport(): Promise<DoctorReport> {
    const res = await fetch('/api/doctor')
    if (!res.ok) throw new Error(`request failed (${res.status})`)
    return (await res.json()) as DoctorReport
  }

  async function onInstall(): Promise<void> {
    try {
      const { path } = await apiPost<{ path: string }>('/api/desktop/install', {})
      if (disposed) return
      setInstalled(true)
      showToast({
        id: 'desktop',
        type: 'success',
        title: t('doctor.toastInstallDone', { path }),
      })
    } catch (error) {
      if (disposed) return
      showToast({
        id: 'desktop',
        type: 'error',
        title: t('doctor.toastInstallFailed'),
        description: messageOf(error),
      })
    }
  }

  function onUninstall(): void {
    if (!window.confirm(t('doctor.confirmUninstall'))) return
    void (async () => {
      try {
        await apiPost('/api/desktop/uninstall', {})
        if (disposed) return
        setInstalled(false)
        showToast({ id: 'desktop', type: 'success', title: t('doctor.toastUninstallDone') })
      } catch (error) {
        if (disposed) return
        showToast({
          id: 'desktop',
          type: 'error',
          title: t('doctor.toastUninstallFailed'),
          description: messageOf(error),
        })
      }
    })()
  }

  onMount(() => {
    void load()
  })

  onCleanup(() => {
    disposed = true
  })

  return (
    <section data-testid="page-doctor" aria-busy={report() === null} class="flex flex-col gap-5">
      <div>
        <p class="text-xs font-semibold uppercase tracking-[0.18em] text-sky-700 dark:text-sky-400">app-sandbox</p>
        <h1 class="mt-1 text-2xl font-semibold tracking-tight text-neutral-950 dark:text-neutral-50">{t('nav.doctor')}</h1>
        <p class="mt-1 max-w-2xl text-sm text-[#3d4045] dark:text-neutral-400">{t('doctor.subtitle')}</p>
      </div>

      <Show
        when={report()}
        fallback={
          <p class="text-sm text-[#3d4045] dark:text-neutral-400">{t('doctor.loading')}</p>
        }
      >
        {(data) => (
          <>
            <div class="rounded-xl border border-[#ebebec] bg-white p-5 shadow-sm dark:border-neutral-800 dark:bg-neutral-900">
              <p
                data-testid="doctor-status"
                class={`text-sm font-semibold ${data().ok ? PASS_CLASS : FAIL_CLASS}`}
              >
                {data().ok ? t('doctor.ok') : t('doctor.issues')}
              </p>
              <ul class="mt-4 flex flex-col gap-1 font-mono text-sm">
              <For each={data().lines}>
                {(line) => {
                  const status = lineStatus(line, data().ok)
                  return (
                    <li data-status={status} class={LINE_CLASS[status]}>
                      {line}
                    </li>
                  )
                }}
              </For>
              </ul>
            </div>
            <div class="flex flex-wrap items-center gap-2">
              <button
                type="button"
                data-testid="doctor-install"
                class="btn btn-primary btn-primary-hover-outline"
                disabled={installed() === true}
                onClick={() => void onInstall()}
              >
                {t('doctor.install')}
              </button>
              <button
                type="button"
                data-testid="doctor-uninstall"
                class="btn btn-error btn-error-hover-outline"
                disabled={installed() === false}
                onClick={onUninstall}
              >
                {t('doctor.uninstall')}
              </button>
            </div>
          </>
        )}
      </Show>
    </section>
  )
}
