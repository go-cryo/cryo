// govengers/ui start-project session.ts @ 9fe8ba1
// The app's one session (govengers/ui `session`, D56): login, logout, the identity and the
// livewire pair. The pair is built here, nowhere else. The auth routes are plain HTTP
// (govengers/auth), never livewire.
import { createLivePair } from './api/runtime'
import { createSession, type RedirectProvider, type SessionIdentity } from './ui/session'

/** The OIDC provider (govengers/auth oidc, Name "oidc", PathPrefix /auth/oidc). Listed always, so
 *  an OIDC identity logs out at its provider; the login page offers it only when `/auth/info` says so. */
export const oidc: RedirectProvider = { name: 'oidc', label: 'single sign-on', prefix: '/auth/oidc' }
export const providers: RedirectProvider[] = [oidc]

/** GET /auth/info: which logins the server mounts, and whether OIDC discovery has succeeded yet. */
export interface AuthInfo {
  passwordEnabled: boolean
  oidcEnabled: boolean
  oidcAvailable: boolean
  oidcLoginUrl?: string | undefined
  /** Set when the OIDC configuration is invalid: the OIDC login stays off until a restart with a fixed one. */
  oidcDisabledReason?: string | undefined
}

export async function readAuthInfo(): Promise<AuthInfo> {
  const response = await fetch('/auth/info', { credentials: 'same-origin' })
  if (!response.ok) throw new Error(`GET /auth/info answered ${response.status}`)
  return await response.json() as AuthInfo
}

/** Both logins off: the server acts as a fixed operator identity, there is nothing to sign out of. */
export const isAnonymous = (identity: SessionIdentity | null): boolean => identity?.provider === 'anonymous'

export const session = createSession({
  providers,
  createPair: (identity, onUnauthorized) => createLivePair({
    identity: () => identity,
    client: { baseURL: '/api/v1', onUnauthorized },
    connection: { url: () => `${location.protocol === 'https:' ? 'wss' : 'ws'}://${location.host}/api/v1/socket`, onUnauthorized },
  }),
  // A 401 or 4401 left nobody: a full load of the login page drops every state of the old identity.
  onSignedOut: () => window.location.assign(`/login?redirect=${encodeURIComponent(location.pathname + location.search)}`),
})
