import { NAMESPACE, RUSTFS, expect, seedRepository, signIn, test, uniqueName, write } from './helpers'

const s3 = { endpoint: RUSTFS.endpoint, bucket: RUSTFS.bucket, accessKey: RUSTFS.key, secretKey: RUSTFS.key, stagingVolume: 'emptyDir' }

// The detail page names the policy the worker forgets with: a job without retention runs with the
// defaults, an interval it sets replaces only that default, and removing the retention brings the
// defaults back. It never claims that every snapshot is kept.
test('the retention shown is the effective policy', async ({ page, api, cleanup }) => {
  const { repository } = await seedRepository(api, cleanup)
  const job = uniqueName('ui-keep')
  cleanup(`/backupjobs/${NAMESPACE}/${job}`)
  await write(api, 'POST', '/backupjobs', { name: job, namespace: NAMESPACE, type: 's3', schedule: '0 0 1 1 *', repositoryRef: `${NAMESPACE}/${repository}`, s3 })
  await signIn(page)
  await page.goto(`/backupjobs/${NAMESPACE}/${job}`)
  const retention = page.locator('[data-retention]')

  await test.step('no retention shows the defaults', async () => {
    await expect(retention).toHaveText('Default: keep last 1, daily 7, weekly 4, monthly 12')
  })

  await test.step('keep last 5 replaces that default only', async () => {
    await page.getByRole('link', { name: 'Edit' }).click()
    await page.getByRole('spinbutton', { name: 'Keep last' }).fill('5')
    await page.locator('[data-action=updateBackupJob]').click()
    await expect(page).toHaveURL(`/backupjobs/${NAMESPACE}/${job}`)
    await expect(retention).toHaveText('Keep last 5, daily 7 (default), weekly 4 (default), monthly 12 (default)')
  })

  await test.step('removing the retention says the defaults apply again', async () => {
    await page.getByRole('link', { name: 'Edit' }).click()
    await page.locator('[data-clear=retention]').click()
    await expect(page.locator('[data-page="backupjobs.edit"]')).toContainText('the defaults apply again, keep last 1, daily 7, weekly 4, monthly 12')
    await page.locator('[data-action=updateBackupJob]').click()
    await expect(page).toHaveURL(`/backupjobs/${NAMESPACE}/${job}`)
    await expect(retention).toHaveText('Default: keep last 1, daily 7, weekly 4, monthly 12')
  })
})

// Two jobs that back up the same bucket into one repository prune each other's snapshots: both carry
// the warning on the list and the overview, and the detail names the other job.
test('jobs sharing a snapshot group are warned', async ({ page, api, cleanup }) => {
  const { repository } = await seedRepository(api, cleanup)
  const [first, second] = [uniqueName('ui-share-a'), uniqueName('ui-share-b')]
  for (const job of [first, second]) {
    cleanup(`/backupjobs/${NAMESPACE}/${job}`)
    await write(api, 'POST', '/backupjobs', { name: job, namespace: NAMESPACE, type: 's3', schedule: '0 0 1 1 *', repositoryRef: `${NAMESPACE}/${repository}`, s3 })
  }
  await signIn(page)

  // The list's warning line names the other job, so a row is found by its own name link.
  const row = (job: string) => page.getByRole('row').filter({ has: page.getByRole('link', { name: job, exact: true }) })
  await test.step('the overview and the list badge both jobs', async () => {
    for (const job of [first, second]) await expect(row(job).locator('[data-warning=shared_snapshot_group]')).toBeVisible()
    await page.goto('/backupjobs')
    await expect(row(first).locator('[data-warning=shared_snapshot_group]')).toContainText(`with ${NAMESPACE}/${second}`)
  })

  await test.step('the detail names the other job and links it', async () => {
    await page.goto(`/backupjobs/${NAMESPACE}/${first}`)
    const banner = page.locator('[role=status][data-warning=shared_snapshot_group]')
    await expect(banner).toContainText('Give every backup job its own repository')
    await banner.getByRole('link', { name: `${NAMESPACE}/${second}` }).click()
    await expect(page.getByRole('heading', { name: second, level: 1 })).toBeVisible()
  })
})
