import type { ConversationTaskDTO } from '@/api'

export type TaskAction =
  | 'continue'
  | 'supplement'
  | 'review'
  | 'recheck'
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
    case 'continue_work':
    case 'finish_result':
    case 'retry_later': return '已暂停'
    case 'review_operations':
    case 'recheck_workspace':
    case 'fix_configuration':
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

export function taskPrimaryLabel(task: ConversationTaskDTO): string {
  switch (task.recovery.primaryAction) {
    case 'continue': return '继续'
    case 'review': return '核对操作结果'
    case 'recheck': return '重新核对'
    case 'open_settings': return '检查模型配置'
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
        (task.recovery.allowedActions.includes('continue') ? '进度已保留，可以继续执行。' : '')
    case 'finish_result':
      return runPauseReason(task.recovery.reasonCode) ||
        (task.recovery.reasonCode ? '' : '工作项已完成，尚未确认最终结果。已暂停自动执行。')
    case 'review_operations':
      if (task.recovery.reasonCode === 'write_conflict') return '文件已被修改，写入已停止。请先核对当前版本，再决定是否允许重试。'
      if (task.recovery.reasonCode === 'write_rejected') return '写入尚未执行。接受失败后仍需核验交付结果。'
      return '有操作结果无法确认，需要先处理。'
    case 'recheck_workspace':
      if (task.recovery.reasonCode === 'workspace_changed') return taskFailureDescription('workspace_changed')
      return '工作区或文件有变化，请重新核对工作区。'
    case 'fix_configuration':
      return taskFailureDescription(task.recovery.reasonCode)
    default:
      return ''
  }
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
  if (task.planId || task.goalId || task.activeRunId || ['completed', 'ended'].includes(task.status)) return false
  if (!['continue_work', 'finish_result', 'retry_later', 'review_operations', 'recheck_workspace', 'fix_configuration', 'await_acceptance'].includes(task.recovery.kind)) return false
  if (task.recovery.kind === 'review_operations') {
    return task.recovery.allowedActions.includes('review') &&
      (task.operations ?? []).some((operation) => operationReviewActions(operation).length > 0)
  }
  return task.recovery.allowedActions.some((action) => ['continue', 'review', 'recheck', 'open_settings'].includes(action))
}

export function taskDecisionActions(task: ConversationTaskDTO): TaskAction[] {
  return task.recovery.allowedActions.filter((action): action is TaskAction =>
    ['continue', 'review', 'recheck', 'open_settings'].includes(action),
  )
}

export function runPauseReason(code?: string): string {
  switch (code) {
    case 'iteration_limit': return '本轮已达到执行上限。'
    case 'no_progress': return '多次调用同一工具后结果没有变化，已暂停任务。'
    case 'workspace_inspection_failed': return '工作区检查暂时失败，请稍后重试。'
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
    case 'write_conflict': return '文件已被修改，写入已停止'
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
    case 'tool_failed': return '工具执行失败，请查看失败步骤后决定是否继续。'
    case 'workspace_changed': return '工作区身份或权限已变化，请重新核对工作区。'
    case 'write_conflict': return '写入冲突。重试前请核对外部修改。'
    case 'workspace_inspection_failed': return '工作区检查暂时失败，请稍后重试。'
    case 'operation_unknown': return '有操作结果尚未确认，请先核验。'
    case 'interrupted': return '上次执行已中断。'
    case 'authorization_expired': return '本轮完全访问已到期。'
    case 'authorization_revoked': return '本轮完全访问已撤回。'
    case 'user_cancelled': return '本轮执行已停止。'
    case 'internal': return '本轮执行遇到内部错误。'
    default: return runPauseReason(code)
  }
}
