import { describe, expect, test } from 'bun:test'
import type { BackupJobItem } from '@/api/types'
import { overview } from './overview'

const job = (name: string, extra: Partial<BackupJobItem> = {}): BackupJobItem => ({
  id: `ns/${name}`, name, namespace: 'ns', type: 's3', schedule: '0 3 * * *', suspend: false, repositoryRef: 'ns/repo', createdAt: '2026-11-01T00:00:00Z',
  effectiveRetention: { keepLast: 1, keepDaily: 7, keepWeekly: 4, keepMonthly: 12 }, ...extra,
})
const run = (status: 'Running' | 'Succeeded' | 'Failed') => ({ id: 'ns/run', jobName: 'x', namespace: 'ns', name: 'run', status })

describe('overview', () => {
  test('counts, the next run and the order', () => {
    const result = overview([
      job('a-ok', { lastRun: run('Succeeded'), nextRun: '2026-11-25T03:00:00+01:00' }),
      job('b-idle', { nextRun: '2026-11-25T01:30:00Z', warnings: [{ code: 'shared_snapshot_group', message: 'shares', jobs: ['ns/a-ok'] }] }),
      job('c-failed', { lastRun: run('Failed'), nextRun: '2026-11-25T05:00:00Z' }),
      job('d-paused', { suspend: true, nextRun: '2026-11-25T00:01:00Z' }),
      job('e-running', { lastRun: run('Running') }),
      job('f-invalid', { type: '' as BackupJobItem['type'], configError: 'psql.stagingVolume: "tmpfs" is not one of pvc, emptyDir' }),
    ])
    expect(result.failing).toBe(1)
    expect(result.running).toBe(1)
    expect(result.suspended).toBe(1)
    expect(result.invalid).toBe(1)
    expect(result.warned).toBe(1)
    // 03:00+01:00 is 02:00Z, after b's 01:30Z; the suspended job's earlier time does not count.
    expect(result.next?.name).toBe('b-idle')
    expect(result.rows.map(row => row.name)).toEqual(['f-invalid', 'c-failed', 'e-running', 'a-ok', 'b-idle', 'd-paused'])
  })

  test('no jobs', () => {
    expect(overview([])).toEqual({ failing: 0, running: 0, suspended: 0, invalid: 0, warned: 0, next: undefined, rows: [] })
  })
})
