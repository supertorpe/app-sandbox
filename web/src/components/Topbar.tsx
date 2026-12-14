import type { JSX } from 'solid-js'
import { Show, createSignal, onCleanup, onMount } from 'solid-js'
import { useLocation } from '@solidjs/router'
import { Check, ICON_CLASS, Languages, Menu, Moon, Sun } from './icons'
import { isDark, toggleTheme } from '../lib/theme'
import { locale, setLocale, t } from '../i18n/index'
import type { Locale } from '../i18n/index'

const BUTTON_CLASS = 'rounded p-2 text-[#3d4045] hover:bg-[#f7f7f7] dark:hover:bg-neutral-800'
const MENU_ITEM_CLASS =
  'flex w-full cursor-pointer items-center gap-2 rounded px-3 py-2 text-sm text-[#3d4045] hover:bg-[#effcf8] hover:text-[#000000] dark:text-neutral-200 dark:hover:bg-neutral-800'

/** i18n key for the current view's section title, derived from the path. */
function sectionTitleKey(pathname: string): string {
  if (pathname.startsWith('/sessions')) return 'nav.sessions'
  if (pathname.startsWith('/doctor')) return 'nav.doctor'
  return 'nav.launcher'
}

interface TopbarProps {
  onToggleSidebar: () => void
  sidebarToggleLabel: string
  sidebarExpanded: boolean
}

export function Topbar(props: TopbarProps): JSX.Element {
  const location = useLocation()
  const [langOpen, setLangOpen] = createSignal(false)
  let langRef: HTMLDivElement | undefined

  function chooseLocale(next: Locale): void {
    setLocale(next)
    setLangOpen(false)
  }

  function onDocPointerDown(event: MouseEvent): void {
    const target = event.target
    if (langOpen() && langRef && target instanceof Node && !langRef.contains(target)) {
      setLangOpen(false)
    }
  }

  function onDocKeyDown(event: KeyboardEvent): void {
    if (event.key === 'Escape') setLangOpen(false)
  }

  onMount(() => {
    document.addEventListener('mousedown', onDocPointerDown)
    document.addEventListener('keydown', onDocKeyDown)
  })

  onCleanup(() => {
    document.removeEventListener('mousedown', onDocPointerDown)
    document.removeEventListener('keydown', onDocKeyDown)
  })

  return (
    <header class="flex h-16 shrink-0 items-center justify-between gap-2 border-b border-[#ebebec] bg-white px-4 dark:border-neutral-800/80 dark:bg-neutral-950/75 sm:px-6">
      <div class="flex min-w-0 items-center gap-3">
        <button
          type="button"
          aria-label={props.sidebarToggleLabel}
          title={props.sidebarToggleLabel}
          aria-expanded={props.sidebarExpanded}
          aria-controls="app-sidebar"
          onClick={props.onToggleSidebar}
          class={BUTTON_CLASS}
        >
          <Menu class={ICON_CLASS} />
        </button>
        <div class="min-w-0">
          <p class="truncate text-xs font-bold uppercase tracking-[0.14em] text-[#64666a] dark:text-neutral-400">app-sandbox</p>
          <p data-testid="section-title" class="truncate text-sm font-semibold text-[#000000] dark:text-neutral-100">
            {t(sectionTitleKey(location.pathname))}
          </p>
        </div>
      </div>
      <div class="flex items-center gap-1">
        <div class="relative" ref={langRef}>
          <button
            type="button"
            aria-label={t('topbar.language')}
            title={t('topbar.language')}
            aria-haspopup="menu"
            aria-expanded={langOpen()}
            aria-controls="language-menu"
            onClick={() => setLangOpen((v) => !v)}
            class={BUTTON_CLASS}
          >
            <Languages class={ICON_CLASS} />
          </button>
          <Show when={langOpen()}>
            <div
              id="language-menu"
              role="menu"
              aria-label={t('topbar.language')}
              class="absolute right-0 z-40 mt-2 min-w-40 rounded border border-[#ebebec] bg-white p-1 shadow-lg dark:border-neutral-700 dark:bg-neutral-900"
            >
              <button
                type="button"
                role="menuitemradio"
                aria-checked={locale() === 'en'}
                class={MENU_ITEM_CLASS}
                onClick={() => chooseLocale('en')}
              >
                <span class="inline-flex w-4 justify-center">
                  <Show when={locale() === 'en'}>
                    <Check class="size-4" aria-hidden="true" />
                  </Show>
                </span>
                {t('topbar.english')}
              </button>
              <button
                type="button"
                role="menuitemradio"
                aria-checked={locale() === 'es'}
                class={MENU_ITEM_CLASS}
                onClick={() => chooseLocale('es')}
              >
                <span class="inline-flex w-4 justify-center">
                  <Show when={locale() === 'es'}>
                    <Check class="size-4" aria-hidden="true" />
                  </Show>
                </span>
                {t('topbar.spanish')}
              </button>
            </div>
          </Show>
        </div>
        <button
          type="button"
          aria-label={`${t('settings.theme')}: ${isDark() ? t('settings.dark') : t('settings.light')}`}
          title={t('settings.theme')}
          aria-pressed={isDark()}
          onClick={toggleTheme}
          class={BUTTON_CLASS}
        >
          <Show when={isDark()} fallback={<Moon class={ICON_CLASS} />}>
            <Sun class={ICON_CLASS} />
          </Show>
        </button>
      </div>
    </header>
  )
}
