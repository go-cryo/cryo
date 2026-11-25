import type { Page } from '@playwright/test'
import { NAMESPACE, RUSTFS, expect, signIn, test, uniqueName } from './helpers'

// The whole backup lifecycle through the browser against the in-cluster controller and RustFS:
// sign in, host, repository, S3 backup job, Run now, the run succeeding by push, the snapshot
// browsed, sign out. One ordered test: every step needs the server state of the one before.

/** Marks the page so noReload can tell that it was never loaded again. */
const markLoaded = (page: Page): Promise<void> => page.evaluate(() => { Object.assign(window, { cryoLoaded: true }) })
const noReload = async (page: Page): Promise<void> => {
  expect(await page.evaluate(() => 'cryoLoaded' in window), `${page.url()} was reloaded`).toBe(true)
}

test('full backup lifecycle with the password login', async ({ page, context, cleanup }) => {
  test.setTimeout(240_000)
  const host = uniqueName('ui-host')
  const repository = uniqueName('ui-repo')
  const job = uniqueName('ui-job')
  // Distinct per run, so the settings form always has a change to save.
  const keepLast = String(10 + Math.floor(Math.random() * 90))
  cleanup(`/hosts/${NAMESPACE}/${host}`)
  cleanup(`/repositories/${NAMESPACE}/${repository}`)
  cleanup(`/backupjobs/${NAMESPACE}/${job}`)
  const nav = page.getByRole('navigation', { name: 'Main' })
  const field = (name: string) => page.getByRole('textbox', { name, exact: true })

  await test.step('sign in', async () => {
    await signIn(page)
  })

  await test.step('set the default retention', async () => {
    await nav.getByRole('link', { name: 'Settings' }).click()
    await page.getByRole('spinbutton', { name: 'Keep last' }).fill(keepLast)
    await page.getByRole('button', { name: 'Save' }).click()
    await expect(page.getByRole('status').getByText('Settings saved')).toBeVisible()
  })

  await test.step('add a RustFS host', async () => {
    await nav.getByRole('link', { name: 'Hosts' }).click()
    // first(): the header's link; an empty list repeats it in its empty state.
    await page.getByRole('link', { name: 'Add host' }).first().click()
    await field('Name').fill(host)
    await field('Namespace').fill(NAMESPACE)
    await field('Base URL').fill(RUSTFS.baseUrl)
    await expect(page.getByText('Type: S3')).toBeVisible()
    await field('Access key ID').fill(RUSTFS.key)
    await field('Secret access key').fill(RUSTFS.key)
    await page.getByRole('button', { name: 'Add host' }).click()
    await expect(page).toHaveURL(`/hosts/${NAMESPACE}/${host}`)
    await expect(page.getByRole('status').getByText(`Host ${host} added`)).toBeVisible()
  })

  await test.step('add a repository from the host, which comes preselected', async () => {
    await page.getByRole('link', { name: 'Add repository' }).click()
    await expect(page.getByRole('combobox', { name: 'Host' })).toHaveValue(`${NAMESPACE}/${host}`)
    await field('Name').fill(repository)
    await field('Namespace').fill(NAMESPACE)
    await field('Path').fill(repository)
    await field('Restic password').fill('ui-e2e-password')
    await page.getByRole('button', { name: 'Add repository' }).click()
    await expect(page).toHaveURL(`/repositories/${NAMESPACE}/${repository}`)
    await expect(page.getByRole('status').getByText(`Repository ${repository} added`)).toBeVisible()
  })

  await test.step('add an S3 backup job, retention prefilled from the settings', async () => {
    await nav.getByRole('link', { name: 'Backup Jobs' }).click()
    await page.getByRole('link', { name: 'Add backup job' }).first().click()
    await field('Name').fill(job)
    await field('Namespace').fill(NAMESPACE)
    await page.getByRole('radio', { name: 'S3 bucket' }).check()
    await field('Schedule').fill('0 0 1 1 *')
    await page.getByRole('combobox', { name: 'Repository' }).selectOption(`${NAMESPACE}/${repository}`)
    await field('Endpoint').fill(RUSTFS.endpoint)
    await field('Bucket').fill(RUSTFS.bucket)
    await field('Access key').fill(RUSTFS.key)
    await field('Secret key').fill(RUSTFS.key)
    await page.getByRole('combobox', { name: 'Staging volume' }).selectOption('emptyDir')
    await expect(page.getByRole('spinbutton', { name: 'Keep last' })).toHaveValue(keepLast)
    await page.getByRole('button', { name: 'Add backup job' }).click()
    await expect(page).toHaveURL(`/backupjobs/${NAMESPACE}/${job}`)
  })

  // The jobs list stays open in a second tab, so its Last run column has to follow by push too.
  const list = await context.newPage()
  const listRow = list.getByRole('row').filter({ has: list.getByRole('link', { name: job, exact: true }) })
  let run = ''

  await test.step('Run now names the run in its toast', async () => {
    await list.goto('/backupjobs')
    await expect(listRow).toContainText('Never run')
    await markLoaded(list)
    await markLoaded(page)
    await page.getByRole('button', { name: 'Run now' }).click()
    const toast = page.getByRole('status').getByText(/^Started run \S+$/)
    await expect(toast).toBeVisible()
    run = (await toast.innerText()).replace('Started run ', '')
  })

  await test.step('the run turns Succeeded live, on the job and in the jobs list', async () => {
    const runRow = page.getByRole('table', { name: 'Runs' }).getByRole('row').filter({ hasText: run })
    await expect(runRow).toContainText(/Succeeded|Failed/, { timeout: 180_000 })
    await expect(runRow).toContainText('Succeeded')
    await expect(listRow).toContainText('Succeeded')
    await noReload(page)
    await noReload(list)
    await list.close()
  })

  await test.step('the repository lists the snapshot', async () => {
    await nav.getByRole('link', { name: 'Repositories' }).click()
    await page.getByRole('link', { name: repository, exact: true }).click()
    await page.getByRole('button', { name: 'List snapshots' }).click()
    const browse = page.getByRole('link', { name: /^Browse files/ })
    // The controller may still be initializing the repository on its side: Refresh until restic answers.
    await expect(async () => {
      if (!(await browse.isVisible())) await page.getByRole('button', { name: 'Refresh' }).click()
      await expect(browse).toBeVisible({ timeout: 5_000 })
    }).toPass({ timeout: 60_000 })
    await expect(browse).toHaveCount(1)
    await browse.click()
  })

  await test.step('browse into a folder of the snapshot', async () => {
    await expect(page.getByRole('heading', { name: /^Snapshot / })).toBeVisible()
    await expect(page.getByRole('table', { name: 'Files and folders in /' })).toBeVisible()
    await page.getByRole('link', { name: 'staging', exact: true }).click()
    await expect(page).toHaveURL(/\?path=\/staging$/)
    await page.getByRole('link', { name: 's3-backup', exact: true }).click()
    await expect(page.getByRole('table', { name: 'Files and folders in /staging/s3-backup' })).toBeVisible()
    await expect(page.getByRole('navigation', { name: 'Path in the snapshot' }).getByRole('link', { name: 'Root' })).toBeVisible()
  })

  await test.step('sign out', async () => {
    await nav.getByRole('button', { name: 'Sign out' }).click()
    await expect(page).toHaveURL('/logged-out')
    await page.goto('/backupjobs')
    await expect(page).toHaveURL(/\/login\?redirect=/)
  })
})
