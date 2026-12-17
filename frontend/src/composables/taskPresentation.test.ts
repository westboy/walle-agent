import { describe, expect, it } from 'vitest'
import type { ConversationTaskDTO } from '@/api'
import {
  currentConversationTask,
  taskCanContinue,
  taskDecisionActions,
  taskDescription,
  taskHeaderStatus,
  taskFailureDescription,
  taskNeedsDecision,
  taskPrimaryLabel,
  taskStopReasonLabel,
} from './taskPresentation'

function makeTask(overrides: Partial<ConversationTaskDTO> = {}): ConversationTaskDTO {
  return {
    id: 'task-1',
    conversationId: 'conversation-1',
    title: '测试任务',
    objective: '完成测试',
    completionCriteria: '全部完成',
    source: 'chat',
    status: 'ready',
    stopReason: 'temporary_failure',
    revision: 1,
    activeRunId: '',
    lastRunId: 'run-1',
    planId: '',
    goalId: '',
    checkpointSummary: '',
    progress: { total: 3, completed: 3, inProgress: 0, pending: 0, needsReview: 0 },
    recovery: {
      kind: 'finish_result',
      reasonCode: 'provider_timeout',
      primaryAction: 'continue',
      secondaryActions: [],
      allowedActions: ['continue', 'view_run', 'end'],
    },
    workItems: [],
    operations: [],
    ...overrides,
  } as ConversationTaskDTO
}

describe('task presentation', () => {
  it('maps completed work to a paused task with one continue action', () => {
    const task = makeTask()
    expect(taskHeaderStatus(task)).toEqual({ label: '已暂停', type: 'default', active: false })
    expect(taskPrimaryLabel(task)).toBe('继续')
    expect(taskDescription(task)).toBe('')
    expect(taskCanContinue(task)).toBe(true)
  })

  it('maps remaining work to a paused task', () => {
    const task = makeTask({
      progress: { total: 3, completed: 1, inProgress: 1, pending: 1, needsReview: 0 },
      recovery: {
        kind: 'continue_work', reasonCode: 'iteration_limit', primaryAction: 'continue',
        secondaryActions: [], allowedActions: ['continue', 'view_run', 'end'],
      },
    })
    expect(taskHeaderStatus(task)).toEqual({ label: '已暂停', type: 'default', active: false })
    expect(taskPrimaryLabel(task)).toBe('继续')
  })

  it('shows a single blocking action only for irreversible review', () => {
    const task = makeTask({
      status: 'needs_review',
      recovery: {
        kind: 'review_operations', reasonCode: 'unknown_effect', primaryAction: 'review',
        secondaryActions: [], allowedActions: ['review', 'view_run', 'end'],
      },
    })
    expect(taskHeaderStatus(task)).toEqual({ label: '待处理', type: 'warning', active: false })
    expect(taskPrimaryLabel(task)).toBe('核对操作结果')
    expect(taskDescription(task)).toContain('无法确认')
    expect(taskCanContinue(task)).toBe(false)
  })

  it('maps configuration failures to a direct settings action', () => {
    const task = makeTask({
      recovery: {
        kind: 'fix_configuration', reasonCode: 'provider_auth', primaryAction: 'open_settings',
        secondaryActions: [], allowedActions: ['open_settings', 'view_run', 'end'],
      },
    })
    expect(taskPrimaryLabel(task)).toBe('检查模型配置')
    expect(taskCanContinue(task)).toBe(false)
  })

  it('explains that workspace identity or permission changes require a hard stop', () => {
    const task = makeTask({
      status: 'needs_review',
      recovery: {
        kind: 'recheck_workspace', reasonCode: 'workspace_changed', primaryAction: 'recheck',
        secondaryActions: [], allowedActions: ['recheck', 'view_run', 'end'],
      },
    })
    expect(taskDescription(task)).toBe(taskFailureDescription('workspace_changed'))
  })

  it('uses neutral copy when workspace content needs a recheck', () => {
    const task = makeTask({
      status: 'needs_review',
      recovery: {
        kind: 'recheck_workspace', reasonCode: 'scope_changed', primaryAction: 'recheck',
        secondaryActions: [], allowedActions: ['recheck', 'view_run', 'end'],
      },
    })
    expect(taskDescription(task)).toBe('工作区或文件有变化，请重新核对工作区。')
  })

  it('把内容变化恢复展示为同步通知而不是失败', () => {
    const task = makeTask({ stopReason: 'scope_changed' })
    task.recovery.kind = 'continue_work'
    task.recovery.reasonCode = ''
    task.recovery.primaryAction = 'continue'
    task.recovery.allowedActions = ['continue', 'view_run', 'end']
    task.workspaceNotice = {
      summary: '检测到工作区外部变化，已按当前现场重建恢复基线',
      reconciledAt: '2026-12-15T09:54:14Z',
      changes: [{ kind: 'file_modified', path: 'frontend/src/App.vue' }],
    }
    expect(taskDescription(task)).toContain('进度已保留')
    expect(taskFailureDescription('workspace_changed')).toContain('身份或权限')
  })

  it('distinguishes temporary workspace inspection failures from scope changes', () => {
    expect(taskFailureDescription('workspace_inspection_failed')).toContain('暂时')
    expect(taskFailureDescription('workspace_inspection_failed')).not.toBe(taskFailureDescription('workspace_changed'))
  })

  it('surfaces workspace inspection failure reason codes on the task card', () => {
    const task = makeTask({
      recovery: {
        kind: 'continue_work', reasonCode: 'workspace_inspection_failed', primaryAction: 'continue',
        secondaryActions: [], allowedActions: ['continue'],
      },
    })
    expect(taskDescription(task)).toBe(taskFailureDescription('workspace_inspection_failed'))
  })

  it('maps header tasks to status color and activity without progress counts', () => {
    expect(taskHeaderStatus(makeTask({
      status: 'running',
      activeRunId: 'run-1',
      recovery: { kind: 'active', reasonCode: '', primaryAction: 'view_run', secondaryActions: [], allowedActions: ['view_run'] },
    }))).toEqual({ label: '运行中', type: 'info', active: true })
    expect(taskHeaderStatus(makeTask({
      status: 'completed',
      recovery: { kind: 'none', reasonCode: '', primaryAction: 'view_run', secondaryActions: [], allowedActions: ['view_run'] },
    }))).toEqual({ label: '已完成', type: 'success', active: false })
    expect(taskHeaderStatus(makeTask({
      status: 'ended',
      recovery: { kind: 'none', reasonCode: '', primaryAction: 'view_run', secondaryActions: [], allowedActions: ['view_run'] },
    }))).toEqual({ label: '已结束', type: 'default', active: false })
  })

  it('maps backend stop reasons to readable copy', () => {
    expect(taskStopReasonLabel('temporary_failure')).toContain('临时故障')
    expect(taskStopReasonLabel('user_cancelled')).toContain('用户停止')
    expect(taskStopReasonLabel('budget_exhausted')).toContain('预算')
    expect(taskStopReasonLabel('scope_changed')).toContain('工作区')
  })

  it('selects the current task from selection, activity, continuation, then recency', () => {
    const selected = makeTask({ id: 'selected', status: 'completed' })
    const active = makeTask({ id: 'active', status: 'running', activeRunId: 'run-active' })
    const continuable = makeTask({ id: 'continue', status: 'ready' })
    const latest = makeTask({
      id: 'latest',
      status: 'completed',
      recovery: { kind: 'active', reasonCode: '', primaryAction: 'view_run', secondaryActions: [], allowedActions: ['view_run'] },
    })
    expect(currentConversationTask([latest, continuable, active, selected], 'selected')?.id).toBe('selected')
    expect(currentConversationTask([latest, continuable, active], 'missing')?.id).toBe('active')
    expect(currentConversationTask([latest, continuable], 'missing')?.id).toBe('continue')
    expect(currentConversationTask([latest], 'missing')?.id).toBe('latest')
  })

  it('does not offer a decision for a settled empty task', () => {
    const task = makeTask({
      status: 'ready',
      recovery: { kind: 'none', reasonCode: '', primaryAction: 'view_run', secondaryActions: [], allowedActions: ['view_run'] },
    })
    expect(taskNeedsDecision(task)).toBe(false)
    expect(taskDecisionActions(task)).toEqual([])
  })

  it('exposes only conversational decisions and never Run or end actions', () => {
    const task = makeTask({
      status: 'needs_review',
      operations: [{
        id: 'operation-1', runId: 'run-1', tool: 'shell', status: 'unknown', scope: 'workspace',
        evidence: 'exit status unknown', retryOf: '', acceptedFailure: false, superseded: false, evidenceStale: false, reviewRequired: true,
      }],
      recovery: {
        kind: 'review_operations', reasonCode: 'unknown_effect', primaryAction: 'review',
        secondaryActions: [], allowedActions: ['review', 'view_run', 'end'],
      },
    })
    expect(taskNeedsDecision(task)).toBe(true)
    expect(taskDecisionActions(task)).toEqual(['review'])
    expect(taskNeedsDecision(makeTask({ goalId: 'goal-1' }))).toBe(false)
    expect(taskNeedsDecision(makeTask({ activeRunId: 'run-1', status: 'running' }))).toBe(false)
  })
})

it('上下文、累计预算和网络错误使用不同的恢复提示', () => {
  expect(taskFailureDescription('context_window_exceeded')).toContain('上下文')
  expect(taskFailureDescription('context_compression_failed')).toContain('整理')
  expect(taskFailureDescription('budget_exhausted')).toContain('预算')
  expect(taskFailureDescription('provider_network')).toContain('网络')
  expect(taskFailureDescription('provider_auth')).toBe('无法验证 API 密钥，请检查模型配置。')
  expect(taskFailureDescription('provider_quota')).toBe('模型账户余额或可用额度不足，请检查账户。')
  expect(taskFailureDescription('internal')).not.toContain('连接中断')
})
