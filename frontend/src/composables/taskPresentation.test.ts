import { describe, expect, it } from 'vitest'
import type { ConversationTaskDTO } from '@/api'
import {
  chatErrorBannerText,
  cleanUserFacingError,
  currentConversationTask,
  taskCanContinue,
  taskCompactDescription,
  taskContinueLabel,
  taskDecisionActions,
  taskDescription,
  taskDisplayStatus,
  isTaskCircuitPause,
  taskHeaderStatus,
  taskFailureDescription,
  taskNeedsDecision,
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
    expect(taskContinueLabel(task)).toBe('整理并完成')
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
    expect(taskContinueLabel(task)).toBe('整理并完成')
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
    expect(taskContinueLabel(task)).toBe('继续执行')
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
    expect(taskDescription(task)).toContain('核对目标环境的实际结果')
    expect(taskCanContinue(task)).toBe(false)
  })

  it('maps configuration failures to a direct settings action', () => {
    const task = makeTask({
      recovery: {
        kind: 'fix_configuration', reasonCode: 'provider_auth', primaryAction: 'open_settings',
        secondaryActions: [], allowedActions: ['open_settings', 'view_run', 'end'],
      },
    })
    expect(taskDecisionActions(task)).toEqual(['open_settings', 'view_run', 'end'])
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

  it('内容变化恢复不伪装成失败，也不因携带工作区通知字段而改写描述', () => {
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
    expect(taskDecisionActions(task)).toEqual([])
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
  expect(taskDescription(task)).toContain('工具未启用')
  expect(taskDecisionActions(task)).toEqual(['open_settings', 'supplement', 'view_run', 'end'])
})

it('把工具执行失败按当前错误说明并提供继续执行，不使用工具注册黑话', () => {
  const task = makeTask({
    stopReason: 'temporary_failure',
    recovery: {
      kind: 'continue_work', reasonCode: 'tool_failed', primaryAction: 'continue',
      secondaryActions: [], allowedActions: ['continue', 'view_run', 'end'],
    },
  })
  expect(taskDescription(task)).toBe(taskFailureDescription('tool_failed'))
  expect(taskDescription(task)).toContain('工具调用未能完成')
  expect(taskDescription(task)).not.toContain('工具注册')
  expect(taskDecisionActions(task)).toEqual(['continue', 'view_run', 'end'])
})
it('把内部执行失败映射为查看执行和补充信息，不提供重试', () => {
  const task = makeTask({
    stopReason: 'temporary_failure',
    progress: { total: 3, completed: 1, inProgress: 1, pending: 1, needsReview: 0 },
    recovery: {
      kind: 'inspect_failure', reasonCode: 'internal', primaryAction: 'view_run',
      secondaryActions: ['supplement'], allowedActions: ['view_run', 'supplement', 'end'],
    },
  })
  expect(taskHeaderStatus(task)).toEqual({ label: '已暂停', type: 'default', active: false })
  expect(taskDescription(task)).toContain('未预期的错误')
  expect(taskDescription(task)).toContain('查看执行记录')
  expect(taskCanContinue(task)).toBe(false)
  expect(taskNeedsDecision(task)).toBe(true)
  expect(taskDecisionActions(task)).toEqual(['view_run', 'supplement', 'end'])
})
it('把工具批次失败映射为查看执行和补充信息，不提供重试', () => {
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
  expect(taskCanContinue(task)).toBe(false)
  expect(taskDecisionActions(task)).toEqual(['view_run', 'supplement', 'end'])
})

it('把操作记录持久化失败映射为查看执行和补充入口，不提供重试', () => {
  const task = makeTask({
    stopReason: 'temporary_failure',
    progress: { total: 3, completed: 1, inProgress: 1, pending: 1, needsReview: 0 },
    recovery: {
      kind: 'inspect_failure', reasonCode: 'operation_evidence', primaryAction: 'view_run',
      secondaryActions: ['supplement'], allowedActions: ['view_run', 'supplement', 'end'],
    },
  })
  expect(taskFailureDescription('operation_evidence')).toContain('操作记录')
  expect(taskFailureDescription('operation_evidence')).not.toContain('证据')
  expect(taskDescription(task)).toContain('停止自动续作')
  expect(taskCanContinue(task)).toBe(false)
  expect(taskDecisionActions(task)).toEqual(['view_run', 'supplement', 'end'])
})

it('把用量持久化失败映射为用量说明和补充入口，不用计量黑话', () => {
  const task = makeTask({
    stopReason: 'temporary_failure',
    progress: { total: 3, completed: 1, inProgress: 1, pending: 1, needsReview: 0 },
    recovery: {
      kind: 'inspect_failure', reasonCode: 'usage_persistence', primaryAction: 'view_run',
      secondaryActions: ['supplement'], allowedActions: ['view_run', 'supplement', 'end'],
    },
  })
  expect(taskFailureDescription('usage_persistence')).toContain('用量')
  expect(taskFailureDescription('usage_persistence')).not.toContain('计量')
  expect(taskDescription(task)).toContain('用量记录')
  expect(taskDescription(task)).not.toContain('计量')
  expect(taskDescription(task)).toContain('停止自动续作')
  expect(taskCanContinue(task)).toBe(false)
  expect(taskDecisionActions(task)).toEqual(['view_run', 'supplement', 'end'])
})

it('写前未执行事实统一走 continue_work，不再保留 verify_write 分支', () => {
  const task = makeTask({
    recovery: {
      kind: 'continue_work', reasonCode: 'write_rejected', primaryAction: 'continue',
      secondaryActions: ['supplement'], allowedActions: ['continue', 'supplement', 'view_run', 'end'],
    },
  })
  expect(taskDisplayStatus(task)).toBe('已暂停')
  expect(taskContinueLabel(task)).toBe('继续执行')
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

it('model_route_changed 提供明确原因说明以及继续和检查模型配置入口', () => {
  const task = makeTask({
    recovery: {
      kind: 'continue_work', reasonCode: 'model_route_changed', primaryAction: 'continue',
      secondaryActions: ['open_settings', 'supplement'],
      allowedActions: ['continue', 'open_settings', 'supplement', 'view_run', 'end'],
    },
  })
  expect(isTaskCircuitPause(task)).toBe(false)
  expect(taskFailureDescription('model_route_changed')).toContain('本次未发送模型请求')
  expect(taskDescription(task)).toContain('模型或供应商配置已变化')
  expect(taskDescription(task)).not.toBe('进度已保留，可以继续执行。')
  expect(taskDecisionActions(task)).toEqual(['continue', 'open_settings', 'supplement', 'view_run', 'end'])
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

it('写冲突恢复描述如实说明未在自动执行且面向多文件，不声称运行已继续或暴露旧措辞', () => {
  const task = makeTask({
    recovery: {
      kind: 'review_operations', reasonCode: 'write_conflict', primaryAction: 'review',
      secondaryActions: [], allowedActions: ['review', 'end'],
    },
  })
  const text = taskDescription(task)
  expect(text).toBe('任务当前未在自动执行；以下文件在写入后被外部修改，后续写入未执行。可让智能体读取当前版本后局部修改，或在确认不影响交付时处理这些未执行项。')
  expect(text).not.toContain('运行已继续')
  expect(text).not.toContain('该文件')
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

it('retry_later 使用重试按钮标签', () => {
  expect(taskContinueLabel(makeTask({
    recovery: { kind: 'retry_later', reasonCode: 'provider_timeout', primaryAction: 'continue', secondaryActions: [], allowedActions: ['continue', 'view_run', 'end'] },
  }))).toBe('重试')
})

it('授权重试后 continue_work 给出核对现场过渡说明而非默认进度已保留', () => {
  const task = makeTask({
    recovery: { kind: 'continue_work', reasonCode: '', primaryAction: 'continue', secondaryActions: [], allowedActions: ['continue', 'view_run', 'end'] },
    operations: [{
      id: 'op-retry', runId: 'run-1', tool: 'file_write', status: 'retry_authorized', scope: 'a.txt',
      evidence: '', retryOf: '', acceptedFailure: false, superseded: false, evidenceStale: false, reviewRequired: false, awaitingVerification: false,
    }],
  })
  expect(taskDescription(task)).toContain('已允许重试')
  expect(taskDescription(task)).not.toContain('进度已保留')
  task.operations![0].superseded = true
  expect(taskDescription(task)).toBe('进度已保留，可以继续执行。')
})

it('上下文超长与整理失败走暂停说明，不落入普通失败红框码', () => {
  expect(runPauseReason('context_window_exceeded')).toContain('上下文限制')
  expect(runPauseReason('context_compression_failed')).toContain('上下文整理失败')
  expect(taskFailureDescription('context_window_exceeded')).toBe(runPauseReason('context_window_exceeded'))
  expect(taskDescription(makeTask({
    recovery: { kind: 'continue_work', reasonCode: 'context_window_exceeded', primaryAction: 'continue', secondaryActions: [], allowedActions: ['continue', 'view_run', 'end'] },
  }))).toBe(runPauseReason('context_window_exceeded'))
})

it('未识别的英文停止原因回退固定中文而不直出枚举', () => {
  expect(taskStopReasonLabel('some_internal_stop')).toBe('上次执行已结束。')
  expect(taskStopReasonLabel('context_window_exceeded')).toContain('上下文限制')
})

it('新增失败码均有中文说明，且区分操作未执行与结果未确认', () => {
  for (const code of [
    'provider_tls', 'plan_read_only', 'context_load_failed', 'run_prepare_failed',
    'operation_evidence_not_started', 'operation_evidence_unconfirmed',
  ]) {
    const text = taskFailureDescription(code)
    expect(text.length).toBeGreaterThan(0)
    expect(text).not.toMatch(/[a-zA-Z]{4,}/)
  }
  expect(taskFailureDescription('provider_tls')).toBe('模型接口证书校验失败，请检查证书配置或系统时间。')
  expect(taskFailureDescription('operation_evidence_not_started')).toContain('本次操作未执行')
  expect(taskFailureDescription('operation_evidence_unconfirmed')).toContain('操作可能已执行')

  const notStarted = makeTask({
    recovery: { kind: 'inspect_failure', reasonCode: 'operation_evidence_not_started', primaryAction: 'view_run', secondaryActions: ['supplement'], allowedActions: ['view_run', 'supplement', 'end'] },
  })
  expect(taskDescription(notStarted)).toContain('本次操作未执行')
  notStarted.recovery.allowedActions = ['view_run', 'end']
  expect(taskDescription(notStarted)).not.toContain('补充新信息')

  const unconfirmed = makeTask({
    recovery: { kind: 'inspect_failure', reasonCode: 'operation_evidence_unconfirmed', primaryAction: 'view_run', secondaryActions: [], allowedActions: ['view_run', 'end'] },
  })
  expect(taskDescription(unconfirmed)).toContain('操作可能已执行')
  expect(taskDescription(unconfirmed)).toContain('先核对')
  expect(taskDescription(unconfirmed)).not.toContain('核对现场')
})

it('review_operations 不再展示 write_rejected 旧文案并说明核对目标环境', () => {
  const text = taskDescription(makeTask({
    status: 'needs_review',
    recovery: { kind: 'review_operations', reasonCode: 'write_rejected', primaryAction: 'review', secondaryActions: [], allowedActions: ['review', 'view_run', 'end'] },
  }))
  expect(text).toBe('部分操作的结果尚未确认，请先核对目标环境的实际结果，再确认是否已生效。')
})

it('retry_finalization 区分终态保存失败与任务状态冲突', () => {
  expect(taskDescription(makeTask({
    recovery: { kind: 'retry_finalization', reasonCode: 'terminal_persistence', primaryAction: 'retry_sync', secondaryActions: [], allowedActions: ['retry_sync', 'view_run', 'end'] },
  }))).toContain('终态保存失败')
  expect(taskDescription(makeTask({
    recovery: { kind: 'retry_finalization', reasonCode: 'task_state_conflict', primaryAction: 'retry_sync', secondaryActions: [], allowedActions: ['retry_sync', 'view_run', 'end'] },
  }))).toContain('任务状态保存冲突')
})

it('cleanUserFacingError 保留中文业务提示并拦截英文堆栈与 SQL 原文', () => {
  expect(cleanUserFacingError(new Error('当前存在未结束的计划，请先处理'), '兜底')).toBe('当前存在未结束的计划，请先处理')
  expect(cleanUserFacingError(new Error('sql: database is locked'), '兜底')).toBe('兜底')
  expect(cleanUserFacingError(new Error('SQLITE_BUSY 或 panic: nil pointer'), '兜底')).toBe('兜底')
  expect(cleanUserFacingError(new Error('rpc error: code = Unavailable'), '兜底')).toBe('兜底')
  expect(cleanUserFacingError(new Error('连接失败: dial tcp 127.0.0.1:3000'), '兜底')).toBe('兜底')
  expect(cleanUserFacingError(new Error('连接失败: x509 certificate error'), '兜底')).toBe('兜底')
  expect(cleanUserFacingError(new Error('请求失败: https://example.test/private'), '兜底')).toBe('兜底')
  expect(cleanUserFacingError(new Error('读取失败: C:\\private\\data.db'), '兜底')).toBe('兜底')
  expect(cleanUserFacingError(null, '兜底')).toBe('兜底')
})

it('chatErrorBannerText 在会话与计划错误都为空时不显示红框', () => {
  expect(chatErrorBannerText('', '')).toBe('')
  expect(chatErrorBannerText('   ', '')).toBe('')
  expect(chatErrorBannerText(undefined, undefined)).toBe('')
})

it('chatErrorBannerText 会话错误优先，计划错误仅在非空时展示', () => {
  expect(chatErrorBannerText('消息发送失败，请重试。', '计划错误')).toBe('消息发送失败，请重试。')
  expect(chatErrorBannerText('', '计划操作失败，请重试。')).toBe('计划操作失败，请重试。')
  expect(chatErrorBannerText('', 'sql: database is locked')).toBe('计划操作未能完成，请稍后重试。')
})
