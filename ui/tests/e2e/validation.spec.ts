import { NAMESPACE, expect, seedRepository, signIn, test, uniqueName } from './helpers'

// The server rejects an unparsable cron expression; the form shows its reason at the schedule field.
test('an invalid cron shows the readable message at the schedule field', async ({ page, api, cleanup }) => {
  const { repository } = await seedRepository(api, cleanup)
  const job = uniqueName('ui-job')
  cleanup(`/backupjobs/${NAMESPACE}/${job}`) // only if the form wrongly accepted it
  const field = (name: string) => page.getByRole('textbox', { name, exact: true })
  await signIn(page)
  await page.goto('/backupjobs/add')
  await field('Name').fill(job)
  await field('Namespace').fill(NAMESPACE)
  await page.getByRole('radio', { name: 'PostgreSQL' }).check()
  await field('Schedule').fill('every night')
  await page.getByRole('combobox', { name: 'Repository' }).selectOption(`${NAMESPACE}/${repository}`)
  await field('Hostname').fill('postgres')
  await field('Database').fill('app')
  await field('User name').fill('app')
  await field('Password').fill('app')
  await page.getByRole('button', { name: 'Add backup job' }).click()

  await expect(field('Schedule')).toHaveAttribute('aria-invalid', 'true')
  await expect(field('Schedule')).toHaveAccessibleDescription(/must be a valid cron expression such as 0 3 \* \* \*/)
  await expect(page).toHaveURL('/backupjobs/add')
})
