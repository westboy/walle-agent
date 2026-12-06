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
