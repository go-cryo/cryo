// What the edit-host page can do, for the agent (D24, D48): names equal the livewire call names.
// HostEdit.vue binds the handler while it is mounted; it acts on the host the page edits.
import type { AgentAction } from '@/ui/agent/types'

export const updateHost: AgentAction = {
  name: 'updateHost',
  description: 'Changes the repository host on this page; send only the values that change. An empty value keeps the current one, nothing can be cleared.',
  params: {
    baseUrl: 'Base URL; its scheme (s3:, sftp:, rest:, or none for a local path) sets the type',
    awsAccessKeyId: 'S3 access key ID',
    awsSecretAccessKey: 'S3 secret access key',
    awsDefaultRegion: 'S3 region',
  },
  page: 'hosts.edit',
  mutating: true,
}

export const actions: AgentAction[] = [updateHost]
