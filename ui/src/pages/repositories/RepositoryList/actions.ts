// repositories.list changes nothing itself: "Add repository" leads to repositories.create, which
// declares createRepository (the button carries its name for the agent to find).
import type { AgentAction } from '@/ui/agent/types'

export const actions: AgentAction[] = []
