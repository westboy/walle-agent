import type { ConversationTaskDTO } from '@/api'

export type TaskAction =
  | 'continue'
  | 'supplement'
  | 'review'
  | 'recheck'
  | 'retry_sync'
  | 'bind_workspace'
  | 'view_run'
  | 'view_plan'
  | 'view_goal'
  | 'open_settings'
  | 'end'

export function taskStatusLabel(status: string): string {
  switch (status) {
    case 'pending':
    case 'running':
    case 'waiting_approval': return '运行中'
    case 'awaiting_plan':
    case 'needs_review':
    case 'awaiting_acceptance': return '待处理'
    case 'ready': return '已暂停'
    case 'completed': return '已完成'
    case 'ended': return '已结束'
    default: return '状态未知'
  }
}

export function taskDisplayStatus(task: ConversationTaskDTO): string {
  switch (task.recovery.kind) {
    case 'active': return '运行中'
    case 'finish_result': return '待完成'
    case 'continue_work':
    case 'retry_later':
    case 'inspect_failure':
    case 'retry_finalization': return '已暂停'
    case 'review_operations':
    case 'verify_write':
    case 'recheck_workspace':
    case 'fix_configuration':
    case 'bind_workspace':
    case 'await_plan':
    case 'await_acceptance':
    case 'view_goal': return '待处理'
    default: return taskStatusLabel(task.status)
  }
}

export type TaskHeaderStatus = {
  label: string
  type: 'info' | 'warning' | 'error' | 'success' | 'default'
  active: boolean
}

export function taskHeaderStatus(task: ConversationTaskDTO): TaskHeaderStatus {
  const label = taskDisplayStatus(task)
  if (task.recovery.kind === 'active') return { label, type: 'info', active: true }
  if (label === '待处理') return { label, type: 'warning', active: false }
  if (task.status === 'completed') return { label, type: 'success', active: false }
  return { label, type: 'default', active: false }
}

export function taskContinueLabel(task: ConversationTaskDTO): string {
  if (task.recovery.kind === 'finish_result') return '整理并完成'
  if (task.recovery.kind === 'verify_write') return '核对并继续'
  return '继续执行'
}

export function taskPrimaryLabel(task: ConversationTaskDTO): string {
  switch (task.recovery.primaryAction) {
    case 'continue': return task.recovery.kind === 'finish_result' ? '整理并完成' : task.recovery.kind === 'verify_write' ? '核对并继续' : '继续'
    case 'review': return '核对操作结果'
    case 'recheck': return '重新核对'
    case 'retry_sync': return '重试保存结果'
    case 'bind_workspace': return '选择工作目录'
    case 'open_settings': return ['capability_unavailable', 'tool_failed'].includes(task.recovery.reasonCode) ? '检查工具配置' : '检查模型配置'
    case 'view_run': return '查看执行'
    case 'view_plan': return '查看计划'
    case 'view_goal': return '查看目标'
    default: return '查看任务'
  }
}

export function taskDescription(task: ConversationTaskDTO): string {
  switch (task.recovery.kind) {
    case 'continue_work':
      return runPauseReason(task.recovery.reasonCode) ||
        taskFailureDescription(task.recovery.reasonCode) ||
        (task.recovery.allowedActions.includes('continue') ? '进度已保留，可以继续执行。' : '')
    case 'retry_later':
      return taskFailureDescription(task.recovery.reasonCode) || '服务暂时繁忙或响应超时，请稍后重试。'
    case 'finish_result':
      return task.progress.total > 0
        ? '所有工作项已完成。walle 会核对结果并生成总结，然后完成任务。'
        : '执行已结束，但尚未提交任务完成证据。walle 会核对操作结果并生成总结，然后完成任务。'
    case 'verify_write':
      return '写入尚未执行。请核对当前文件后继续；如不再重试，由智能体说明理由并接受失败。'
    case 'review_operations':
      if (task.recovery.reasonCode === 'write_conflict') return '运行已继续；该文件本次写入未执行。可让智能体读取当前版本并局部重放，或最后统一处理仍未解决的冲突。'
      if (task.recovery.reasonCode === 'write_rejected') return '写入尚未执行。接受失败后仍需核验交付结果。'
      return '有操作结果无法确认，需要先处理。'
    case 'recheck_workspace':
      if (task.recovery.reasonCode === 'workspace_changed') return taskFailureDescription('workspace_changed')
      return '工作区或文件有变化，请重新核对工作区。'
    case 'fix_configuration':
      if (task.recovery.reasonCode === 'capability_unavailable') return '本轮需要的工具未启用。请检查能力预设或工具权限后继续。'
      if (task.recovery.reasonCode === 'tool_failed') return '本轮工具准备失败，请检查工具注册、预设或权限配置。'
      return taskFailureDescription(task.recovery.reasonCode)
    case 'bind_workspace':
      return '当前任务需要本地文件或命令能力，但会话尚未绑定工作区。请选择目录后继续。'
    case 'retry_finalization':
      return '执行已结束，但终态保存失败。重试只保存结果，不会重新运行模型或工具。'
    case 'inspect_failure': {
      const canSupplement = task.recovery.allowedActions.includes('supplement')
      if (task.recovery.reasonCode === 'write_rejected_repeated') {
        return canSupplement
          ? '同一写入连续三次未执行，已暂停自动推进。可查看执行详情，或补充新信息后重试。'
          : '同一写入连续三次未执行，已暂停自动推进。可查看执行详情核对现场。'
      }
      if (task.recovery.reasonCode === 'operation_failed_repeated') {
        return canSupplement
          ? '同一操作连续三次失败，已暂停自动推进。可查看执行详情，或补充新指令后继续。'
          : '同一操作连续三次失败，已暂停自动推进。可查看执行详情核对现场。'
      }
      if (task.recovery.reasonCode === 'usage_persistence') return '无法保存模型请求计量，已停止自动续作。请检查本地存储后查看执行诊断。'
      if (task.recovery.reasonCode === 'operation_evidence') return '无法保存工具操作证据，已停止自动续作。请检查本地存储后查看执行诊断。'
      if (task.recovery.reasonCode === 'tool_batch_failed') {
        return canSupplement
          ? '工具批次执行失败，已停止自动续作。请查看执行诊断后决定是否补充新指令。'
          : '工具批次执行失败，已停止自动续作。请查看执行诊断核对现场。'
      }
      return canSupplement
        ? '本轮执行遇到内部错误，已停止自动续作。请查看执行诊断后决定是否补充新指令。'
        : '本轮执行遇到内部错误，已停止自动续作。请查看执行诊断核对现场。'
    }
    default:
      return ''
  }
}

export function isTaskCircuitPause(task: ConversationTaskDTO): boolean {
  return task.recovery.kind === 'inspect_failure' &&
    (task.recovery.reasonCode === 'write_rejected_repeated' ||
      task.recovery.reasonCode === 'operation_failed_repeated')
}

export function taskCompactDescription(task: ConversationTaskDTO): string {
  if (isTaskCircuitPause(task)) {
    return task.recovery.reasonCode === 'write_rejected_repeated'
      ? '同一写入连续三次未执行，已暂停自动推进。'
      : '同一操作连续三次失败，已暂停自动推进。'
  }
  return taskDescription(task)
}

export function taskCanContinue(task: ConversationTaskDTO): boolean {
  return task.recovery.primaryAction === 'continue' && task.recovery.allowedActions.includes('continue')
}

export function currentConversationTask(tasks: ConversationTaskDTO[], selectedId?: string): ConversationTaskDTO | undefined {
  const activeStates = new Set(['pending', 'running', 'waiting_approval'])
  return tasks.find((task) => task.id === selectedId) ??
    tasks.find((task) => !!task.activeRunId && activeStates.has(task.status)) ??
    tasks.find(taskCanContinue) ??
    tasks[0]
}

export function operationReviewActions(operation: ConversationTaskDTO['operations'][number]): string[] {
  if (operation.reviewActions != null) return operation.reviewActions
  // 兼容尚未返回逐操作动作的历史未知回执。
  return operation.reviewRequired && operation.status === 'unknown'
    ? ['verified_applied', 'verified_not_applied', 'retry_authorized'] : []
}

export function taskNeedsDecision(task: ConversationTaskDTO): boolean {
  if (task.recovery.kind === 'retry_finalization') {
    return task.recovery.allowedActions.includes('retry_sync')
  }
  if (task.planId || task.goalId || task.activeRunId || ['completed', 'ended'].includes(task.status)) return false
  if (!['continue_work', 'finish_result', 'retry_later', 'review_operations', 'verify_write', 'recheck_workspace', 'fix_configuration', 'bind_workspace', 'inspect_failure', 'retry_finalization', 'await_acceptance'].includes(task.recovery.kind)) return false
  if (task.recovery.kind === 'inspect_failure') {
    return task.recovery.allowedActions.some((action) => ['view_run', 'supplement', 'end'].includes(action))
  }
  if (task.recovery.kind === 'review_operations') {
    return task.recovery.allowedActions.includes('review') &&
      (task.operations ?? []).some((operation) => operationReviewActions(operation).length > 0)
  }
  return task.recovery.allowedActions.some((action) => ['continue', 'review', 'recheck', 'bind_workspace', 'open_settings', 'end'].includes(action))
}

export function taskDecisionActions(task: ConversationTaskDTO): TaskAction[] {
  if (task.recovery.kind === 'none' || task.recovery.kind === 'active') return []
  if (task.recovery.kind === 'review_operations') {
    return task.recovery.allowedActions.filter((action): action is TaskAction => action === 'review')
  }
  return task.recovery.allowedActions.filter((action): action is TaskAction =>
    ['continue', 'supplement', 'review', 'recheck', 'retry_sync', 'bind_workspace', 'open_settings', 'view_run', 'end'].includes(action),
  )
}

export function runPauseReason(code?: string): string {
  switch (code) {
    case 'iteration_limit': return '本轮已达到执行上限。'
    case 'no_progress': return '多次调用同一工具后结果没有变化，已暂停任务。'
    case 'workspace_unbound': return '任务需要本地能力，但当前会话尚未绑定工作区。'
    case 'capability_unavailable': return '任务需要的工具本轮不可用，已暂停自动执行。'
    case 'workspace_inspection_failed': return '工作区检查暂时失败，请稍后重试。'
    case 'operation_unknown': return '有操作结果尚未确认，请先核验。'
    default: return ''
  }
}

export function taskStopReasonLabel(reason: string): string {
  switch (reason) {
    case 'temporary_failure': return '上次执行遇到临时故障'
    case 'user_cancelled':
    case 'cancelled':
    case 'user_stopped': return '用户停止了上次执行'
    case 'interrupted': return '上次执行中断'
    case 'scope_changed':
    case 'workspace_changed': return '工作区状态有变化，请核对已有结果'
    case 'write_conflict': return '部分文件写入未执行'
    case 'unknown_effect':
    case 'operation_unknown': return '有操作结果无法确认'
    case 'budget_exhausted': return '上次执行预算已用尽'
    case 'authorization_expired': return '本轮完全访问已到期'
    case 'authorization_revoked': return '本轮完全访问已撤回'
    default: return runPauseReason(reason) || reason
  }
}

export function taskFailureDescription(code: string): string {
  switch (code) {
    case 'context_window_exceeded': return '内容超出模型的上下文限制，请精简输入或缩小读取范围。'
    case 'context_compression_failed': return '上下文整理失败，已保留进度。请检查模型配置后继续。'
    case 'budget_exhausted': return '本次执行预算已用尽。'
    case 'provider_auth': return '无法验证 API 密钥，请检查模型配置。'
    case 'provider_quota': return '模型账户余额或可用额度不足，请检查账户。'
    case 'provider_invalid_request': return '模型请求参数无效，请检查模型配置。'
    case 'model_not_found': return '模型不存在，请检查模型配置。'
    case 'provider_rate_limit': return '请求过于频繁，请稍后重试。'
    case 'provider_timeout': return '等待模型回复超时，请重试。'
    case 'provider_network': return '模型服务连接失败，请检查网络后重试。'
    case 'provider_server': return '模型服务暂时不可用，请稍后重试。'
    case 'tool_failed': return '工具准备失败，请检查工具注册、预设或权限配置。'
    case 'workspace_changed': return '工作区身份或权限已变化，请重新核对工作区。'
    case 'workspace_unbound': return '当前会话尚未绑定工作区，本地文件与 Shell 能力不可用。'
    case 'capability_unavailable': return '本轮需要的工具未启用，请检查能力预设或工具权限。'
    case 'write_conflict': return '写入冲突。智能体可读取当前版本并局部重放；无法自动处理时再统一核对。'
    case 'workspace_inspection_failed': return '工作区检查暂时失败，请稍后重试。'
    case 'operation_unknown': return '有操作结果尚未确认，请先核验。'
    case 'interrupted': return '上次执行已中断。'
    case 'authorization_expired': return '本轮完全访问已到期。'
    case 'authorization_revoked': return '本轮完全访问已撤回。'
    case 'user_cancelled': return '本轮执行已停止。'
    case 'usage_persistence': return '无法保存模型请求计量，已停止执行。请检查本地存储。'
    case 'operation_evidence': return '无法保存工具操作证据，已停止执行。请检查本地存储并查看执行诊断。'
    case 'write_rejected_repeated': return '同一写入连续三次未执行，已停止自动推进。'
    case 'operation_failed_repeated': return '同一操作连续三次失败，已停止自动推进。'
    case 'tool_batch_failed': return '工具批次执行失败，已停止执行。请查看执行诊断。'
    case 'terminal_persistence': return '执行已结束，但终态保存失败。请重试保存结果，不会重新执行。'
    case 'task_state_conflict': return '执行已结束，但任务状态保存冲突。请重试保存结果，不会重新执行。'
    case 'internal': return '本轮执行遇到内部错误。'
    default: return runPauseReason(code)
  }
}
