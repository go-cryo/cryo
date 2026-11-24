// What the add-host page can do, for the agent (D24, D48): names equal the livewire call names.
// HostCreate.vue binds the handler while it is mounted.
import type { AgentAction } from '@/ui/agent/types'

export const createHost: AgentAction = {
  name: 'createHost',
  description: 'Adds a repository host (a Kubernetes Secret) and opens it. The type follows the base URL: s3:, sftp:, rest: or a local path; the AWS fields only for S3.',
  params: {
    name: 'Secret name, a Kubernetes name',
    namespace: 'Namespace; empty for the namespace the controller watches',
    baseUrl: 'Base URL, e.g. s3:https://s3.example.com',
    awsAccessKeyId: 'S3 access key ID',
    awsSecretAccessKey: 'S3 secret access key',
    awsDefaultRegion: 'S3 region',
  },
  page: 'hosts.create',
  mutating: true,
}

export const actions: AgentAction[] = [createHost]
