import { NAMESPACE, expect, seedRepository, signIn, test } from './helpers'

// A repository restic cannot create on its host reads as failed, and its snapshot read says why.
// Deterministic here: a local host under a path the nonroot controller cannot create, so every
// initialization attempt fails within seconds and the repository stays failed.
test('a repository whose initialization failed says why, Retry included', async ({ page, api, cleanup }) => {
  const { repository } = await seedRepository(api, cleanup, '/nonwritable')
  await signIn(page)
  await page.goto(`/repositories/${NAMESPACE}/${repository}`)
  await expect(page.locator('[data-initialization=failed]')).toBeVisible()
  await page.getByRole('button', { name: 'List snapshots' }).click()
  const banner = page.getByRole('alert').filter({ hasText: 'Cryo could not create the repository on its host:' })
  await expect(banner).toBeVisible()
  // Retry reads again and meets the same 409 conflict.
  const retried = page.waitForResponse((response) => response.url().endsWith(`/repositories/${NAMESPACE}/${repository}/snapshots`))
  await banner.getByRole('button', { name: 'Retry' }).click()
  expect((await retried).status()).toBe(409)
  await expect(banner).toBeVisible()
  await expect(page.getByRole('table', { name: 'Snapshots, newest first' })).toHaveCount(0)
})
