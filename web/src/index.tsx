/* @refresh reload */
import { render } from 'solid-js/web'
import './index.css'
import App from './App.tsx'
import { initTheme } from './lib/theme'
import { applyDocumentLocale } from './i18n/index'

initTheme()
applyDocumentLocale()

const root = document.getElementById('root')

render(() => <App />, root!)
