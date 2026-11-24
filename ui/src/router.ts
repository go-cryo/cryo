// govengers/ui start-project router.ts @ 9fe8ba1
// The app's routes and the sign-in guard (D48, D56). Paths and route names are cryo's own and
// stay stable; every page is a lazy import from its folder under pages/<area>/, so a page lane
// never edits this file.
// Route meta `page`, `title`, `intent` feed app-map.json (scripts/app-map.ts imports `routes`), so
// this module must load without a DOM: components are lazy imports, the router is made in
// createAppRouter. `public: true` routes need no identity.
import { shallowRef, watch } from 'vue'
import { createRouter, createWebHistory, isNavigationFailure, NavigationFailureType, type LocationQueryValue, type RouteRecordRaw, type Router, type RouterScrollBehavior } from 'vue-router'
import { providers, session } from './session'
import { safeRedirect } from './ui/session'
import { toast } from './ui/Toast/toast'
import type { LoginAnswer, LoginCredentials } from './ui/blocks/LoginForm/LoginForm.vue'

declare module 'vue-router' {
  interface RouteMeta {
    page?: string
    title?: string
    intent?: string
    public?: boolean
  }
}

type Redirect = LocationQueryValue | LocationQueryValue[] | undefined

let router: Router | undefined

/**
 * The one sign-out, read by the guards and the shell: `asking` while the guards decide, `ending`
 * while the logout request is out, `slow` once it has had no answer for 10 s.
 */
export const signOutState = shallowRef<'idle' | 'asking' | 'ending' | 'slow'>('idle')
/** The logout request's outcome: true when nobody is signed in afterwards. */
let ending: Promise<boolean> | undefined
/** Turns a sign-out still under way after 10 s `slow`, whatever it waits on (the request, the screen's chunk). */
let patience: ReturnType<typeof setTimeout> | undefined

/** LoginPage's login: the session's login, then back to where the guard came from. */
async function login(credentials: LoginCredentials, redirect: Redirect): Promise<LoginAnswer> {
  const answer = await session.login(credentials)
  // `totp_setup`: TOTP is required and not enrolled; route to the app's enrolment screen here once it exists.
  if (answer.challenge === undefined) await router?.replace(safeRedirect(redirect))
  return answer
}

/** LoginPage's login for the way back in `redirect`; LoginRoute.vue binds it next to the providers `/auth/info` allows. */
export const loginWith = (redirect: Redirect) => (credentials: LoginCredentials) => login(credentials, redirect)

export const routes: RouteRecordRaw[] = [
  {
    path: '/login', name: 'login', component: () => import('./LoginRoute.vue'),
    meta: { page: 'auth.login', title: 'Sign in', intent: 'Sign in', public: true },
  },
  {
    path: '/logged-out', name: 'logged-out', component: () => import('./LoginRoute.vue'),
    props: { state: 'loggedOut' },
    // After the leave guards and every beforeEach, before this route's chunk loads, the request goes
    // out at once; so a guard that asks the user belongs there, not in beforeResolve. While a
    // sign-out asks, any navigation to this route that gets through starts it, and a guard must
    // answer every question it asks: one left open keeps the sign-out asking until a reload.
    beforeEnter: () => {
      if (signOutState.value === 'asking') void endSession()
    },
    meta: { page: 'auth.loggedOut', title: 'Signed out', intent: 'See that the session ended', public: true },
  },
  {
    path: '/', name: 'home', component: () => import('./pages/home/Dashboard/Dashboard.vue'),
    meta: { page: 'home.dashboard', title: 'Home', intent: 'See the state of every backup job at a glance' },
  },
  {
    // One record per area, so the nav link of the area's list stays current on all its pages.
    path: '/hosts',
    children: [
      {
        path: '', name: 'hosts', component: () => import('./pages/hosts/HostList/HostList.vue'),
        meta: { page: 'hosts.list', title: 'Hosts', intent: 'Find a repository host (S3, SFTP, REST, local)' },
      },
      {
        path: 'add', name: 'host-add', component: () => import('./pages/hosts/HostCreate/HostCreate.vue'),
        meta: { page: 'hosts.create', title: 'Add host', intent: 'Add a repository host' },
      },
      {
        path: ':namespace/:name/edit', name: 'host-edit', component: () => import('./pages/hosts/HostEdit/HostEdit.vue'), props: true,
        meta: { page: 'hosts.edit', title: 'Edit host', intent: 'Change a repository host' },
      },
      {
        path: ':namespace/:name', name: 'host-detail', component: () => import('./pages/hosts/HostDetail/HostDetail.vue'), props: true,
        meta: { page: 'hosts.detail', title: 'Host', intent: 'See a host and the repositories on it' },
      },
    ],
  },
  {
    // One record per area, so the nav link of the area's list stays current on all its pages.
    path: '/repositories',
    children: [
      {
        path: '', name: 'repositories', component: () => import('./pages/repositories/RepositoryList/RepositoryList.vue'),
        meta: { page: 'repositories.list', title: 'Repositories', intent: 'Find a restic repository' },
      },
      {
        path: 'add', name: 'repository-add', component: () => import('./pages/repositories/RepositoryCreate/RepositoryCreate.vue'),
        meta: { page: 'repositories.create', title: 'Add repository', intent: 'Add a restic repository on a host' },
      },
      {
        path: ':namespace/:name/edit', name: 'repository-edit', component: () => import('./pages/repositories/RepositoryEdit/RepositoryEdit.vue'), props: true,
        meta: { page: 'repositories.edit', title: 'Edit repository', intent: 'Change a restic repository' },
      },
      {
        path: ':namespace/:name/snapshots/:snapshotId', name: 'snapshot-browse', component: () => import('./pages/repositories/SnapshotBrowser/SnapshotBrowser.vue'), props: true,
        meta: { page: 'repositories.snapshot', title: 'Snapshot', intent: 'Browse the files of a snapshot' },
      },
      {
        path: ':namespace/:name', name: 'repository-detail', component: () => import('./pages/repositories/RepositoryDetail/RepositoryDetail.vue'), props: true,
        meta: { page: 'repositories.detail', title: 'Repository', intent: 'Check a repository and list its snapshots' },
      },
    ],
  },
  {
    // One record per area, so the nav link of the area's list stays current on all its pages.
    path: '/backupjobs',
    children: [
      {
        path: '', name: 'backupjobs', component: () => import('./pages/backupjobs/BackupJobList/BackupJobList.vue'),
        meta: { page: 'backupjobs.list', title: 'Backup Jobs', intent: 'Find a backup job and its last run' },
      },
      {
        path: 'add', name: 'backupjob-add', component: () => import('./pages/backupjobs/BackupJobCreate/BackupJobCreate.vue'),
        meta: { page: 'backupjobs.create', title: 'Add backup job', intent: 'Schedule a PostgreSQL, S3 or PVC backup' },
      },
      {
        path: ':namespace/:name/edit', name: 'backupjob-edit', component: () => import('./pages/backupjobs/BackupJobEdit/BackupJobEdit.vue'), props: true,
        meta: { page: 'backupjobs.edit', title: 'Edit backup job', intent: 'Change a backup job' },
      },
      {
        path: ':namespace/:name', name: 'backupjob-detail', component: () => import('./pages/backupjobs/BackupJobDetail/BackupJobDetail.vue'), props: true,
        meta: { page: 'backupjobs.detail', title: 'Backup job', intent: 'See a backup job, run it now, follow its runs' },
      },
    ],
  },
  {
    path: '/settings', name: 'settings', component: () => import('./pages/settings/Settings/Settings.vue'),
    meta: { page: 'settings.general', title: 'Settings', intent: 'Change the defaults of every backup job' },
  },
  {
    path: '/:catchAll(.*)*', name: 'not-found', component: () => import('./pages/errors/NotFound/NotFound.vue'),
    meta: { page: 'errors.notFound', title: 'Not found', intent: 'See that the address leads nowhere' },
  },
]

/** The top bar's height in px, whatever length the preset gave `--ui-topbar-h`. */
function topbarHeight(): number {
  const probe = document.body.appendChild(document.createElement('div'))
  probe.style.position = 'absolute'
  probe.style.height = 'var(--ui-topbar-h)'
  const height = probe.getBoundingClientRect().height
  probe.remove()
  return height
}

/**
 * Back and forward return to the saved position, a hash lands below the sticky top bar, a change
 * of the query alone (a filter, a tab, a page number) stays where it is, anything else starts at
 * the top. Touches the DOM only when called, so app-map.ts can still import this module.
 */
const scrollBehavior: RouterScrollBehavior = (to, from, saved) => {
  if (saved) {
    // Live rows arrive after the navigation: a page still too short would clamp the position, so wait (at most 1 s).
    // A newer navigation or a reader who scrolled meanwhile ends the wait without a scroll.
    const startY = window.scrollY
    const until = performance.now() + 1000
    return new Promise((resolve) => {
      const check = (now: number): void => {
        if (router?.currentRoute.value !== to || window.scrollY !== startY) resolve(false)
        else if (document.documentElement.scrollHeight >= saved.top + window.innerHeight || now >= until) resolve(saved)
        else requestAnimationFrame(check)
      }
      check(performance.now())
    })
  }
  if (to.path === from.path && (to.hash === from.hash || to.hash === '')) return false
  if (to.hash) return { el: to.hash, top: topbarHeight() }
  return { top: 0 }
}

/** The router with the guard: a route that is not public needs an identity, else the login page with the way back. */
export function createAppRouter(): Router {
  router = createRouter({ history: createWebHistory(), routes, scrollBehavior })
  router.beforeEach((to) => {
    // Signed in (or no login at all: the anonymous operator) and not signing out: neither screen would be true.
    if (session.identity.value !== null && signOutState.value === 'idle') {
      if (to.name === 'logged-out') return { name: 'home' }
      if (to.name === 'login') return safeRedirect(to.query['redirect'])
    }
    if (to.meta.public === true || session.identity.value !== null) return true
    return { name: 'login', query: { redirect: to.fullPath } }
  })
  // The signed-out screen with somebody signed in and no sign-out running (another tab signed in,
  // or the way back after a refused logout was refused too): home.
  watch([session.identity, signOutState], ([now, state]) => {
    if (now !== null && state === 'idle' && router?.currentRoute.value.name === 'logged-out') void router.replace({ name: 'home' })
  })
  return router
}

/**
 * Sign out from the shell. The signed-out route comes first, so a leave guard can keep the user,
 * their edits and the session; whatever else becomes of that navigation (a lost chunk, a throwing
 * guard, a link or Back meanwhile), the session ends. One at a time: a second click joins the first.
 * `t` is the shell's translation (this module has no i18n of its own): it words the refusal's toast.
 */
export async function logout(t: (key: string) => string): Promise<void> {
  if (signOutState.value !== 'idle') return
  try {
    signOutState.value = 'asking'
    const from = router?.currentRoute.value.fullPath
    // A redirect provider's logout leaves for the provider (ui/session.ts): no load of ours may cancel it.
    const owner = session.identity.value?.impersonator ?? session.identity.value
    const leaves = providers.some((provider) => provider.name === owner?.provider)
    // A refusal resolves with an aborted NavigationFailure; a lost chunk or a throwing guard rejects.
    const refused = await router?.replace({ name: 'logged-out' }).then((failure) => isNavigationFailure(failure, NavigationFailureType.aborted), () => false)
    if (refused && ending === undefined) return
    if (!(await endSession())) {
      if (from !== undefined && router?.currentRoute.value.name === 'logged-out') await router.replace(from).catch(() => undefined)
      toast({ message: t('ui.signOutFailed'), variant: 'danger', action: { label: t('ui.retry'), run: () => void logout(t) } })
    } else if (!leaves && router?.currentRoute.value.name !== 'logged-out') {
      // A page reached meanwhile or a lost chunk: a full load drops it and every state of the old identity.
      location.assign('/logged-out')
    }
  } finally {
    clearTimeout(patience)
    ending = undefined
    signOutState.value = 'idle'
  }
}

/** Sends the logout once per sign-out (from `beforeEnter` or after the navigation) and starts the patience. */
function endSession(): Promise<boolean> {
  if (ending !== undefined) return ending
  signOutState.value = 'ending'
  patience = setTimeout(() => (signOutState.value = 'slow'), 10_000)
  ending = sendLogout()
  return ending
}

/** True when nobody is signed in afterwards, also after a refusal that left nobody (a 401); a throw counts as a refusal. */
async function sendLogout(): Promise<boolean> {
  try {
    await session.logout()
  } catch (error) {
    console.error('session: logout failed', error)
  }
  return session.identity.value === null
}
