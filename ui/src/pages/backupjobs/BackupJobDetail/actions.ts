// What the detail page can do, for the agent (D24, D48): names equal the livewire call names. Both
// act on the backup job the page shows.
import type { AgentAction } from '@/ui/agent/types'

export const triggerBackupJob: AgentAction = {
  name: 'triggerBackupJob',
  description: 'Starts a run of the backup job on this page now; the run shows up in the runs table and moves to its outcome live.',
  page: 'backupjobs.detail',
  mutating: true,
}

export const deleteBackupJob: AgentAction = {
  name: 'deleteBackupJob',
  description: 'Deletes the backup job on this page (its schedule and ConfigMap) and returns to the list. Snapshots and credential Secrets stay. Use only when the user asks for it.',
  page: 'backupjobs.detail',
  mutating: true,
}

export const actions: AgentAction[] = [triggerBackupJob, deleteBackupJob]
