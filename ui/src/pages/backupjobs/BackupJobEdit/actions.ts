// What the edit page can do, for the agent (D24, D48): the name equals the livewire call name.
import type { AgentAction } from '@/ui/agent/types'

export const updateBackupJob: AgentAction = {
  name: 'updateBackupJob',
  description: 'Changes the backup job on this page and goes back to it; send only the fields that change. A psql, s3 or pvc block replaces the stored block as a whole, so send it complete.',
  params: {
    schedule: 'Cron expression',
    suspend: 'true stops the schedule',
    repositoryRef: 'namespace/name of the restic repository',
    retention: '{ keepLast, keepDaily, keepWeekly, keepMonthly }',
    deadlineSeconds: 'Seconds a run may take',
    image: 'Worker image override',
    psql: 'The full psql block; an empty password keeps the stored one',
    s3: 'The full s3 block; accessKey and secretKey replace the credentials',
    pvc: 'The full pvc block',
    clearImage: 'true removes the image override (send no image with it)',
    clearRetention: 'true removes the retention, the defaults apply again: keep last 1, daily 7, weekly 4, monthly 12 (send no retention with it)',
    clearDeadlineSeconds: 'true removes the deadline override, the Settings deadline applies (send no deadlineSeconds with it)',
  },
  page: 'backupjobs.edit',
  mutating: true,
}

export const actions: AgentAction[] = [updateBackupJob]
