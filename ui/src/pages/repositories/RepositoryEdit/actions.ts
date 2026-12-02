// What repositories.edit can do, for the agent (D24, D48); bound by the page while it is mounted.
import type { AgentAction } from '@/ui/agent/types'

export const updateRepository: AgentAction = {
  name: 'updateRepository',
  description: 'Changes host, path or password of the repository on screen; an empty value keeps the current one.',
  params: {
    hostRef: 'The host as namespace/name',
    path: 'The path below the host\'s base URL',
    resticPassword: 'The repository\'s real restic password, only when it changed',
  },
  page: 'repositories.edit',
  mutating: true,
}

export const actions: AgentAction[] = [updateRepository]
