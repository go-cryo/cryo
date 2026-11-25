import { NAMESPACE, expect, seedRepository, signIn, test } from './helpers'

// A repository the controller has not initialized yet answers its snapshot read with "still being
// initialized". Deterministic here: a local host under a path the nonroot controller cannot create,
// so the initialization keeps failing and the repository never leaves that state.
test('a repository still initializing says so, Retry included', async ({ page, api, cleanup }) => {
  const { repository } = await seedRepository(api, cleanup, '/nonwritable')
  await signIn(page)
  await page.goto(`/repositories/${NAMESPACE}/${repository}`)
  await page.getByRole('button', { name: 'List snapshots' }).click()
  const banner = page.getByRole('status').filter({ hasText: 'Repository is still being initialized.' })
  await expect(banner).toBeVisible()
  // Retry reads again and meets the same 409 in_progress.
  const retried = page.waitForResponse((response) => response.url().endsWith(`/repositories/${NAMESPACE}/${repository}/snapshots`))
  await banner.getByRole('button', { name: 'Retry' }).click()
  expect((await retried).status()).toBe(409)
  await expect(banner).toBeVisible()
  await expect(page.getByRole('table', { name: 'Snapshots, newest first' })).toHaveCount(0)
})
