import type { ConversationSummaryDTO, ConversationTaskDTO } from '@/api'

export interface ConversationCompletionBadge {
  taskId: string
  revision: number
  token: string
}

type CompletionStorage = Pick<Storage, 'getItem' | 'setItem'>

export const acknowledgedCompletionStorageKey = 'walle:acknowledged-conversation-completions'

function completionBadge(taskId: string | undefined, status: string | undefined, revision: number | undefined): ConversationCompletionBadge | null {
  if (!taskId || status !== 'completed' || typeof revision !== 'number' || !Number.isSafeInteger(revision) || revision < 1) return null
  return { taskId, revision, token: `${taskId}:${revision}` }
}

// 最新任务决定侧栏提示；已加载的实时任务列表优先于启动时的会话摘要。
export function conversationCompletionBadge(
  conversation: ConversationSummaryDTO,
  tasks?: readonly ConversationTaskDTO[],
): ConversationCompletionBadge | null {
  const latest = tasks?.[0]
  if (latest) return completionBadge(latest.id, latest.status, latest.revision)
  return completionBadge(conversation.latestTaskId, conversation.latestTaskStatus, conversation.latestTaskRevision)
}

export function isCompletionBadgeAcknowledged(badge: ConversationCompletionBadge, acknowledgedToken?: string): boolean {
  return acknowledgedToken === badge.token
}

// 已确认状态只属于本机界面，不改变服务端任务状态；存储不可用时仍允许本次会话内清除。
export function readAcknowledgedCompletions(storage: CompletionStorage = localStorage): Record<string, string> {
  try {
    const parsed: unknown = JSON.parse(storage.getItem(acknowledgedCompletionStorageKey) ?? '{}')
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) return {}
    return Object.fromEntries(Object.entries(parsed).filter((entry): entry is [string, string] =>
      Boolean(entry[0]) && typeof entry[1] === 'string',
    ))
  } catch {
    return {}
  }
}

export function writeAcknowledgedCompletions(
  acknowledgements: Record<string, string>,
  storage: CompletionStorage = localStorage,
): void {
  try {
    storage.setItem(acknowledgedCompletionStorageKey, JSON.stringify(acknowledgements))
  } catch {
    // 本地偏好写入失败不影响用户继续操作。
  }
}
