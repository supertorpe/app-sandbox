import type { Component, JSX, ParentProps } from 'solid-js'
import { For, Show, createEffect, createSignal, onCleanup } from 'solid-js'
import { A, useLocation } from '@solidjs/router'
import { Topbar } from './Topbar'
import { Image, Monitor, Rocket, Stethoscope, ICON_CLASS } from './icons'
import { t } from '../i18n/index'

interface NavSection {
  to: string
  labelKey: string
  Icon: Component<{ class?: string }>
}

const SECTIONS: NavSection[] = [
  { to: '/launcher', labelKey: 'nav.launcher', Icon: Rocket },
  { to: '/sessions', labelKey: 'nav.sessions', Icon: Monitor },
  { to: '/images', labelKey: 'nav.images', Icon: Image },
  { to: '/doctor', labelKey: 'nav.doctor', Icon: Stethoscope },
]

const SIDEBAR_COLLAPSED_KEY = 'app-sandbox.sidebar-collapsed'
const MOBILE_QUERY = '(max-width: 1023px)'

function isActive(to: string, pathname: string): boolean {
  return pathname === to || pathname.startsWith(`${to}/`)
}

function readCollapsed(): boolean {
  try {
    return localStorage.getItem(SIDEBAR_COLLAPSED_KEY) === '1'
  } catch {
    return false
  }
}

function persistCollapsed(value: boolean): void {
  try {
    localStorage.setItem(SIDEBAR_COLLAPSED_KEY, value ? '1' : '0')
  } catch {
    // ignore storage failures (private mode / denied)
  }
}

export function Layout(props: ParentProps): JSX.Element {
  const location = useLocation()
  let mainRef: HTMLElement | undefined

  const mql = typeof window !== 'undefined' && typeof window.matchMedia === 'function'
    ? window.matchMedia(MOBILE_QUERY)
    : null
  const [isMobile, setIsMobile] = createSignal(mql?.matches ?? false)
  const [collapsed, setCollapsed] = createSignal(readCollapsed())
  const [mobileOpen, setMobileOpen] = createSignal(false)

  if (mql) {
    const onChange = (event: MediaQueryListEvent): void => {
      setIsMobile(event.matches)
      if (!event.matches) setMobileOpen(false)
    }
    mql.addEventListener('change', onChange)
    onCleanup(() => mql.removeEventListener('change', onChange))
  }

  createEffect(() => {
    // Move focus to the new view on every client-side navigation so keyboard
    // and screen reader users perceive the route change.
    location.pathname
    mainRef?.focus()
  })

  createEffect(() => {
    // Close the mobile drawer on navigation.
    location.pathname
    setMobileOpen(false)
  })

  createEffect(() => {
    if (!mobileOpen()) return
    const onKeyDown = (event: KeyboardEvent): void => {
      if (event.key === 'Escape') setMobileOpen(false)
    }
    window.addEventListener('keydown', onKeyDown)
    onCleanup(() => window.removeEventListener('keydown', onKeyDown))
  })

  function toggleSidebar(): void {
    if (isMobile()) {
      setMobileOpen((value) => !value)
      return
    }
    setCollapsed((value) => {
      const next = !value
      persistCollapsed(next)
      return next
    })
  }

  const sidebarToggleLabel = (): string => {
    if (isMobile()) return mobileOpen() ? t('nav.closeMenu') : t('nav.openMenu')
    return collapsed() ? t('nav.expandSidebar') : t('nav.collapseSidebar')
  }

  const sidebarExpanded = (): boolean => (isMobile() ? mobileOpen() : !collapsed())

  const asideClass = (): string => {
    const base =
      'flex shrink-0 flex-col overflow-x-hidden border-r border-[#ebebec] bg-white dark:border-neutral-800/80 dark:bg-neutral-950/85'
    if (isMobile()) {
      return `${base} fixed inset-y-0 left-0 z-40 w-72 shadow-lg transition-transform duration-200 ease-in-out ${
        mobileOpen() ? 'translate-x-0' : '-translate-x-full'
      }`
    }
    return `${base} transition-[width] duration-200 ease-in-out ${collapsed() ? 'w-16' : 'w-56'}`
  }

  const navLabelClass = (): string => (collapsed() && !isMobile() ? 'sr-only' : '')

  return (
    <>
      <a
        href="#main"
        class="sr-only focus:not-sr-only focus:absolute focus:top-2 focus:left-2 focus:z-50 focus:rounded-md focus:bg-white focus:px-4 focus:py-2 focus:text-sm focus:font-medium focus:text-[#000000] focus:shadow"
      >
        {t('nav.skipToContent')}
      </a>
      <div class="flex h-screen overflow-hidden text-[#000000] dark:text-neutral-100">
        <Show when={isMobile() && mobileOpen()}>
          <button
            type="button"
            aria-label={t('nav.closeMenu')}
            data-testid="sidebar-backdrop"
            class="fixed inset-0 z-30 bg-black/40"
            onClick={() => setMobileOpen(false)}
          />
        </Show>
        <aside
          id="app-sidebar"
          data-testid="sidebar"
          data-collapsed={collapsed() ? 'true' : 'false'}
          data-mobile-open={mobileOpen() ? 'true' : 'false'}
          aria-hidden={isMobile() && !mobileOpen() ? 'true' : undefined}
          class={asideClass()}
        >
          <A
            href="/launcher"
            aria-label="app-sandbox"
            class={`flex h-16 shrink-0 items-center gap-3 border-b border-[#ebebec] dark:border-neutral-800/70 ${
              collapsed() && !isMobile() ? 'justify-center px-2' : 'px-4'
            }`}
          >
            <div class="flex size-9 items-center justify-center rounded-lg bg-[#effcf8] text-[#008254]">
              <Rocket class="size-5 shrink-0" aria-hidden="true" />
            </div>
            <div class={`min-w-0 ${navLabelClass()}`}>
              <p class="truncate text-sm font-semibold tracking-tight text-[#000000]">app-sandbox</p>
              <p class="truncate text-[11px] text-[#64666a]">Dashboard</p>
            </div>
          </A>
          <nav
            aria-label={t('nav.navigation')}
            class="min-h-0 flex-1 overflow-y-auto px-2 py-4"
          >
            <ul class="space-y-1">
              <For each={SECTIONS}>
                {(section) => {
                  const Icon = section.Icon
                  const active = () => isActive(section.to, location.pathname)
                  return (
                    <li>
                      <A
                        href={section.to}
                        aria-current={active() ? 'page' : undefined}
                        aria-label={t(section.labelKey)}
                        title={t(section.labelKey)}
                        class={`flex items-center gap-3 rounded py-2.5 text-sm transition-colors ${
                          collapsed() && !isMobile() ? 'justify-center px-2' : 'px-3'
                        } ${
                          active()
                            ? 'bg-[#effcf8] font-semibold text-[#008254] border-l-2 border-[#008254]'
                            : 'text-[#3d4045] hover:bg-[#f7f7f7] hover:text-[#000000] dark:text-neutral-300 dark:hover:bg-neutral-800/80 dark:hover:text-neutral-100'
                        }`}
                      >
                        <Icon class={ICON_CLASS} />
                        <span class={navLabelClass()}>{t(section.labelKey)}</span>
                      </A>
                    </li>
                  )
                }}
              </For>
            </ul>
          </nav>
        </aside>
        <div class="flex min-w-0 flex-1 flex-col overflow-hidden">
          <Topbar
            onToggleSidebar={toggleSidebar}
            sidebarToggleLabel={sidebarToggleLabel()}
            sidebarExpanded={sidebarExpanded()}
          />
          <main
            id="main"
            ref={mainRef}
            tabindex="-1"
            class="min-h-0 flex-1 overflow-y-auto px-4 py-6 sm:px-6 lg:px-8"
          >
            <div class="mx-auto w-full max-w-6xl">{props.children}</div>
          </main>
        </div>
      </div>
    </>
  )
}
