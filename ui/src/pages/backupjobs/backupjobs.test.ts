import { expect, test } from 'bun:test'
import type { BackupRunItem } from '@/api/types'
import { newestFirst, runDuration } from './backupjobs'

const run = (name: string, startTime?: string, endTime?: string): BackupRunItem => ({ id: name, jobName: 'j', namespace: 'ns', name, status: 'Running', ...(startTime ? { startTime } : {}), ...(endTime ? { endTime } : {}) })

test('runDuration counts to the end, or to now while running', () => {
  expect(runDuration(run('a', '2026-11-25T00:00:00Z', '2026-11-25T00:04:05Z'), new Date())).toBe('4m 05s')
  expect(runDuration(run('b', '2026-11-25T00:00:00Z'), new Date('2026-11-25T00:00:12Z'))).toBe('12s')
  expect(runDuration(run('c'), new Date())).toBe('')
})

test('newestFirst puts a run without a start on top', () => {
  expect(newestFirst([run('old', '2026-11-24T00:00:00Z'), run('new', '2026-11-25T00:00:00Z'), run('pending')]).map(item => item.name)).toEqual(['pending', 'new', 'old'])
})
