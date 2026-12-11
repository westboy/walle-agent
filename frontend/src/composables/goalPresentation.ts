import type { GoalDTO } from '@/api'

export type GoalPrimaryAction = 'pause' | 'resume' | 'confirm' | 'replace' | 'none'
type GoalCriterionStatus = Pick<GoalDTO['criteria'][number], 'status'>

export function goalPrimaryAction(
  goal: Pick<GoalDTO, 'status'> & { criteria?: GoalCriterionStatus[] },
  acting = false,
): GoalPrimaryAction {
  if (acting) return 'none'
  if (goal.status === 'active') return 'pause'
  if (goal.status === 'awaiting_review') {
    return goal.criteria?.some((criterion) => criterion.status === 'unknown') ? 'confirm' : 'resume'
  }
  if (goal.status === 'failed') return 'replace'
  if (goal.status === 'completed' || goal.status === 'cancelled') return 'none'
  return 'resume'
}

export function goalStatusLabel(status: string): string {
  switch (status) {
    case 'active': return '进行中'
    case 'paused': return '已暂停'
    case 'awaiting_review': return '待验收'
    case 'blocked': return '受阻待介入'
    case 'completed': return '已达成'
    case 'cancelled': return '已终止'
    case 'failed': return '执行失败'
    default: return status
  }
}

export function formatActiveDuration(ms: number): string {
  const seconds = Math.max(0, Math.floor(ms / 1000))
  const hours = Math.floor(seconds / 3600)
  const minutes = Math.floor((seconds % 3600) / 60)
  const rest = seconds % 60
  return `${hours ? `${hours}小时` : ''}${minutes ? `${minutes}分` : ''}${rest}秒`
}
