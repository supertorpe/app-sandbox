import type { JSX, ParentProps } from 'solid-js'
import { Show, Suspense, lazy } from 'solid-js'
import { Navigate, Route, Router, useLocation } from '@solidjs/router'
import { Layout } from './components/Layout'
import { AppToaster } from './lib/toast'
import { t } from './i18n/index'

const Launcher = lazy(() => import('./pages/Launcher'))
const Sessions = lazy(() => import('./pages/Sessions'))
const SessionDetail = lazy(() => import('./pages/SessionDetail'))
const Doctor = lazy(() => import('./pages/Doctor'))
const Images = lazy(() => import('./pages/Images'))
const RunStatus = lazy(() => import('./pages/RunStatus'))

export function RouteFallback(): JSX.Element {
  return (
    <div role="status" class="flex min-h-[40vh] items-center justify-center gap-3 p-8">
      <span class="loading loading-dots loading-lg" aria-hidden="true" />
      <span class="text-sm text-[#3d4045] dark:text-neutral-400">{t('nav.loading')}</span>
    </div>
  )
}

function RootRedirect(): JSX.Element {
  return <Navigate href="/launcher" />
}

// The shell wraps every route: no auth guards, this is a local tool.
function Root(props: ParentProps): JSX.Element {
  const location = useLocation()
  const bare = () => location.pathname.startsWith('/runs/')
  return (
    <Show
      when={!bare()}
      fallback={<Suspense fallback={<RouteFallback />}>{props.children}</Suspense>}
    >
      <Layout>
        <Suspense fallback={<RouteFallback />}>{props.children}</Suspense>
      </Layout>
    </Show>
  )
}

export default function App(): JSX.Element {
  return (
    <>
      <Router root={Root}>
        <Route path="/" component={RootRedirect} />
        <Route path="/launcher" component={Launcher} />
        <Route path="/sessions" component={Sessions} />
        <Route path="/sessions/:name" component={SessionDetail} />
        <Route path="/doctor" component={Doctor} />
        <Route path="/images" component={Images} />
        <Route path="/runs/:id" component={RunStatus} />
      </Router>
      <AppToaster />
    </>
  )
}
