// What repositories.create can do, for the agent (D24, D48); bound by the page while it is mounted.
import type { AgentAction } from '@/ui/agent/types'

export const createRepository: AgentAction = {
  name: 'createRepository',
  description: 'Adds a restic repository at a path on a host; the controller initializes it in the background.',
  params: {
    name: 'The name of the repository Secret (a Kubernetes name)',
    namespace: 'The namespace; empty for the controller\'s own',
    hostRef: 'The host as namespace/name',
    path: 'The path below the host\'s base URL',
    resticPassword: 'The password that encrypts the repository',
  },
  page: 'repositories.create',
  mutating: true,
}

export const actions: AgentAction[] = [createRepository]
