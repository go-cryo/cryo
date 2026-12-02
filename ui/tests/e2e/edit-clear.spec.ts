import { NAMESPACE, RUSTFS, expect, seedRepository, signIn, test, uniqueName, write } from './helpers'

// Remove override in the job edit form drops a stored field: after Save and a reload the job has
// no image of its own any more, while the deadline it also overrides stays.
test('a removed image override is gone after reload', async ({ page, api, cleanup }) => {
  const { repository } = await seedRepository(api, cleanup)
  const job = uniqueName('ui-job')
  const image = 'localhost:5001/cryo-s3:test'
  cleanup(`/backupjobs/${NAMESPACE}/${job}`)
  await write(api, 'POST', '/backupjobs', {
    name: job, namespace: NAMESPACE, type: 's3', schedule: '0 0 1 1 *', repositoryRef: `${NAMESPACE}/${repository}`,
    image, deadlineSeconds: 900,
    s3: { endpoint: RUSTFS.endpoint, bucket: RUSTFS.bucket, accessKey: RUSTFS.key, secretKey: RUSTFS.key, stagingVolume: 'emptyDir' },
  })
  await signIn(page)
  await page.goto(`/backupjobs/${NAMESPACE}/${job}/edit`)
  const imageField = page.getByRole('textbox', { name: 'Image', exact: true })
  const clearImage = page.locator('[data-clear=image]')

  await test.step('remove the image override and save', async () => {
    await expect(imageField).toHaveValue(image)
    await clearImage.click()
    await expect(imageField).toBeDisabled()
    await expect(clearImage).toHaveText('Keep override')
    await page.locator('[data-action=updateBackupJob]').click()
    await expect(page).toHaveURL(`/backupjobs/${NAMESPACE}/${job}`)
  })

  await test.step('after reload the image is gone and the deadline kept', async () => {
    await page.reload()
    await expect(page.getByRole('heading', { name: job, level: 1 })).toBeVisible()
    await expect(page.getByRole('main')).toContainText('(900 s)')
    await expect(page.getByRole('main')).not.toContainText(image)
    await page.getByRole('link', { name: 'Edit' }).click()
    await expect(imageField).toHaveValue('')
    await expect(clearImage).toHaveCount(0)
    await expect(page.getByRole('spinbutton', { name: 'Deadline in seconds' })).toHaveValue('900')
  })
})
