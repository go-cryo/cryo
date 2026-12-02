<script setup lang="ts">
// govengers/ui start-project App.vue @ 9fe8ba1
// The shell: public routes (login, signed out) bring their own bare shell; every other route gets
// the app shell with cryo's sidebar (Home, Hosts, Repositories, Backup Jobs; Settings, the user
// and the version in the footer), the connection and update banners and Toast once. The starter's
// product pieces (palette, inbox, feedback, what's new, impersonation, dev login) are dropped:
// the server declares none of them.
import { computed, onScopeDispose, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink, RouterView, useRoute } from 'vue-router'
import AppShell, { type NavItem } from './ui/AppShell/AppShell.vue'
import Brand from './ui/Brand/Brand.vue'
import Button from './ui/Button/Button.vue'
import Icon from './ui/Icon/Icon.vue'
import Toast from './ui/Toast/Toast.vue'
import Tooltip from './ui/Tooltip/Tooltip.vue'
import ConnectionBanner from './ui/blocks/ConnectionBanner/ConnectionBanner.vue'
import UpdateHint from './ui/blocks/UpdateHint/UpdateHint.vue'
import { useTheme } from './ui/theme'
import { logout, signOutState } from './router'
import { isAnonymous, session } from './session'

const { t } = useI18n()
const route = useRoute()
// The stored theme applies from the first paint; the settings page changes it.
useTheme()

/** A media query as a ref that follows it. */
function media(query: string) {
  const list = matchMedia(query)
  const matches = ref(list.matches)
  const follow = (event: MediaQueryListEvent): void => { matches.value = event.matches }
  list.addEventListener('change', follow)
  onScopeDispose(() => list.removeEventListener('change', follow))
  return matches
}
// AppShell's icon rail: the footer shows icons alone there, named by their tooltip or label.
const rail = media('(min-width: 48.0625rem) and (max-width: 64rem)')
// Phones: AppShell moves the footer into its More sheet, which draws its own divider.
const phone = media('(max-width: 48rem)')

// The logout request is out (router.ts): the screen says so, never "signed out" before it is true,
// and offers a reload once it has had no answer for 10 s (the reload drops it and asks the server).
const signingOut = computed(() => signOutState.value === 'ending' || signOutState.value === 'slow')
const reload = (): void => location.reload()

const nav = computed<NavItem[]>(() => [
  { label: t('app.nav.home'), icon: 'home', to: { name: 'home' } },
  { label: t('app.nav.hosts'), icon: 'server', to: { name: 'hosts' } },
  { label: t('app.nav.repositories'), icon: 'database', to: { name: 'repositories' } },
  { label: t('app.nav.backupJobs'), icon: 'archive', to: { name: 'backupjobs' } },
])
const who = computed(() => {
  const identity = session.identity.value
  return isAnonymous(identity) ? undefined : identity?.name ?? identity?.username ?? identity?.email
})
const anonymous = computed(() => isAnonymous(session.identity.value))

/** The build's version (VITE_APP_VERSION at build time); `development` in `vite dev`. */
const version: string = import.meta.env.VITE_APP_VERSION ?? 'development'
// UpdateHint: the server's version, GET /api/v1/version answers { version }.
const checkVersion = async (): Promise<string | undefined> => ((await (await fetch('/api/v1/version', { cache: 'no-store' })).json()) as { version?: string }).version
</script>

<template>
  <div v-if="signingOut" class="app-signing-out">
    <p role="status"><Icon name="loader" class="app-signing-out__icon" />{{ signOutState === 'slow' ? t('ui.signOutSlow') : t('ui.signingOut') }}</p>
    <Button v-if="signOutState === 'slow'" @click="reload">{{ t('ui.reload') }}</Button>
  </div>
  <RouterView v-else-if="route.meta.public" />
  <AppShell v-else :title="t('app.name')" :nav="nav">
    <template #brand><Brand :name="t('app.name')" /></template>
    <template #banners>
      <ConnectionBanner />
      <UpdateHint :version="version" :check="checkVersion" />
    </template>
    <RouterView />
    <template #navFooter>
      <div class="app-nav-footer" :data-rail="rail || undefined" :data-phone="phone || undefined">
        <RouterLink :to="{ name: 'settings' }" class="app-nav-footer__link">
          <Icon name="settings" />
          <span class="app-nav-footer__label">{{ t('app.nav.settings') }}</span>
          <Tooltip v-if="rail" :text="t('app.nav.settings')" kind="label" placement="end" />
        </RouterLink>
        <p v-if="who && !rail" class="app-nav-footer__meta">{{ t('app.signedInAs', { name: who }) }}</p>
        <Button v-if="!anonymous" class="app-nav-footer__sign-out" variant="ghost" :label="t('ui.signOut')" data-action="logout" @click="logout(t)">
          <template #icon><Icon name="log-out" /></template>
          <template v-if="!rail" #default>{{ t('ui.signOut') }}</template>
        </Button>
        <p v-if="!rail" class="app-nav-footer__meta">{{ t('app.version', { version }) }}</p>
      </div>
    </template>
  </AppShell>
  <Toast />
</template>

<style scoped>
.app-nav-footer { display: flex; flex-direction: column; gap: var(--ui-space-1); padding-top: var(--ui-space-3); border-top: var(--ui-border-width) solid var(--ui-divider); }
.app-nav-footer[data-phone] { padding-top: 0; border-top: 0; }
.app-nav-footer[data-rail] { align-items: center; }
.app-nav-footer__sign-out { align-self: flex-start; }
.app-nav-footer[data-rail] .app-nav-footer__sign-out { align-self: center; }
/* The shell's nav link, for the one link the footer holds. */
.app-nav-footer__link {
  display: flex;
  align-items: center;
  gap: var(--ui-space-3);
  min-height: var(--ui-control-h);
  padding: 0 var(--ui-space-3);
  border-radius: var(--ui-radius-control);
  color: var(--ui-ink-2);
  text-decoration: none;
  font-size: var(--ui-text-sm);
  font-weight: var(--ui-weight-medium);
}
@media (hover: hover) {
  .app-nav-footer__link:hover { background: var(--ui-surface-2); color: var(--ui-ink); }
}
.app-nav-footer__link.router-link-active { background: var(--ui-accent-soft); color: var(--ui-on-accent-soft); }
.app-nav-footer[data-rail] .app-nav-footer__link { justify-content: center; padding: 0; align-self: stretch; }
.app-nav-footer[data-rail] .app-nav-footer__label { position: absolute; width: 1px; height: 1px; overflow: hidden; clip: rect(0 0 0 0); white-space: nowrap; }
.app-nav-footer__meta { padding: 0 var(--ui-space-3); color: var(--ui-muted); font-size: var(--ui-text-xs); overflow-wrap: anywhere; }

/* Shows after --ui-loading-delay like every placeholder, so a quick sign-out shows nothing. */
.app-signing-out {
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: var(--ui-space-4);
  min-height: 100dvh;
  padding: var(--ui-space-4);
  color: var(--ui-muted);
  text-align: center;
  animation: app-appear 0s var(--ui-loading-delay) backwards;
}
.app-signing-out p { display: flex; align-items: center; gap: var(--ui-space-2); }
@keyframes app-appear { from { opacity: 0; } }
@media (prefers-reduced-motion: no-preference) {
  .app-signing-out__icon { animation: app-spin 1s linear infinite; }
}
@keyframes app-spin { to { transform: rotate(360deg); } }
</style>
