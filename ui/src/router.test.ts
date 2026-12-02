import { expect, test } from 'bun:test'
import type { RouteRecordRaw } from 'vue-router'
import { routes } from './router'

/** Every record that renders a page, with its full path: an area groups its pages under one parent record. */
const pages = (records: RouteRecordRaw[], parent = ''): { path: string; record: RouteRecordRaw }[] =>
  records.flatMap((record) => {
    const path = record.path.startsWith('/') ? record.path : record.path === '' ? parent : `${parent}/${record.path}`
    return record.children ? pages(record.children, path) : [{ path, record }]
  })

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
  const names = Object.fromEntries(pages(routes).map(({ path, record }) => [path, record.name]))
  for (const [path, name] of Object.entries(kept)) expect(names[path]).toBe(name)
})

test('every route names its page as <area>.<page> and only the auth screens are public', () => {
  for (const { record: route } of pages(routes)) {
    expect(route.meta?.page).toMatch(/^[a-z]+\.[a-zA-Z]+$/)
    expect(route.meta?.public === true).toBe(route.meta?.page?.startsWith('auth.') === true)
  }
})

test('the catch-all comes last', () => {
  expect(routes.at(-1)?.path).toBe('/:catchAll(.*)*')
})

test('every page of an area sits under the record of its list, so the nav link stays current', () => {
  for (const area of ['hosts', 'repositories', 'backupjobs']) {
    const group = routes.find((route) => route.path === `/${area}`)
    expect(group?.children?.find((child) => child.path === '')?.name).toBe(area)
    expect(pages(routes).filter(({ path }) => path.startsWith(`/${area}/`)).every(({ record }) => group?.children?.includes(record))).toBe(true)
  }
})
