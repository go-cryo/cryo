# Cryo UI

Vue 3 + Vite, built from govengers/ui copies (see `DESIGN.md` and `CLAUDE.md`). Bun only.

```bash
bun install          # dependencies from bun.lock
bun run dev          # Vite on :9000, proxies /api and /auth to the Go server (BACKEND_URL, default :8080)
bun run check        # vue-tsc
bun run build        # dist/, embedded by the controller image
```
