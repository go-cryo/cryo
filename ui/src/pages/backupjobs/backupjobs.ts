// What the backup job pages derive from the API's items: the tone of a run's state, a run's
// duration and the newest-first order of runs.
import type { BackupRunItem, BackupRunStatus } from '@/api/types'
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
