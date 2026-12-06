export function approvalModeLabel(mode: string): string {
  switch (mode) {
    case 'strict':
    case 'balanced': return '请求批准'
    case 'auto': return '仅高风险需批准'
    default: return '审批'
  }
}

export function approvalModeDescription(mode: string): string {
  switch (mode) {
    case 'strict':
    case 'balanced': return '中高风险操作需要批准'
    case 'auto': return '写文件和执行命令仍需批准'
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
