// govengers/ui start-project main.ts @ 9fe8ba1
import { createApp } from 'vue'
import { createI18n } from 'vue-i18n'
import './ui/tokens.css'
import './ui/base.css'
import './ui/presets/slate.css'
import { messages as uiMessages } from './ui/messages'
import { livePlugin } from './api/vue'
import App from './App.vue'
import { messages as appMessages } from './messages'
import { createAppRouter } from './router'
import { session } from './session'

// English only; page messages are mounted by each page folder's messages.ts.
const i18n = createI18n({
  legacy: false,
  locale: 'en',
  fallbackLocale: 'en',
  messages: { en: { ...uiMessages.en, ...appMessages.en } },
})

// Who the cookie names decides the first route: resume before the router is installed, since
// installing it runs the first navigation and its guard. Mount once that navigation resolved:
// before it the route has no meta, and App.vue would render the product shell on /login once.
// A failed first navigation (a route chunk lost after a deploy) still mounts the shell.
session.resume()
  .catch((error: unknown) => console.error('session: GET /auth/me failed', error))
  .then(async () => {
    const router = createAppRouter()
    const app = createApp(App)
      .use(router)
      .use(i18n)
      // One pair per signed-in identity, replaced by the session on every change (livewire D66).
      .use(livePlugin(session.pair))
    await router.isReady().catch((error: unknown) => console.error('router: first navigation failed', error))
    app.mount('#app')
  })
