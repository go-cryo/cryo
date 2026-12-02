// govengers/ui start-project vite.config.ts @ 9fe8ba1
// `@` is src. The dev server proxies the Go backend so the browser sees one origin: the session
// cookie, the auth redirects and the livewire socket's Origin check all work as in production.
// Keep changeOrigin off: the backend then sees Host = the Vite origin, which the socket's
// same-origin check compares Origin with.
import { fileURLToPath, URL } from 'node:url'
import vue from '@vitejs/plugin-vue'
import { defineConfig } from 'vite'

const backend = process.env['BACKEND_URL'] ?? 'http://localhost:8080'

export default defineConfig({
  plugins: [vue()],
  resolve: { alias: { '@': fileURLToPath(new URL('./src', import.meta.url)) } },
  server: {
    port: 9000,
    proxy: {
      // Regex keys ("^/api/"): a plain '/api' is a prefix match and would proxy SPA routes such as /api-keys.
      // REST and the livewire socket (/api/v1/socket): ws upgrades the socket.
      '^/api/': { target: backend, ws: true },
      // govengers/auth: password and OIDC routes, /auth/info, /auth/me.
      // OIDC: OIDC_REDIRECT_URI must then point at this dev server's origin so the callback comes back here.
      '^/auth/': { target: backend },
    },
  },
})
