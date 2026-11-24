import { expect, test } from 'bun:test'
import { routes } from './router'

// The paths and names of the Quasar UI: bookmarks, runbooks and the Playwright suite rely on them.
const kept: Record<string, string> = {
  '/login': 'login',
  '/': 'home',
  '/hosts': 'hosts',
  '/hosts/add': 'host-add',
  '/hosts/:namespace/:name/edit': 'host-edit',
  '/hosts/:namespace/:name': 'host-detail',
  '/backupjobs': 'backupjobs',
  '/backupjobs/add': 'backupjob-add',
  '/backupjobs/:namespace/:name/edit': 'backupjob-edit',
  '/backupjobs/:namespace/:name': 'backupjob-detail',
  '/repositories': 'repositories',
  '/repositories/add': 'repository-add',
  '/repositories/:namespace/:name/edit': 'repository-edit',
  '/repositories/:namespace/:name/snapshots/:snapshotId': 'snapshot-browse',
  '/repositories/:namespace/:name': 'repository-detail',
  '/settings': 'settings',
}

test('every route of the old UI keeps its path and name', () => {
  const names = Object.fromEntries(routes.map((route) => [route.path, route.name]))
  for (const [path, name] of Object.entries(kept)) expect(names[path]).toBe(name)
})

test('every route names its page as <area>.<page> and only the auth screens are public', () => {
  for (const route of routes) {
    expect(route.meta?.page).toMatch(/^[a-z]+\.[a-zA-Z]+$/)
    expect(route.meta?.public === true).toBe(route.meta?.page?.startsWith('auth.') === true)
  }
})

test('the catch-all comes last', () => {
  expect(routes.at(-1)?.path).toBe('/:catchAll(.*)*')
})
