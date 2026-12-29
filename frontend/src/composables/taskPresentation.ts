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
  if (task.recovery.kind === 'retry_later') return '重试'
  return '继续执行'
}

export function taskDescription(task: ConversationTaskDTO): string {
  switch (task.recovery.kind) {
    case 'continue_work': {
      const hasAuthorizedRetry = (task.operations ?? []).some(operation => operation.status === 'retry_authorized' && !operation.superseded)
      return runPauseReason(task.recovery.reasonCode) ||
        taskFailureDescription(task.recovery.reasonCode) ||
        (hasAuthorizedRetry
          ? '已允许重试。点击「继续执行」后，智能体会先核对当前状态再修改，不会直接按旧内容覆盖。'
          : task.recovery.allowedActions.includes('continue') ? '进度已保留，可以继续执行。' : '')
    }
    case 'retry_later':
      return taskFailureDescription(task.recovery.reasonCode) || '服务暂时繁忙或响应超时，请稍后重试。'
    case 'finish_result':
      return task.progress.total > 0
        ? '所有工作项已完成。walle 会核对结果并生成总结，然后完成任务。'
        : '执行已结束，但尚未提交任务完成证据。walle 会核对操作结果并生成总结，然后完成任务。'
    case 'review_operations':
      if (task.recovery.reasonCode === 'write_conflict') return '任务当前未在自动执行；以下文件在写入后被外部修改，后续写入未执行。可让智能体读取当前版本后局部修改，或在确认不影响交付时处理这些未执行项。'
      return '部分操作的结果尚未确认，请先核对目标环境的实际结果，再确认是否已生效。'
    case 'recheck_workspace':
      if (task.recovery.reasonCode === 'workspace_changed') return taskFailureDescription('workspace_changed')
      return '工作区或文件有变化，请重新核对工作区。'
    case 'fix_configuration':
      if (task.recovery.reasonCode === 'capability_unavailable') return '本轮需要的工具未启用。请检查能力预设或工具权限后继续。'
      return taskFailureDescription(task.recovery.reasonCode)
    case 'bind_workspace':
      return '当前任务需要本地文件或命令能力，但会话尚未绑定工作区。请选择目录后继续。'
    case 'retry_finalization':
      if (task.recovery.reasonCode === 'task_state_conflict') return '执行已结束，但任务状态保存冲突。重试只保存结果，不会重新运行模型或工具。'
      return '执行已结束，但终态保存失败。重试只保存结果，不会重新运行模型或工具。'
    case 'inspect_failure': {
      const canSupplement = task.recovery.allowedActions.includes('supplement')
      if (task.recovery.reasonCode === 'write_rejected_repeated') {
        return canSupplement
          ? '同一写入连续三次未执行，已暂停自动推进。可查看执行详情，或补充新信息后重试。'
          : '同一写入连续三次未执行，已暂停自动推进。可查看执行详情了解原因。'
      }
      if (task.recovery.reasonCode === 'operation_failed_repeated') {
        return canSupplement
          ? '同一操作连续三次失败，已暂停自动推进。可查看执行详情，或补充新指令后继续。'
          : '同一操作连续三次失败，已暂停自动推进。可查看执行详情了解原因。'
      }
      if (task.recovery.reasonCode === 'usage_persistence') return '无法保存本轮模型用量记录，已停止自动续作。请检查本地存储后可查看执行。'
      if (task.recovery.reasonCode === 'operation_evidence_not_started') {
        return canSupplement
          ? '无法保存操作记录，本次操作未执行，已停止自动续作。请检查本地存储后可继续，或补充新信息后重试。'
          : '无法保存操作记录，本次操作未执行，已停止自动续作。请检查本地存储后处理。'
      }
      if (task.recovery.reasonCode === 'operation_evidence_unconfirmed') {
        return '操作回执保存失败，操作可能已执行。请先核对目标文件或现场实际状态，再决定是否继续。'
      }
      if (task.recovery.reasonCode === 'operation_evidence') return '无法保存操作记录，已停止自动续作。请检查本地存储后可查看执行。'
      if (task.recovery.reasonCode === 'tool_batch_failed') {
        return canSupplement
          ? '工具批次执行失败，已停止自动续作。可查看执行记录，或补充新指令后继续。'
          : '工具批次执行失败，已停止自动续作。可查看执行记录了解详情。'
      }
      return canSupplement
        ? '本轮执行遇到未预期的错误，已停止自动续作。可查看执行记录，或补充新指令后继续。'
        : '本轮执行遇到未预期的错误，已停止自动续作。可查看执行记录了解详情。'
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
  if (!['continue_work', 'finish_result', 'retry_later', 'review_operations', 'recheck_workspace', 'fix_configuration', 'bind_workspace', 'inspect_failure', 'retry_finalization', 'await_acceptance'].includes(task.recovery.kind)) return false
  if (task.recovery.kind === 'inspect_failure') {
    return task.recovery.allowedActions.some((action) => ['view_run', 'supplement', 'end'].includes(action))
  }
  if (task.recovery.kind === 'review_operations') {
    return task.recovery.allowedActions.some((action) => ['review', 'view_run', 'end'].includes(action))
  }
  return task.recovery.allowedActions.some((action) => ['continue', 'review', 'recheck', 'bind_workspace', 'open_settings', 'end'].includes(action))
}

export function taskDecisionActions(task: ConversationTaskDTO): TaskAction[] {
  if (task.recovery.kind === 'none' || task.recovery.kind === 'active' || task.recovery.kind === 'review_operations') return []
  return task.recovery.allowedActions.filter((action): action is TaskAction =>
    ['continue', 'supplement', 'review', 'recheck', 'retry_sync', 'bind_workspace', 'open_settings', 'view_run', 'end'].includes(action),
  )
}

export function runPauseReason(code?: string): string {
  switch (code) {
    case 'iteration_limit': return '本轮已达到执行上限。'
    case 'no_progress': return '模型或工具执行没有新的进展，已暂停任务。'
    case 'workspace_unbound': return '任务需要本地能力，但当前会话尚未绑定工作区。'
    case 'capability_unavailable': return '任务需要的工具本轮不可用，已暂停自动执行。'
    case 'workspace_inspection_failed': return '工作区检查暂时失败，请稍后重试。'
    case 'operation_unknown': return '有操作结果尚未确认，请先核验。'
    case 'context_window_exceeded': return '内容超出模型的上下文限制，请精简输入或缩小读取范围。'
    case 'context_compression_failed': return '上下文整理失败，已保留进度。请检查模型配置后继续。'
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
    case 'authorization_revoked': return '本轮完全访问已停止'
    default: return runPauseReason(reason) || '上次执行已结束。'
  }
}

export function taskFailureDescription(code: string): string {
  switch (code) {
    case 'context_window_exceeded': return '内容超出模型的上下文限制，请精简输入或缩小读取范围。'
    case 'context_compression_failed': return '上下文整理失败，已保留进度。请检查模型配置后继续。'
    case 'budget_exhausted': return '本次执行预算已用尽。'
    case 'provider_auth': return '无法验证 API 密钥，请检查模型配置。'
    case 'provider_quota': return '模型账户余额或可用额度不足，请检查账户。'
    case 'provider_tls': return '模型接口证书校验失败，请检查证书配置或系统时间。'
    case 'provider_invalid_request': return '模型请求参数无效，请检查模型配置。'
    case 'model_not_found': return '模型不存在，请检查模型配置。'
    case 'provider_incomplete': return '模型回复未完整完成，已保留当前内容。'
    case 'model_route_changed': return '模型或供应商配置已变化（可能已停用），本次未发送模型请求。可检查模型配置，或切换模型后继续。'
    case 'provider_rate_limit': return '请求过于频繁，请稍后重试。'
    case 'provider_timeout': return '等待模型回复超时，请重试。'
    case 'provider_network': return '模型服务连接失败，请检查网络后重试。'
    case 'provider_server': return '模型服务暂时不可用，请稍后重试。'
    case 'plan_read_only': return '计划模式下已阻止运行外部命令脚本，本轮未执行修改。如需执行修改，请退出计划模式后重试。'
    case 'context_load_failed': return '无法读取会话历史或恢复任务上下文，已暂停本轮。请检查本地存储后重试。'
    case 'run_prepare_failed': return '本次执行未能启动，请检查工作区与模型配置后重试。'
    case 'tool_failed': return '工具调用未能完成，已停止执行。可查看执行记录后继续执行。'
    case 'workspace_changed': return '工作区身份或权限已变化，请重新核对工作区。'
    case 'workspace_unbound': return '当前会话尚未绑定工作区，本地文件与 Shell 能力不可用。'
    case 'capability_unavailable': return '本轮需要的工具未启用，请检查能力预设或工具权限。'
    case 'write_conflict': return '文件在写入前已被其他修改更新，本次写入未执行。可让智能体读取最新内容后局部修改。'
    case 'workspace_inspection_failed': return '工作区检查暂时失败，请稍后重试。'
    case 'operation_unknown': return '有操作结果尚未确认，请先核验。'
    case 'interrupted': return '上次执行已中断。'
    case 'authorization_expired': return '本轮完全访问已到期。'
    case 'authorization_revoked': return '本轮完全访问已停止。'
    case 'user_cancelled': return '本轮执行已停止。'
    case 'usage_persistence': return '无法保存本轮模型用量记录，已停止执行。请检查本地存储。'
    case 'operation_evidence': return '无法保存操作记录，已停止执行。请检查本地存储。'
    case 'operation_evidence_not_started': return '无法保存操作记录，本次操作未执行，已停止执行。请检查本地存储后可继续。'
    case 'operation_evidence_unconfirmed': return '操作回执保存失败，操作可能已执行。请先核对目标文件或现场实际状态，再决定是否继续。'
    case 'write_rejected_repeated': return '同一写入连续三次未执行，已停止自动推进。'
    case 'operation_failed_repeated': return '同一操作连续三次失败，已停止自动推进。'
    case 'tool_batch_failed': return '工具批次执行失败，已停止执行。可查看执行记录了解详情。'
    case 'terminal_persistence': return '保存执行进度时写入本地存储失败，已停止本轮。请检查本地存储后重试。'
    case 'task_state_conflict': return '任务状态在保存时发生变化，已停止本轮。可基于最新任务状态继续。'
    case 'internal': return '本轮执行遇到未预期的错误，已停止。可查看执行记录了解详情。'
    default: return runPauseReason(code)
  }
}

/** 面向用户的失败提示清洗：保留简短中文业务说明，拦截英文堆栈、SQL 与内部错误原文。 */
export function cleanUserFacingError(cause: unknown, fallback: string): string {
  const raw = cause instanceof Error ? cause.message : typeof cause === 'string' ? cause : ''
  const text = raw.trim()
  if (!text) return fallback
  const hasChinese = /[一-鿿]/.test(text)
  const looksTechnical = /(sql:|sqlite_|panic:|goroutine |\.go:\d+|exception|stack ?trace|\bat\s+\S+\s*\(|x509|dial tcp|https?:\/\/|\b(?:ECONNREFUSED|ECONNRESET|ENOTFOUND|ETIMEDOUT)\b|[a-z]:[\\/])/i.test(text)
  if (hasChinese && !looksTechnical && !text.includes('::') && text.length <= 200) return text
  return fallback
}

/** 聊天区全局错误横幅：可选错误源为空时不展示对应兜底，避免无错误也弹红框。 */
export function chatErrorBannerText(conversationError: unknown, planError: unknown): string {
  const conversation = cleanUserFacingError(conversationError, '')
  if (conversation) return conversation
  const plan = planError instanceof Error ? planError.message : typeof planError === 'string' ? planError : ''
  return plan.trim() ? cleanUserFacingError(planError, '计划操作未能完成，请稍后重试。') : ''
}
