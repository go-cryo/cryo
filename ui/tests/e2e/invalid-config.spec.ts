import { execFileSync } from 'node:child_process'
import { NAMESPACE, RUSTFS, expect, seedRepository, signIn, test, uniqueName, write } from './helpers'

/** The YAML of a backup job's ConfigMap, as GitOps writes it. */
function configOf(job: string): string {
  return execFileSync('kubectl', ['get', 'configmap', job, '-n', NAMESPACE, '-o', 'jsonpath={.data.config}'], { encoding: 'utf8' })
}

/** Replaces the YAML of a backup job's ConfigMap behind the API's back, as a GitOps sync does. */
function applyConfig(job: string, config: string): void {
  execFileSync('kubectl', ['patch', 'configmap', job, '-n', NAMESPACE, '--type', 'merge', '-p', JSON.stringify({ data: { config } })])
}

// A GitOps change makes a job's config invalid (an emptyDir staging volume with a storage class): the
// detail page shows the error live, Run now is off, and the edit form names it and fixes it, which clears it live.
test('an invalid GitOps config is shown and fixed through the edit form', async ({ page, api, cleanup }) => {
  const { repository } = await seedRepository(api, cleanup)
  const job = uniqueName('ui-invalid')
  cleanup(`/backupjobs/${NAMESPACE}/${job}`)
  await write(api, 'POST', '/backupjobs', {
    name: job, namespace: NAMESPACE, type: 's3', schedule: '0 0 1 1 *', repositoryRef: `${NAMESPACE}/${repository}`,
    s3: { endpoint: RUSTFS.endpoint, bucket: RUSTFS.bucket, accessKey: RUSTFS.key, secretKey: RUSTFS.key, stagingVolume: 'emptyDir' },
  })
  await signIn(page)
  await page.goto(`/backupjobs/${NAMESPACE}/${job}`)
  await expect(page.getByRole('heading', { name: job, level: 1 })).toBeVisible()
  const runNow = page.locator('[data-action=triggerBackupJob]')
  await expect(runNow).toBeEnabled()

  await test.step('the broken config shows up live and turns Run now off', async () => {
    const valid = configOf(job)
    expect(valid).toMatch(/^ +stagingVolume: emptyDir$/m)
    applyConfig(job, valid.replace(/^( +)stagingVolume: emptyDir$/m, '$1stagingVolume: emptyDir\n$1stagingStorageClassName: fast'))
    const banner = page.locator('#backupjob-config-error')
    await expect(banner).toContainText('s3.stagingStorageClassName: applies to pvc staging only')
    await expect(runNow).toBeDisabled()
  })

  await test.step('the list names the job invalid', async () => {
    await page.goto('/backupjobs')
    await expect(page.locator('[data-config-error]').filter({ hasText: 'applies to pvc staging only' })).toBeVisible()
    await page.getByRole('link', { name: job, exact: true }).click()
    await expect(page.getByRole('heading', { name: job, level: 1 })).toBeVisible()
  })

  await test.step('the edit form names the error and clearing the storage class fixes it', async () => {
    await page.getByRole('link', { name: 'Edit' }).click()
    await expect(page).toHaveURL(`/backupjobs/${NAMESPACE}/${job}/edit`)
    await expect(page.locator('[data-page="backupjobs.edit"] [data-config-error]')).toContainText('s3.stagingStorageClassName: applies to pvc staging only')
    await expect(page.getByRole('combobox', { name: 'Staging volume' })).toHaveValue('emptyDir')
    const storageClass = page.getByRole('textbox', { name: 'Staging storage class' })
    await expect(storageClass).toHaveValue('fast')
    await storageClass.fill('')
    await page.locator('[data-action=updateBackupJob]').click()
    await expect(page).toHaveURL(`/backupjobs/${NAMESPACE}/${job}`)
    await expect(page.locator('[data-config-error]')).toHaveCount(0)
    await expect(runNow).toBeEnabled()
    expect(configOf(job)).not.toContain('stagingStorageClassName')
  })
})

// A GitOps config that misses a required field cannot run; the edit form supplies it. A missing schedule
// is typed in, a missing type is chosen (the s3 block is still stored), a missing s3 block is filled in,
// and each save makes the job valid.
test('a config missing its schedule, type or block is repaired through the edit form', async ({ page, api, cleanup }) => {
  const { repository } = await seedRepository(api, cleanup)
  const job = uniqueName('ui-repair')
  cleanup(`/backupjobs/${NAMESPACE}/${job}`)
  await write(api, 'POST', '/backupjobs', {
    name: job, namespace: NAMESPACE, type: 's3', schedule: '0 0 1 1 *', repositoryRef: `${NAMESPACE}/${repository}`,
    s3: { endpoint: RUSTFS.endpoint, bucket: RUSTFS.bucket, accessKey: RUSTFS.key, secretKey: RUSTFS.key, stagingVolume: 'emptyDir' },
  })
  const valid = configOf(job)
  await signIn(page)
  const edit = page.locator('[data-page="backupjobs.edit"]')
  const save = page.locator('[data-action=updateBackupJob]')

  await test.step('a missing schedule is typed in', async () => {
    applyConfig(job, valid.replace(/^schedule: .*\n/m, ''))
    await page.goto(`/backupjobs/${NAMESPACE}/${job}/edit`)
    await expect(edit.locator('[data-config-error]')).toContainText('schedule: is required')
    await page.getByRole('textbox', { name: 'Schedule' }).fill('0 0 1 1 *')
    await save.click()
    await expect(page).toHaveURL(`/backupjobs/${NAMESPACE}/${job}`)
    await expect(page.locator('[data-config-error]')).toHaveCount(0)
  })

  await test.step('a missing type is chosen', async () => {
    applyConfig(job, configOf(job).replace(/^type: .*\n/m, ''))
    await page.goto(`/backupjobs/${NAMESPACE}/${job}/edit`)
    await expect(edit.locator('[data-config-error]')).toContainText('type')
    await edit.getByRole('radio', { name: 'S3 bucket' }).check()
    await expect(page.getByRole('textbox', { name: 'Bucket' })).toHaveValue(RUSTFS.bucket)
    await save.click()
    await expect(page).toHaveURL(`/backupjobs/${NAMESPACE}/${job}`)
    await expect(page.locator('[data-config-error]')).toHaveCount(0)
    expect(configOf(job)).toMatch(/^type: s3$/m)
  })

  await test.step('a missing s3 block is filled in', async () => {
    applyConfig(job, configOf(job).replace(/^s3:\n(?: +.*\n)*/m, ''))
    await page.goto(`/backupjobs/${NAMESPACE}/${job}/edit`)
    await expect(edit.locator('[data-config-error]')).toContainText('s3: is required')
    await page.getByRole('textbox', { name: 'Endpoint' }).fill(RUSTFS.endpoint)
    await page.getByRole('textbox', { name: 'Bucket' }).fill(RUSTFS.bucket)
    await page.getByRole('textbox', { name: 'Access key' }).fill(RUSTFS.key)
    await page.getByRole('textbox', { name: 'Secret key' }).fill(RUSTFS.key)
    await page.getByRole('combobox', { name: 'Staging volume' }).selectOption('emptyDir')
    await save.click()
    await expect(page).toHaveURL(`/backupjobs/${NAMESPACE}/${job}`)
    await expect(page.locator('[data-config-error]')).toHaveCount(0)
    expect(configOf(job)).toMatch(/^s3:$/m)
  })
})

// YAML that does not parse cannot be read by the form: the edit page says to fix the ConfigMap itself and
// stays read-only, since a save could only answer 409.
test('an unparsable config sends the operator to the ConfigMap', async ({ page, api, cleanup }) => {
  const { repository } = await seedRepository(api, cleanup)
  const job = uniqueName('ui-yaml')
  cleanup(`/backupjobs/${NAMESPACE}/${job}`)
  await write(api, 'POST', '/backupjobs', {
    name: job, namespace: NAMESPACE, type: 's3', schedule: '0 0 1 1 *', repositoryRef: `${NAMESPACE}/${repository}`,
    s3: { endpoint: RUSTFS.endpoint, bucket: RUSTFS.bucket, accessKey: RUSTFS.key, secretKey: RUSTFS.key, stagingVolume: 'emptyDir' },
  })
  applyConfig(job, 'type: [s3\n')
  await signIn(page)
  await page.goto(`/backupjobs/${NAMESPACE}/${job}/edit`)
  const edit = page.locator('[data-page="backupjobs.edit"]')
  await expect(edit.locator('[data-config-error]')).toContainText('Fix the ConfigMap directly')
  await expect(page.getByRole('textbox', { name: 'Schedule' })).toBeDisabled()
  await expect(edit.getByRole('radio')).toHaveCount(0)
  await expect(page.locator('[data-action=updateBackupJob]')).toBeDisabled()
})
