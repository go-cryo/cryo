import { NAMESPACE, expect, seedRepository, signIn, test } from './helpers'

// A host that a repository references cannot be deleted: its dialog names the repository and
// offers Close only. Once the repository is gone the same dialog deletes the host.
test('host delete is blocked while a repository references it', async ({ page, api, cleanup }) => {
  const { host, repository } = await seedRepository(api, cleanup)
  await signIn(page)
  await page.goto(`/hosts/${NAMESPACE}/${host}`)

  await test.step('blocked: the dialog lists the repository and cannot delete', async () => {
    await page.getByRole('button', { name: 'Delete', exact: true }).click()
    const dialog = page.getByRole('dialog', { name: `${host} is in use` })
    await expect(dialog.getByRole('link', { name: `${NAMESPACE}/${repository}` })).toBeVisible()
    await expect(dialog.getByRole('button', { name: 'Delete host' })).toHaveCount(0)
    await dialog.getByRole('link', { name: `${NAMESPACE}/${repository}` }).click()
  })

  await test.step('delete the repository', async () => {
    await expect(page).toHaveURL(`/repositories/${NAMESPACE}/${repository}`)
    await page.getByRole('button', { name: 'Delete', exact: true }).click()
    await page.getByRole('dialog').getByRole('button', { name: 'Delete repository' }).click()
    await expect(page.getByRole('status').getByText(`Repository ${repository} deleted`)).toBeVisible()
  })

  await test.step('allowed: the host is deleted', async () => {
    await page.getByRole('navigation', { name: 'Main' }).getByRole('link', { name: 'Hosts' }).click()
    await page.getByRole('link', { name: host, exact: true }).click()
    await expect(page.getByRole('table', { name: 'Repositories on this host' })).toHaveCount(0)
    await page.getByRole('button', { name: 'Delete', exact: true }).click()
    await page.getByRole('dialog', { name: `Delete ${host}?` }).getByRole('button', { name: 'Delete host' }).click()
    await expect(page).toHaveURL('/hosts')
    await expect(page.getByRole('status').getByText(`Host ${host} deleted`)).toBeVisible()
    await expect(page.getByRole('link', { name: host, exact: true })).toHaveCount(0)
  })
})
