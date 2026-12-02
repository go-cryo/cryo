<script setup lang="ts">
// govengers/ui start-project LoginRoute.vue @ 9fe8ba1
// The login and signed-out routes: LoginPage wired to the session and to the logins GET
// /auth/info reports. No DevLogin: the server mounts no dev login.
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute } from 'vue-router'
import LoginPage from './pages/LoginPage/LoginPage.vue'
import Banner from './ui/Banner/Banner.vue'
import Brand from './ui/Brand/Brand.vue'
import type { LoginProvider } from './ui/blocks/LoginForm/LoginForm.vue'
import { loginWith } from './router'
import { oidc, readAuthInfo, session, type AuthInfo } from './session'

defineProps<{ state?: 'login' | 'loggedOut' | undefined }>()

const { t } = useI18n()
const route = useRoute()
const redirect = computed(() => route.query['redirect'])
const login = computed(() => loginWith(redirect.value))
const version = import.meta.env.VITE_APP_VERSION

// The page waits for the answer: the form must not flash a password field the server does not mount.
const info = ref<AuthInfo>()
const failed = ref(false)
onMounted(async () => {
  try {
    info.value = await readAuthInfo()
  } catch (error) {
    console.error('session: GET /auth/info failed', error)
    failed.value = true
  }
})
// OIDC discovery may still be retrying on the server: its login answers 503 until it succeeded.
const providers = computed<LoginProvider[]>(() => (info.value?.oidcEnabled === true && info.value.oidcAvailable
  ? [{ name: oidc.name, label: t('app.oidcLabel'), href: session.loginHref(oidc, redirect.value) }]
  : []))
const layout = computed(() => (info.value?.passwordEnabled === false ? 'providers' : 'password'))
</script>

<template>
  <LoginPage v-if="info !== undefined || failed" :state="state ?? 'login'" :login="login" :providers="providers" :layout="layout" :version="version" :login-route="{ name: 'login' }">
    <template #logo><Brand :name="t('app.name')" /></template>
    <template #after>
      <Banner v-if="failed" variant="danger">{{ t('app.authInfoFailed') }}</Banner>
      <Banner v-else-if="info?.oidcDisabledReason" variant="warning">{{ t('app.oidcDisabled') }}</Banner>
      <Banner v-else-if="info?.oidcEnabled && !info.oidcAvailable" variant="warning">{{ t('app.oidcUnavailable') }}</Banner>
    </template>
  </LoginPage>
</template>
