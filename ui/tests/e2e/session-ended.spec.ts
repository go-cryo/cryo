import { request } from '@playwright/test'
import { BASE_URL, expect, signIn, test } from './helpers'

// The session ends behind the app (a logout from elsewhere with the same cookie). The server closes
// the socket with 4401 at its next identity re-validation (livewire RevalidateInterval, 60 s, not
// configurable in cryo), so this test waits up to that long. The app then lands on the login page
// once, with no reload or reconnect loop, and signing in again returns to where it was.
test('a session ended behind the app lands on the login page once', async ({ page, context }) => {
  test.setTimeout(150_000)
  const loginLoads: string[] = []
  // Full loads of the login page only; the router's in-page replaces are not landings.
  page.on('request', (sent) => {
    if (sent.isNavigationRequest() && sent.frame() === page.mainFrame() && new URL(sent.url()).pathname === '/login') loginLoads.push(sent.url())
  })
  await signIn(page)
  await page.getByRole('navigation', { name: 'Main' }).getByRole('link', { name: 'Hosts' }).click()
  await expect(page.getByRole('heading', { name: 'Hosts', level: 1 })).toBeVisible()
  loginLoads.length = 0

  await test.step('log the session out through the API from another context', async () => {
    const other = await request.newContext({ baseURL: BASE_URL, storageState: await context.storageState() })
    expect((await other.post('/auth/password/logout')).status()).toBe(204)
    await other.dispose()
  })

  await test.step('the app lands on the login page once', async () => {
    await expect(page).toHaveURL('/login?redirect=%2Fhosts', { timeout: 90_000 })
    await expect(page.getByRole('button', { name: 'Sign in', exact: true })).toBeVisible()
    expect(loginLoads).toHaveLength(1)
  })

  await test.step('signing in again returns to the page, still no second landing', async () => {
    await page.getByRole('textbox', { name: 'User name', exact: true }).fill(process.env.CRYO_ADMIN_USERNAME || 'admin')
    await page.getByRole('textbox', { name: 'Password', exact: true }).fill(process.env.CRYO_ADMIN_PASSWORD || '')
    await page.getByRole('button', { name: 'Sign in', exact: true }).click()
    await expect(page).toHaveURL('/hosts')
    await expect(page.getByRole('heading', { name: 'Hosts', level: 1 })).toBeVisible()
    expect(loginLoads).toHaveLength(1)
  })
})
