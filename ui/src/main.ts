// govengers/ui start-project main.ts @ 9fe8ba1
import { createApp } from 'vue'
import { createI18n } from 'vue-i18n'
import './ui/tokens.css'
import './ui/base.css'
import './ui/presets/slate.css'
import { messages as uiMessages } from './ui/messages'
import App from './App.vue'

// English only; page messages are mounted by each page folder's messages.ts.
const i18n = createI18n({ legacy: false, locale: 'en', fallbackLocale: 'en', messages: { en: uiMessages.en } })

createApp(App).use(i18n).mount('#app')
