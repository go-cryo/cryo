import { ANONYMOUS_BASE_URL, expect, test } from './helpers'

// The second controller of hack/playwright-up.sh runs with every login off (namespace cryo-ui-anon,
// seeded with the host anonymous-host): no login, nothing to sign out of, the data is there.
test.use({ baseURL: ANONYMOUS_BASE_URL })

test('anonymous mode: no login, no sign-out, data visible', async ({ page }) => {
  test.skip(!ANONYMOUS_BASE_URL, 'CRYO_ANONYMOUS_BASE_URL is not set: run hack/playwright-up.sh first')
  await page.goto('/login')
  await expect(page).toHaveURL('/')
  await expect(page.getByRole('heading', { name: 'Overview', level: 1 })).toBeVisible()
  const nav = page.getByRole('navigation', { name: 'Main' })
  await expect(nav.getByRole('button', { name: 'Sign out' })).toHaveCount(0)
  await expect(nav.getByText(/^Signed in as/)).toHaveCount(0)
  await nav.getByRole('link', { name: 'Hosts' }).click()
  await expect(page.getByRole('link', { name: 'anonymous-host', exact: true })).toBeVisible()
})
