import type { GoalDTO } from '@/api'

const actions = ['pause', 'resume', 'confirm', 'clarify', 'edit_criteria', 'confirm_criteria', 'review'] as const
export type GoalPrimaryAction = typeof actions[number] | 'none'

export function goalPrimaryAction(goal: Pick<GoalDTO, 'status' | 'allowedActions'>, acting = false): GoalPrimaryAction {
  if (acting) return 'none'
  return actions.find(action => action === goal.allowedActions?.[0]) ?? 'none'
}

export function goalStatusLabel(status: string): string {
  switch (status) {
    case 'active': return '进行中'
    case 'paused': return '已暂停'
    case 'awaiting_review': return '待验收'
    case 'blocked': return '需要你处理'
    case 'completed': return '已达成'
    case 'cancelled': return '已终止'
    case 'failed': return '执行失败'
    default: return status
  }
}

export function formatGoalUsage(used: number, limit: number): string {
  return limit > 0 ? `${used} / ${limit}` : String(used)
}

export function formatActiveDuration(ms: number): string {
  const seconds = Math.max(0, Math.floor(ms / 1000))
  const hours = Math.floor(seconds / 3600)
  const minutes = Math.floor((seconds % 3600) / 60)
  const rest = seconds % 60
  return `${hours ? `${hours}小时` : ''}${minutes ? `${minutes}分` : ''}${rest}秒`
}
