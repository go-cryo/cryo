import { expect, test } from 'bun:test'
import { createI18n } from 'vue-i18n'
import type { BackupJobItem, BackupRunItem } from '@/api/types'
import { newestFirst, repositoryRoute, retentionText, runDuration } from './backupjobs'
import { job } from './messages'

const run = (name: string, startTime?: string, endTime?: string): BackupRunItem => ({ id: name, jobName: 'j', namespace: 'ns', name, status: 'Running', ...(startTime ? { startTime } : {}), ...(endTime ? { endTime } : {}) })

test('runDuration counts to the end, or to now while running', () => {
  expect(runDuration(run('a', '2026-11-25T00:00:00Z', '2026-11-25T00:04:05Z'), new Date())).toBe('4m 05s')
  expect(runDuration(run('b', '2026-11-25T00:00:00Z'), new Date('2026-11-25T00:00:12Z'))).toBe('12s')
  expect(runDuration(run('c'), new Date())).toBe('')
})

test('newestFirst puts a run without a start on top', () => {
  expect(newestFirst([run('old', '2026-11-24T00:00:00Z'), run('new', '2026-11-25T00:00:00Z'), run('pending')]).map(item => item.name)).toEqual(['pending', 'new', 'old'])
})

// The detail page names the policy the worker forgets with: the controller fills every unset interval
// with its default, so no retention is never "every snapshot is kept" (dual major 1).
test('retentionText shows the effective policy and marks the defaults', () => {
  const { t } = createI18n({ legacy: false, locale: 'en', messages: { en: { backupjobs: { job } } } }).global
  const defaults = { keepLast: 1, keepDaily: 7, keepWeekly: 4, keepMonthly: 12 }
  const text = (retention: BackupJobItem['retention'], effectiveRetention = defaults): string => retentionText({ ...(retention ? { retention } : {}), effectiveRetention }, t)
  expect(text(undefined)).toBe('Default: keep last 1, daily 7, weekly 4, monthly 12')
  expect(text({})).toBe('Default: keep last 1, daily 7, weekly 4, monthly 12')
  expect(text({ keepLast: 5 }, { ...defaults, keepLast: 5 })).toBe('Keep last 5, daily 7 (default), weekly 4 (default), monthly 12 (default)')
  expect(text({ keepLast: 2, keepDaily: 3, keepWeekly: 2, keepMonthly: 6 }, { keepLast: 2, keepDaily: 3, keepWeekly: 2, keepMonthly: 6 })).toBe('Keep last 2, daily 3, weekly 2, monthly 6')
  for (const retention of [undefined, {}, { keepLast: 5 }]) expect(text(retention)).not.toContain('every snapshot')
})

test('repositoryRoute links a namespace/name reference only', () => {
  expect(repositoryRoute('ns/repo')).toEqual({ name: 'repository-detail', params: { namespace: 'ns', name: 'repo' } })
  for (const ref of ['', 'repo', 'ns/', '/repo', 'a/b/c']) expect(repositoryRoute(ref)).toBeUndefined()
})
