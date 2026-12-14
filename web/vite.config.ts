import { defineConfig } from 'vitest/config'
import solid from 'vite-plugin-solid'
import tailwindcss from '@tailwindcss/vite'

// Dashboard API address for the dev proxy; override when the app-sandbox
// server listens on another port.
const apiTarget = process.env.APP_SANDBOX_API ?? 'http://127.0.0.1:3002'

export default defineConfig({
  plugins: [tailwindcss(), solid()],
  server: {
    host: '0.0.0.0',
    port: 5173,
    // changeOrigin MUST stay false (the default): the server's Origin/Host
    // guard (internal/webserver/guard.go) compares the forwarded Origin
    // host:port to the forwarded Host verbatim. Leaving changeOrigin off
    // forwards the browser's Host (localhost:5173) alongside the browser's
    // Origin (localhost:5173), so the pair matches and the request passes;
    // changeOrigin: true would rewrite Host to 127.0.0.1:3002 and 403.
    proxy: {
      '/api': { target: apiTarget },
    },
  },
  test: {
    environment: 'jsdom',
    setupFiles: ['./src/test/setup.ts'],
  },
})
