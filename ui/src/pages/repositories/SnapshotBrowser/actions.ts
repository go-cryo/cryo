// repositories.snapshot only reads: it changes nothing, so it declares no action. Folders are
// links (?path=), the agent navigates them like any route.
import type { AgentAction } from '@/ui/agent/types'

export const actions: AgentAction[] = []
