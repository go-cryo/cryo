// What the host detail page can do, for the agent (D24, D48): names equal the livewire call
// names. HostDetail.vue binds the handler while it is mounted; it acts on the host the page shows.
import type { AgentAction } from '@/ui/agent/types'

export const deleteHost: AgentAction = {
  name: 'deleteHost',
  description: 'Deletes the repository host on this page and returns to the list. Refused while repositories use it. Use only when the user asks for it.',
  page: 'hosts.detail',
  mutating: true,
}

export const actions: AgentAction[] = [deleteHost]
