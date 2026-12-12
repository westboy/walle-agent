import type { ConversationTaskDTO, MessageDTO } from '@/api'
import type { SubagentState } from '@/stores/conversation'

export function taskOverviewCount(task?: ConversationTaskDTO): number {
  return task?.progress?.total ?? task?.workItems?.length ?? 0
}

export function taskOverviewRunId(task?: ConversationTaskDTO): string {
  return task?.activeRunId || task?.lastRunId || ''
}

export function taskOverviewSubagents(
  messages: MessageDTO[],
  subagents: Record<string, SubagentState[]>,
  runId: string,
): SubagentState[] {
  if (!runId) return []
  const messageIds = messages
    .filter((message) => message.role === 'assistant' && message.runId === runId)
    .map((message) => message.id)
  const seen = new Set<string>()
  return messageIds.flatMap((messageId) => subagents[messageId] ?? []).filter((subagent) => {
    if (!subagent.childRunId || seen.has(subagent.childRunId)) return false
    seen.add(subagent.childRunId)
    return true
  })
}
