import type { ConversationSummaryDTO, ConversationTaskDTO } from '@/api'

export interface ConversationCompletionBadge {
  taskId: string
  revision: number
  token: string
}

type CompletionStorage = Pick<Storage, 'getItem' | 'setItem'>

export const acknowledgedCompletionStorageKey = 'walle:acknowledged-conversation-completions'
export const completionBaselineStorageKey = 'walle:conversation-completion-baseline'

// 非浏览器环境（单测）或存储不可用时返回 undefined，调用方按空状态处理。
function completionStorage(): CompletionStorage | undefined {
  try {
    return typeof localStorage === 'undefined' ? undefined : localStorage
  } catch {
    return undefined
  }
}

function completionBadge(taskId: string | undefined, status: string | undefined, revision: number | undefined): ConversationCompletionBadge | null {
  if (!taskId || status !== 'completed' || typeof revision !== 'number' || !Number.isSafeInteger(revision) || revision < 1) return null
  return { taskId, revision, token: `${taskId}:${revision}` }
}

// 会话摘要是侧栏的稳定事实；实时列表只在同一任务且修订不落后时提供更快刷新，避免旧列表覆盖新任务摘要。
export function conversationCompletionBadge(
  conversation: ConversationSummaryDTO,
  tasks?: readonly ConversationTaskDTO[],
): ConversationCompletionBadge | null {
  const summaryTaskId = conversation.latestTaskId ?? ''
  const latest = tasks?.[0]
  if (latest && (!summaryTaskId || latest.id === summaryTaskId) &&
      latest.revision >= (conversation.latestTaskRevision ?? 0)) {
    return completionBadge(latest.id, latest.status, latest.revision)
  }
  return completionBadge(conversation.latestTaskId, conversation.latestTaskStatus, conversation.latestTaskRevision)
}

export function isCompletionBadgeAcknowledged(badge: ConversationCompletionBadge, acknowledgedToken?: string): boolean {
  return acknowledgedToken === badge.token
}

// 已确认状态只属于本机界面，不改变服务端任务状态；存储不可用时仍允许本次会话内清除。
export function readAcknowledgedCompletions(storage: CompletionStorage | undefined = completionStorage()): Record<string, string> {
  if (!storage) return {}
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
  storage: CompletionStorage | undefined = completionStorage(),
): boolean {
  if (!storage) return false
  try {
    storage.setItem(acknowledgedCompletionStorageKey, JSON.stringify(acknowledgements))
    return true
  } catch {
    // 本地偏好写入失败不影响用户继续操作。
    return false
  }
}

// 完成提示上线前的历史完成没有已读记录；首次启用时静默标记一次，避免旧会话集体亮勾。
export function isCompletionBaselineSeeded(storage: CompletionStorage | undefined = completionStorage()): boolean {
  try {
    return storage?.getItem(completionBaselineStorageKey) === '1'
  } catch {
    return false
  }
}

export function markCompletionBaselineSeeded(storage: CompletionStorage | undefined = completionStorage()): void {
  try {
    storage?.setItem(completionBaselineStorageKey, '1')
  } catch {
    // 基线标记写入失败时下次启动重试，不影响当前界面。
  }
}
