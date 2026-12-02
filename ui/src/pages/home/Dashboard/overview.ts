// The figures of the overview, from the live list of backup jobs (Dashboard.vue shows them).
import type { BackupJobItem, BackupRunStatus } from '@/api/types'

export interface Overview {
  failing: number
  running: number
  suspended: number
  /** Jobs whose stored config is invalid: they are not scheduled. */
  invalid: number
  /** Jobs with a warning: they run, but something about them needs the operator. */
  warned: number
  /** The job whose next scheduled run comes first; suspended jobs never run. */
  next: (BackupJobItem & { nextRun: string }) | undefined
  /** Invalid configs first, then failed last runs, then running, then the rest; by namespace/name inside each group. */
  rows: BackupJobItem[]
}

const rank: Record<BackupRunStatus, number> = { Failed: 0, Running: 1, Succeeded: 2 }
const rankOf = (job: BackupJobItem): number => (job.configError ? -1 : rank[job.lastRun?.status ?? 'Succeeded'])

export function overview(jobs: BackupJobItem[]): Overview {
  const status = (value: BackupRunStatus) => jobs.filter(job => job.lastRun?.status === value).length
  return {
    failing: status('Failed'),
    running: status('Running'),
    suspended: jobs.filter(job => job.suspend).length,
    invalid: jobs.filter(job => job.configError).length,
    warned: jobs.filter(job => (job.warnings?.length ?? 0) > 0).length,
    next: jobs
      .filter((job): job is BackupJobItem & { nextRun: string } => !job.suspend && job.nextRun !== undefined)
      .sort((a, b) => Date.parse(a.nextRun) - Date.parse(b.nextRun))[0],
    rows: [...jobs].sort((a, b) => rankOf(a) - rankOf(b) || a.id.localeCompare(b.id)),
  }
}
