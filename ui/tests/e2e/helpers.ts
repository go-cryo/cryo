import { type APIRequestContext, type Page, test as base, expect, request } from '@playwright/test'

// hack/playwright-up.sh writes these to ui/.e2e-env; `just test-ui` exports them.
export const ADMIN_USERNAME = process.env.CRYO_ADMIN_USERNAME || 'admin'
export const ADMIN_PASSWORD = process.env.CRYO_ADMIN_PASSWORD || ''
export const NAMESPACE = process.env.CRYO_NAMESPACE || 'cryo-ui'
export const BASE_URL = process.env.CRYO_BASE_URL || 'http://localhost:8080'
export const ANONYMOUS_BASE_URL = process.env.CRYO_ANONYMOUS_BASE_URL || ''

// RustFS in the cryo-ui namespace, seeded by hack/playwright-up.sh: cryo-repo holds the restic
// repositories, test-source is the bucket the S3 job backs up (one file, test-file.txt).
export const RUSTFS = { baseUrl: 's3:http://rustfs:9000/cryo-repo', endpoint: 'http://rustfs:9000', bucket: 'test-source', key: 'rustfsadmin' }

/** A Kubernetes name unique to this run, so a suite run twice against one stack never collides. */
export function uniqueName(prefix: string): string {
  return `${prefix}-${Date.now().toString(36)}${Math.floor(Math.random() * 1296).toString(36)}`
}

/** Signs in through the login form and waits for the overview. */
export async function signIn(page: Page): Promise<void> {
  if (!ADMIN_PASSWORD) throw new Error('CRYO_ADMIN_PASSWORD is not set: run hack/playwright-up.sh first')
  await page.goto('/login')
  await page.getByRole('textbox', { name: 'User name', exact: true }).fill(ADMIN_USERNAME)
  await page.getByRole('textbox', { name: 'Password', exact: true }).fill(ADMIN_PASSWORD)
  await page.getByRole('button', { name: 'Sign in', exact: true }).click()
  await expect(page.getByRole('heading', { name: 'Overview', level: 1 })).toBeVisible()
}

/** An API client with its own admin session, for setup and teardown outside the browser. */
export async function adminApi(): Promise<APIRequestContext> {
  const api = await request.newContext({ baseURL: BASE_URL })
  const response = await api.post('/auth/password/login', { data: { identifier: ADMIN_USERNAME, password: ADMIN_PASSWORD } })
  expect(response.status(), 'admin login').toBe(200)
  return api
}

/** An API write as the generated clients send it, with an Idempotency-Key; fails unless it answers 2xx. */
export async function write(api: APIRequestContext, method: 'POST' | 'PUT' | 'DELETE', path: string, data?: unknown): Promise<void> {
  const response = await api.fetch(`/api/v1${path}`, { method, data, headers: { 'Idempotency-Key': crypto.randomUUID() } })
  expect(response.ok(), `${method} ${path}: ${response.status()} ${await response.text()}`).toBe(true)
}

type Fixtures = {
  /** The admin API client (adminApi). */
  api: APIRequestContext
  /** Registers an API path to DELETE after the test, latest first; a 404 there is fine (the test deleted it). */
  cleanup: (path: string) => void
}

export const test = base.extend<Fixtures>({
  // The server's Content-Security-Policy must fit the built UI: a violation the browser logs fails the test.
  page: async ({ page }, use) => {
    const violations: string[] = []
    page.on('console', (message) => {
      if (message.type() === 'error' && message.text().includes('Content Security Policy')) violations.push(message.text())
    })
    await use(page)
    expect(violations, 'Content-Security-Policy violations').toEqual([])
  },
  api: async ({}, use) => {
    const api = await adminApi()
    await use(api)
    await api.dispose()
  },
  cleanup: async ({ api }, use) => {
    const paths: string[] = []
    await use((path) => { paths.push(path) })
    for (const path of paths.reverse()) {
      const response = await api.delete(`/api/v1${path}`, { headers: { 'Idempotency-Key': crypto.randomUUID() } })
      expect([204, 404], `teardown DELETE ${path}`).toContain(response.status())
    }
  },
})

export { expect }

/** A RustFS host and a repository on it, created through the API and deleted after the test. */
export async function seedRepository(api: APIRequestContext, cleanup: (path: string) => void, baseUrl = RUSTFS.baseUrl): Promise<{ host: string; repository: string }> {
  const host = uniqueName('ui-host')
  const repository = uniqueName('ui-repo')
  cleanup(`/hosts/${NAMESPACE}/${host}`)
  cleanup(`/repositories/${NAMESPACE}/${repository}`)
  const credentials = baseUrl.startsWith('s3:') ? { awsAccessKeyId: RUSTFS.key, awsSecretAccessKey: RUSTFS.key } : {}
  await write(api, 'POST', '/hosts', { name: host, namespace: NAMESPACE, baseUrl, ...credentials })
  await write(api, 'POST', '/repositories', { name: repository, namespace: NAMESPACE, hostRef: `${NAMESPACE}/${host}`, path: repository, resticPassword: 'ui-e2e-password' })
  return { host, repository }
}
