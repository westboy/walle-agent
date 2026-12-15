export function approvalModeLabel(mode: string): string {
  switch (mode) {
    case 'strict':
    case 'balanced': return '中高风险需批准'
    case 'auto': return '仅高风险需批准'
    default: return '审批'
  }
}

export function approvalModeDescription(mode: string): string {
  switch (mode) {
    case 'strict': return '所有非低风险操作需要批准'
    case 'balanced': return '低风险操作可直接执行，中高风险操作需批准'
    case 'auto': return '中低风险操作可直接执行，写文件、执行命令等高风险操作仍需批准'
    default: return ''
  }
}

export function fullAccessStopReason(reason?: string): string {
  switch (reason) {
    case 'authorization_expired': return '本轮完全访问已到期'
    case 'authorization_revoked': return '本轮完全访问已撤回'
    default: return ''
  }
}

export interface ApprovalSourceIdentity {
  conversationId?: string
  runId?: string
  toolIdentity?: string
}

export function approvalSourceIssues(source?: ApprovalSourceIdentity): string[] {
  if (!source) return ['来源对话 ID 缺失', '来源 Run ID 缺失', '工具身份缺失']
  return [
    source.conversationId?.trim() ? '' : '来源对话 ID 缺失',
    source.runId?.trim() ? '' : '来源 Run ID 缺失',
    source.toolIdentity?.trim() ? '' : '工具身份缺失',
  ].filter(Boolean)
}
