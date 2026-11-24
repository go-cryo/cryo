// What repositories.detail can do, for the agent (D24, D48); bound by the page while it is mounted.
import type { AgentAction } from '@/ui/agent/types'

export const repositoryCheck: AgentAction = {
  name: 'repositoryCheck',
  description: 'Runs restic check on the repository on screen and shows whether it is healthy; takes minutes on a large repository.',
  page: 'repositories.detail',
}

export const snapshots: AgentAction = {
  name: 'snapshots',
  description: 'Lists the snapshots of the repository on screen with restic, newest first.',
  page: 'repositories.detail',
}

export const deleteRepository: AgentAction = {
  name: 'deleteRepository',
  description: 'Deletes the repository Secret on screen after a confirm; the restic data and snapshots stay on the host, backup jobs that use it start failing.',
  page: 'repositories.detail',
  mutating: true,
}

export const actions: AgentAction[] = [repositoryCheck, snapshots, deleteRepository]
