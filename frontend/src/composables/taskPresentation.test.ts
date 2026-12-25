import { describe, expect, it } from 'vitest'
import type { ConversationTaskDTO } from '@/api'
import {
  currentConversationTask,
  taskCanContinue,
  taskCompactDescription,
  taskDecisionActions,
  taskDescription,
  taskDisplayStatus,
  isTaskCircuitPause,
  taskHeaderStatus,
  taskFailureDescription,
  taskNeedsDecision,
  taskPrimaryLabel,
  runPauseReason,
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
  it('maps completed work to a finalization task with one finish action', () => {
    const task = makeTask()
    expect(taskHeaderStatus(task)).toEqual({ label: '待完成', type: 'default', active: false })
    expect(taskPrimaryLabel(task)).toBe('整理并完成')
    expect(taskDescription(task)).toBe('所有工作项已完成。walle 会核对结果并生成总结，然后完成任务。')
    expect(taskCanContinue(task)).toBe(true)
  })

  it('shows completion evidence requirement for a delivery without work items', () => {
    const task = makeTask({
      progress: { total: 0, completed: 0, inProgress: 0, pending: 0, needsReview: 0 },
      recovery: {
        kind: 'finish_result', reasonCode: '', primaryAction: 'continue',
        secondaryActions: [], allowedActions: ['continue', 'view_run', 'end'],
      },
    })
    expect(taskHeaderStatus(task)).toEqual({ label: '待完成', type: 'default', active: false })
    expect(taskPrimaryLabel(task)).toBe('整理并完成')
    expect(taskDescription(task)).toContain('尚未提交任务完成证据')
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

  it('exposes only the review action for irreversible operation cards', () => {
    const task = makeTask({
      status: 'needs_review',
      operations: [{
        id: 'operation-1', runId: 'run-1', tool: 'shell', status: 'unknown', scope: 'workspace',
        evidence: 'exit status unknown', retryOf: '', acceptedFailure: false, superseded: false, evidenceStale: false, reviewRequired: true, awaitingVerification: false,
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

it('把未绑定工作区映射为选择目录并阻止普通继续', () => {
  const task = makeTask({
    stopReason: 'workspace_unbound',
    recovery: {
      kind: 'bind_workspace', reasonCode: 'workspace_unbound', primaryAction: 'bind_workspace',
      secondaryActions: ['supplement'], allowedActions: ['bind_workspace', 'supplement', 'view_run', 'end'],
    },
  })
  expect(taskPrimaryLabel(task)).toBe('选择工作目录')
  expect(taskDescription(task)).toContain('尚未绑定工作区')
  expect(taskCanContinue(task)).toBe(false)
  expect(taskNeedsDecision(task)).toBe(true)
  expect(taskDecisionActions(task)).toEqual(['bind_workspace', 'supplement', 'view_run', 'end'])
})

it('把工具能力缺失映射为工具配置修复', () => {
  const task = makeTask({
    stopReason: 'capability_unavailable',
    recovery: {
      kind: 'fix_configuration', reasonCode: 'capability_unavailable', primaryAction: 'open_settings',
      secondaryActions: ['supplement'], allowedActions: ['open_settings', 'supplement', 'view_run', 'end'],
    },
  })
  expect(taskPrimaryLabel(task)).toBe('检查工具配置')
  expect(taskDescription(task)).toContain('工具未启用')
  expect(taskDecisionActions(task)).toEqual(['open_settings', 'supplement', 'view_run', 'end'])
})

it('把工具准备失败映射为工具配置修复且不提供继续', () => {
  const task = makeTask({
    stopReason: 'temporary_failure',
    recovery: {
      kind: 'fix_configuration', reasonCode: 'tool_failed', primaryAction: 'open_settings',
      secondaryActions: [], allowedActions: ['open_settings', 'view_run', 'end'],
    },
  })
  expect(taskPrimaryLabel(task)).toBe('检查工具配置')
  expect(taskDescription(task)).toContain('工具准备失败')
  expect(taskCanContinue(task)).toBe(false)
  expect(taskDecisionActions(task)).toEqual(['open_settings', 'view_run', 'end'])
})
it('把内部执行失败映射为查看诊断和补充信息，不提供重试', () => {
  const task = makeTask({
    stopReason: 'temporary_failure',
    progress: { total: 3, completed: 1, inProgress: 1, pending: 1, needsReview: 0 },
    recovery: {
      kind: 'inspect_failure', reasonCode: 'internal', primaryAction: 'view_run',
      secondaryActions: ['supplement'], allowedActions: ['view_run', 'supplement', 'end'],
    },
  })
  expect(taskHeaderStatus(task)).toEqual({ label: '已暂停', type: 'default', active: false })
  expect(taskPrimaryLabel(task)).toBe('查看执行')
  expect(taskDescription(task)).toContain('内部错误')
  expect(taskCanContinue(task)).toBe(false)
  expect(taskNeedsDecision(task)).toBe(true)
  expect(taskDecisionActions(task)).toEqual(['view_run', 'supplement', 'end'])
})
it('把工具批次失败映射为查看诊断和补充信息，不提供重试', () => {
  const task = makeTask({
    stopReason: 'temporary_failure',
    progress: { total: 3, completed: 1, inProgress: 1, pending: 1, needsReview: 0 },
    recovery: {
      kind: 'inspect_failure', reasonCode: 'tool_batch_failed', primaryAction: 'view_run',
      secondaryActions: ['supplement'], allowedActions: ['view_run', 'supplement', 'end'],
    },
  })
  expect(taskFailureDescription('tool_batch_failed')).toContain('工具批次')
  expect(taskDescription(task)).toContain('停止自动续作')
  expect(taskPrimaryLabel(task)).toBe('查看执行')
  expect(taskCanContinue(task)).toBe(false)
  expect(taskDecisionActions(task)).toEqual(['view_run', 'supplement', 'end'])
})

it('把操作证据持久化失败映射为诊断和补充入口，不提供重试', () => {
  const task = makeTask({
    stopReason: 'temporary_failure',
    progress: { total: 3, completed: 1, inProgress: 1, pending: 1, needsReview: 0 },
    recovery: {
      kind: 'inspect_failure', reasonCode: 'operation_evidence', primaryAction: 'view_run',
      secondaryActions: ['supplement'], allowedActions: ['view_run', 'supplement', 'end'],
    },
  })
  expect(taskFailureDescription('operation_evidence')).toContain('操作证据')
  expect(taskDescription(task)).toContain('停止自动续作')
  expect(taskPrimaryLabel(task)).toBe('查看执行')
  expect(taskCanContinue(task)).toBe(false)
  expect(taskDecisionActions(task)).toEqual(['view_run', 'supplement', 'end'])
})

it('把计量持久化失败映射为诊断和补充入口，不提供重试', () => {
  const task = makeTask({
    stopReason: 'temporary_failure',
    progress: { total: 3, completed: 1, inProgress: 1, pending: 1, needsReview: 0 },
    recovery: {
      kind: 'inspect_failure', reasonCode: 'usage_persistence', primaryAction: 'view_run',
      secondaryActions: ['supplement'], allowedActions: ['view_run', 'supplement', 'end'],
    },
  })
  expect(taskFailureDescription('usage_persistence')).toContain('计量')
  expect(taskDescription(task)).toContain('停止自动续作')
  expect(taskPrimaryLabel(task)).toBe('查看执行')
  expect(taskCanContinue(task)).toBe(false)
  expect(taskDecisionActions(task)).toEqual(['view_run', 'supplement', 'end'])
})

it('把普通写前拒绝投影为核对并继续，不提供人工结算按钮', () => {
  const task = makeTask({
    recovery: {
      kind: 'verify_write', reasonCode: 'write_rejected', primaryAction: 'continue',
      secondaryActions: ['supplement'], allowedActions: ['continue', 'supplement', 'view_run', 'end'],
    },
  })
  expect(taskHeaderStatus(task)).toEqual({ label: '待处理', type: 'warning', active: false })
  expect(taskPrimaryLabel(task)).toBe('核对并继续')
  expect(taskDescription(task)).toContain('写入尚未执行')
  expect(taskNeedsDecision(task)).toBe(true)
  expect(taskDecisionActions(task)).toEqual(['continue', 'supplement', 'view_run', 'end'])
})

it('把同键熔断投影为已暂停，只保留诊断和允许的补充或结束', () => {
  const writeTask = makeTask({
    recovery: {
      kind: 'inspect_failure', reasonCode: 'write_rejected_repeated', primaryAction: 'view_run',
      secondaryActions: ['supplement'], allowedActions: ['view_run', 'supplement', 'end'],
    },
  })
  expect(isTaskCircuitPause(writeTask)).toBe(true)
  expect(taskDisplayStatus(writeTask)).toBe('已暂停')
  expect(taskHeaderStatus(writeTask)).toEqual({ label: '已暂停', type: 'default', active: false })
  expect(taskCompactDescription(writeTask)).toBe('同一写入连续三次未执行，已暂停自动推进。')
  expect(taskDescription(writeTask)).toContain('可查看执行详情，或补充新信息后重试。')
  expect(taskDescription(writeTask)).not.toContain('失败历史不会自动清零')
  expect(taskDecisionActions(writeTask)).toEqual(['view_run', 'supplement', 'end'])

  const generalTask = makeTask({
    recovery: {
      kind: 'inspect_failure', reasonCode: 'operation_failed_repeated', primaryAction: 'view_run',
      secondaryActions: ['supplement'], allowedActions: ['view_run', 'supplement', 'end'],
    },
  })
  expect(isTaskCircuitPause(generalTask)).toBe(true)
  expect(taskDisplayStatus(generalTask)).toBe('已暂停')
  expect(taskDescription(generalTask)).toContain('连续三次失败')
  expect(taskCompactDescription(generalTask)).toBe('同一操作连续三次失败，已暂停自动推进。')
  expect(taskDescription(generalTask)).not.toContain('失败历史不会自动清零')
  expect(taskDescription(generalTask)).not.toContain('显式恢复')
  expect(taskDecisionActions(generalTask)).toEqual(['view_run', 'supplement', 'end'])
})

it('非熔断的 inspect_failure 系统错误不使用紧凑展示而保留完整诊断说明', () => {
  for (const code of ['usage_persistence', 'operation_evidence', 'tool_batch_failed', 'internal']) {
    const task = makeTask({
      recovery: {
        kind: 'inspect_failure', reasonCode: code, primaryAction: 'view_run',
        secondaryActions: ['supplement'], allowedActions: ['view_run', 'supplement', 'end'],
      },
    })
    expect(isTaskCircuitPause(task)).toBe(false)
    expect(taskCompactDescription(task)).toBe(taskDescription(task))
    expect(taskCompactDescription(task)).toContain('停止自动')
    expect(taskDecisionActions(task)).toEqual(['view_run', 'supplement', 'end'])
  }
})

it('为 retry_later 与 operation_unknown 提供明确可理解的暂停原因文案', () => {
  expect(taskDescription(makeTask({
    recovery: {
      kind: 'retry_later', reasonCode: 'provider_rate_limit', primaryAction: 'continue',
      secondaryActions: ['supplement'], allowedActions: ['continue', 'supplement', 'view_run', 'end'],
    },
  }))).toContain('频繁')
  expect(taskDescription(makeTask({
    recovery: {
      kind: 'retry_later', reasonCode: 'provider_timeout', primaryAction: 'continue',
      secondaryActions: [], allowedActions: ['continue', 'view_run', 'end'],
    },
  }))).toContain('超时')
  expect(taskDescription(makeTask({
    recovery: {
      kind: 'retry_later', reasonCode: '', primaryAction: 'continue',
      secondaryActions: [], allowedActions: ['continue', 'view_run', 'end'],
    },
  }))).toContain('稍后重试')
  expect(runPauseReason('operation_unknown')).toContain('核验')
  expect(taskDescription(makeTask({
    recovery: {
      kind: 'continue_work', reasonCode: 'operation_unknown', primaryAction: 'continue',
      secondaryActions: [], allowedActions: ['continue', 'view_run', 'end'],
    },
  }))).toContain('核验')
})

it('inspect_failure 在不允许 supplement 时不诱导补充新指令', () => {
  for (const code of ['internal', 'tool_batch_failed', 'operation_failed_repeated', 'write_rejected_repeated']) {
    const task = makeTask({
      recovery: {
        kind: 'inspect_failure', reasonCode: code, primaryAction: 'view_run',
        secondaryActions: [], allowedActions: ['view_run', 'end'],
      },
    })
    expect(taskDescription(task)).not.toContain('补充新指令')
    expect(taskDescription(task)).not.toContain('补充新信息')
    expect(taskDescription(task)).toContain('查看执行')
    expect(taskDecisionActions(task)).toEqual(['view_run', 'end'])
  }
})

it('只允许结束任务时仍保留可达的决策入口', () => {
  const task = makeTask({
    recovery: {
      kind: 'inspect_failure', reasonCode: 'operation_failed_repeated', primaryAction: 'view_run',
      secondaryActions: [], allowedActions: ['end'],
    },
  })
  expect(taskNeedsDecision(task)).toBe(true)
  expect(taskDecisionActions(task)).toEqual(['end'])
})
