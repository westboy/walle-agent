import type { ConversationTaskDTO, MessageDTO, RunDetailDTO, RunEventDTO, RunSubagentDTO, RunWorkItemDTO } from '@/api'
import type { SubagentState } from '@/stores/conversation'
import type { RunMetricsSnapshot } from '@/stores/runMetrics'
import { executionDuration, isMeasured } from './observabilityFormat'
import { outputTimeLabel } from './messageOutputs'
import { orderSubagentsByBatchIndex, subagentBatchIndex } from './subagentOrder'

export type TaskOverviewResult =
  | {
      kind: 'validation'
      id: string
      title: string
      status: string
      statusLabel: string
      tone: 'success' | 'danger' | 'warning' | 'default'
      summary: string
    }
  | { kind: 'file'; id: string; title: string; path: string; outsideWorkspace: boolean; timeLabel: string }
  | { kind: 'artifact'; id: string; title: string; artifactId: string; version: number; type: string; timeLabel: string }

export function taskOverviewCount(task?: ConversationTaskDTO): number {
  return task?.progress?.total ?? task?.workItems?.length ?? 0
}

export function taskOverviewRunId(task?: ConversationTaskDTO): string {
  return task?.activeRunId || task?.lastRunId || ''
}

export function taskOverviewElapsedLabel(metrics: RunMetricsSnapshot | null | undefined, nowMs: number): string {
  if (!metrics) return ''
  const elapsedMs = metrics.running && isMeasured(metrics.startedAtMs)
    ? Math.max(metrics.elapsedMs ?? 0, nowMs - metrics.startedAtMs)
    : metrics.elapsedMs
  const duration = executionDuration(elapsedMs)
  return duration ? `${metrics.running ? '已用时' : '用时'} ${duration}` : ''
}

export function taskOverviewCurrentActivity(task?: ConversationTaskDTO): string {
  if (!task || task.recovery.kind !== 'active') return ''
  const item = task.workItems?.find((entry) => entry.status === 'in_progress')
  if (!item) return ''
  return item.activeForm.trim() || item.subject.trim()
}

export function taskOverviewComposerLabel(task?: ConversationTaskDTO): string {
  if (!task?.activeRunId || !['pending', 'running', 'waiting_approval'].includes(task.status)) return ''
  return taskOverviewCurrentActivity(task) || '正在执行任务'
}

export function workItemDescription(item: RunWorkItemDTO, compact = false, showActiveForm = true): string {
  if (compact) return ''
  if (showActiveForm && item.status === 'in_progress' && item.activeForm && item.activeForm !== item.subject) return item.activeForm
  return item.description === item.subject ? '' : item.description
}

export function taskOverviewResults(detail?: RunDetailDTO | null): TaskOverviewResult[] {
  if (!detail) return []
  const results: TaskOverviewResult[] = []
  for (const validation of detail.validations ?? []) {
    const status = validationStatusPresentation(validation.status)
    results.push({
      kind: 'validation',
      id: `validation:${validation.id}`,
      title: validation.action || validation.itemId,
      status: validation.status,
      statusLabel: status.label,
      tone: status.tone,
      summary: validation.summary ?? '',
    })
  }
  for (const file of detail.files ?? []) {
    results.push({
      kind: 'file',
      id: `file:${file.workspacePath}:${file.relativePath}:${file.source}`,
      title: file.relativePath,
      path: file.relativePath,
      outsideWorkspace: file.outsideWorkspace,
      timeLabel: outputTimeLabel(file.createdAt),
    })
  }
  for (const artifact of detail.artifacts ?? []) {
    results.push({
      kind: 'artifact',
      id: `artifact:${artifact.artifactId}:${artifact.version}`,
      title: artifact.title || artifact.type,
      artifactId: artifact.artifactId,
      version: artifact.version,
      type: artifact.type,
      timeLabel: outputTimeLabel(artifact.createdAt),
    })
  }
  return results
}

export function validationStatusPresentation(status: string): {
  label: string
  tone: 'success' | 'danger' | 'warning' | 'default'
} {
  if (status === 'passed') return { label: '已通过', tone: 'success' }
  if (status === 'failed') return { label: '失败', tone: 'danger' }
  if (status === 'unknown') return { label: '待核验', tone: 'warning' }
  if (status === 'cancelled') return { label: '已取消', tone: 'default' }
  return { label: '未执行', tone: 'default' }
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
  return orderSubagentsByBatchIndex(messageIds.flatMap((messageId) => subagents[messageId] ?? []).filter((subagent) => {
    if (!subagent.childRunId || seen.has(subagent.childRunId)) return false
    seen.add(subagent.childRunId)
    return true
  }))
}

export function subagentStatusLabel(status: string): string {
  if (status === 'done') return '已完成'
  if (status === 'failed') return '未完成'
  if (status === 'unknown') return '结果未知'
  return '运行中'
}

/** 将批量摘要投影为界面状态；未知锚点和序号保持缺失，不按到达顺序伪造。 */
export function subagentStateFromSummary(summary: RunSubagentDTO): SubagentState {
  const status = summary.status === 'done' || summary.status === 'failed' || summary.status === 'unknown'
    ? summary.status
    : 'running'
  return {
    childRunId: summary.childRunId,
    childConversationId: summary.childConversationId ?? '',
    brief: summary.brief || '子任务',
    status,
    summary: summary.summary ? cleanSubagentDisplaySummary(summary.summary) : undefined,
    failureCode: summary.failureCode || undefined,
    progressBatchId: summary.progressBatchId || undefined,
    progressCallId: summary.progressCallId || undefined,
    batchIndex: typeof summary.batchIndex === 'number' && Number.isSafeInteger(summary.batchIndex) && summary.batchIndex >= 0
      ? summary.batchIndex
      : undefined,
  }
}

const subagentStateRank: Record<SubagentState['status'], number> = { running: 0, unknown: 1, done: 2, failed: 2 }

/** 合并历史与实时子任务：真实终态优先，迟到开始事件不能重新打开已结束任务。 */
export function mergeSubagentStates(restored: SubagentState[], live: SubagentState[]): SubagentState[] {
  const merged = new Map(restored.map((subagent) => [subagent.childRunId, subagent]))
  for (const current of live) {
    const previous = merged.get(current.childRunId)
    if (!previous) {
      merged.set(current.childRunId, current)
      continue
    }
    const preferred = subagentStateRank[current.status] >= subagentStateRank[previous.status] ? current : previous
    merged.set(current.childRunId, {
      ...previous,
      ...current,
      status: preferred.status,
      summary: preferred.summary ?? previous.summary ?? current.summary,
      failureCode: preferred.failureCode ?? previous.failureCode ?? current.failureCode,
      progressBatchId: current.progressBatchId ?? previous.progressBatchId,
      progressCallId: current.progressCallId ?? previous.progressCallId,
      batchIndex: current.batchIndex ?? previous.batchIndex,
    })
  }
  return orderSubagentsByBatchIndex([...merged.values()])
}

/** 清理历史持久事件中可能残留的 worktree diff/UUID 头与面向模型的重放指令，供 UI 展示。 */
export function cleanSubagentDisplaySummary(text: string): string {
  let value = (text ?? '').trim()
  if (value.startsWith('【Worktree')) {
    value = value.replace(/^【Worktree[^\r\n]*】ID:[^\r\n]*(?:\r?\n)?/, '')
    const separator = value.indexOf('\n\n')
    if (separator >= 0) value = value.slice(separator + 2)
    else if (value.trimStart().startsWith('diff --git') || value.trimStart().startsWith('--- ')) value = ''
  }

  const marker = '[子任务未正常完成：'
  const start = value.indexOf(marker)
  if (start >= 0) {
    const rest = value.slice(start + marker.length)
    const boundary = rest.search(/[；\]\r\n]/)
    const reason = (boundary >= 0 ? rest.slice(0, boundary) : rest).trim()
    const close = value.indexOf(']', start)
    const tail = close >= 0 ? value.slice(close + 1) : ''
    const body = `${value.slice(0, start)}${tail}`.trim()
    const reasonLine = reason && reason !== '子任务未正常完成' ? `子任务未完成：${reason}` : '子任务未完成。'
    value = body ? `${body}\n\n${reasonLine}` : reasonLine
  }

  value = value.replace(/^[ \t]*【Worktree[^\r\n]*】ID:[^\r\n]*$/gm, '').trim()
  return value || '子任务执行详情可查看执行记录。'
}

function subagentStatusFromEvent(status: unknown): SubagentState['status'] {
  return status === 'failed' || status === 'cancelled' || status === 'error' ? 'failed' : 'done'
}

// 历史会话没有实时 subagents 缓存时，从已提交的父 Run 事件恢复同一列表。
export function taskOverviewSubagentsFromEvents(events: RunEventDTO[]): SubagentState[] {
  const children = new Map<string, SubagentState>()
  for (const event of events) {
    const payload = event.payload
    if (event.type === 'subagent_start' && payload?.childRunId) {
      if (children.has(payload.childRunId)) continue
      children.set(payload.childRunId, {
        childRunId: payload.childRunId,
        childConversationId: payload.childConversationId ?? '',
        brief: payload.brief ?? '',
        status: 'running',
        progressBatchId: payload.progressBatchId || undefined,
        progressCallId: payload.progressCallId || undefined,
        batchIndex: subagentBatchIndex(payload),
      })
    } else if (event.type === 'subagent_end' && payload?.childRunId) {
      const child: SubagentState = children.get(payload.childRunId) ?? {
        childRunId: payload.childRunId,
        childConversationId: payload.childConversationId ?? '',
        brief: payload.brief || '子任务',
        status: 'running' as const,
        progressBatchId: payload.progressBatchId || undefined,
        progressCallId: payload.progressCallId || undefined,
        batchIndex: subagentBatchIndex(payload),
      }
      children.set(payload.childRunId, child)
      child.status = subagentStatusFromEvent(payload.status)
      child.summary = payload.summary == null ? undefined : cleanSubagentDisplaySummary(String(payload.summary))
      child.failureCode = payload.failureCode || undefined
      child.progressBatchId ||= payload.progressBatchId || undefined
      child.progressCallId ||= payload.progressCallId || undefined
      child.batchIndex ??= subagentBatchIndex(payload)
    }
  }
  return orderSubagentsByBatchIndex([...children.values()])
}

// 详情弹窗读取子会话的持久消息；只展示当前子 Run 的最终正文与思考。
export function subagentMessageProjection(messages: MessageDTO[], runId: string): {
  message?: MessageDTO
  output: string
  thinking: string
} {
  const assistants = messages.filter((message) => message.role === 'assistant' && message.runId === runId)
  let output = ''
  let thinking = ''
  for (const message of assistants) {
    const text = message.parts.filter((part) => part.type === 'text').map((part) => part.content).join('')
    const thought = message.parts.filter((part) => part.type === 'thinking').map((part) => part.content).join('')
    if (thought) thinking += thought
    if (text.trim()) output = text
  }
  // 状态取子 Run 最后一条 assistant 消息，避免早期正文掩盖后续 error 终态。
  return { message: assistants.at(-1), output, thinking }
}
