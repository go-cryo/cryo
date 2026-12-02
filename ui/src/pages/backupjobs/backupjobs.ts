// What the backup job pages derive from the API's items: the tone of a run's state, a run's
// duration, the newest-first order of runs, the retention the worker applies and the route of a
// job's repository.
import type { RouteLocationRaw } from 'vue-router'
import type { BackupJobItem, BackupJobType, BackupRunItem, BackupRunStatus } from '@/api/types'
import { formatSpan } from '@/ui/format'

export const runTone: Record<BackupRunStatus, 'accent' | 'success' | 'danger'> = { Running: 'accent', Succeeded: 'success', Failed: 'danger' }

/** "4m 05s" from the run's start to its end, or to now while it runs; empty without a start. */
export function runDuration(run: BackupRunItem, now: Date): string {
  if (run.startTime === undefined) return ''
  const end = run.endTime === undefined ? now.getTime() : Date.parse(run.endTime)
  return formatSpan((end - Date.parse(run.startTime)) / 1000)
}

/** Newest first; a run without a start (not yet scheduled) on top. */
export function newestFirst(runs: BackupRunItem[]): BackupRunItem[] {
  const start = (run: BackupRunItem): number => (run.startTime === undefined ? Infinity : Date.parse(run.startTime))
  return [...runs].sort((a, b) => start(b) - start(a))
}

/** The types cryo runs; a stored config may name none or another one (an invalid config). */
export const jobTypes = ['psql', 's3', 'pvc'] as const satisfies readonly BackupJobType[]
export const knownType = (type: string | undefined): type is BackupJobType => jobTypes.includes(type as BackupJobType)

const retentionKeys = ['keepLast', 'keepDaily', 'keepWeekly', 'keepMonthly'] as const

/**
 * The retention the worker forgets with, as one line: effectiveRetention, every interval the job
 * does not set marked as the default (the controller fills in last 1, daily 7, weekly 4, monthly 12).
 */
export function retentionText(job: Pick<BackupJobItem, 'retention' | 'effectiveRetention'>, t: (key: string, named?: Record<string, unknown>) => string): string {
  const own = (key: (typeof retentionKeys)[number]): boolean => (job.retention?.[key] ?? 0) > 0
  const parts = retentionKeys.map(key => t(`backupjobs.job.retention.${key}`, { n: job.effectiveRetention[key] ?? 0 }))
  if (!retentionKeys.some(own)) return t('backupjobs.job.retention.defaults', { policy: parts.join(', ') })
  const marked = retentionKeys.map((key, index) => (own(key) ? parts[index] : t('backupjobs.job.retention.default', { part: parts[index] })))
  return t('backupjobs.job.retention.policy', { policy: marked.join(', ') })
}

/** The repository page of a `namespace/name` reference; none for a reference without both (an invalid config). */
export function repositoryRoute(ref: string): RouteLocationRaw | undefined {
  const [namespace, name, ...rest] = ref.split('/')
  return namespace && name && rest.length === 0 ? { name: 'repository-detail', params: { namespace, name } } : undefined
}
