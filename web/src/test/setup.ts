import { cleanup } from '@solidjs/testing-library'
import { afterEach } from 'vitest'

// jsdom does not implement window.scrollTo; the router calls it on navigation
// and jsdom prints a "Not implemented" warning for it.
window.scrollTo = () => {}

afterEach(cleanup)
