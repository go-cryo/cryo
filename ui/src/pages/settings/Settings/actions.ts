// govengers/ui SettingsPage @ 9fe8ba1
// What the settings page can do, for the agent (D24, D48): the name equals the livewire call name.
// Settings.vue binds a handler to it with useAgentAction while it is mounted.
import type { AgentAction } from '@/ui/agent/types'

export const updateSettings: AgentAction = {
  name: 'updateSettings',
  description: 'Changes the defaults of every backup job. Send only the fields to change.',
  params: {
    defaultStorageClassName: 'Storage class of the staging PVC for jobs without their own; empty uses the cluster default',
    defaultRetention: 'restic forget policy prefilled for new backup jobs (existing jobs keep their own): { keepLast, keepDaily, keepWeekly, keepMonthly }, each a whole number >= 0',
    jobTTLSeconds: 'Seconds finished worker Jobs (the run history) are kept; 0 uses the default of 604800',
    jobDeadlineSeconds: 'Seconds a run may take, retries included, before it fails; more than 0',
    clearDefaultRetention: 'true removes the default retention (send no defaultRetention with it)',
  },
  page: 'settings.general',
  mutating: true,
}

export const actions: AgentAction[] = [updateSettings]
