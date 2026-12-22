import type { ConversationTaskDTO, MessageDTO, RunDetailDTO, RunEventDTO, RunWorkItemDTO } from '@/api'
import type { SubagentState } from '@/stores/conversation'
import type { RunMetricsSnapshot } from '@/stores/runMetrics'
import { executionDuration, isMeasured } from './observabilityFormat'
import { outputTimeLabel } from './messageOutputs'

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
  return messageIds.flatMap((messageId) => subagents[messageId] ?? []).filter((subagent) => {
    if (!subagent.childRunId || seen.has(subagent.childRunId)) return false
    seen.add(subagent.childRunId)
    return true
  })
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
      })
    } else if (event.type === 'subagent_end' && payload?.childRunId) {
      const child = children.get(payload.childRunId)
      if (!child) continue
      child.status = 'done'
      child.summary = payload.summary
    }
  }
  return [...children.values()]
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
  let selected: MessageDTO | undefined
  for (const message of assistants) {
    const text = message.parts.filter((part) => part.type === 'text').map((part) => part.content).join('')
    const thought = message.parts.filter((part) => part.type === 'thinking').map((part) => part.content).join('')
    if (thought) thinking += thought
    if (text.trim()) {
      selected = message
      output = text
    }
  }
  return { message: selected, output, thinking }
}
