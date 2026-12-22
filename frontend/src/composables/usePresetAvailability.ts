import type { PresetDTO } from '@/api'

export type PresetEntry = 'plan' | 'goal' | 'compare'

export interface PresetAvailabilityContext {
  activeId: string
  sending?: boolean
  goalStarting?: boolean
  hasActivePlan?: boolean
  hasActiveGoal?: boolean
}

/* 能力预设可用性：前端提示与服务层守卫保持同一组原因。 */
export function presetSwitchDisabledReason(
  preset: PresetDTO,
  context: PresetAvailabilityContext,
): string {
  if (!context.activeId) return '请先打开对话'
  if (preset.id === context.activeId) return '本对话使用中'
  if (context.sending || context.goalStarting) return '本轮执行结束后再切换能力预设'
  if (context.hasActivePlan) return '请先完成或取消当前计划'
  if (context.hasActiveGoal) return '请先完成或终止当前目标'
  return ''
}

export function presetAllowsEntry(preset: PresetDTO | undefined, entry: PresetEntry): boolean {
  if (!preset || !preset.entries?.length) return true
  return preset.entries.includes(entry)
}

export function presetEntryDisabledReason(
  preset: PresetDTO | undefined,
  entry: PresetEntry,
): string {
  if (presetAllowsEntry(preset, entry)) return ''
  if (preset?.id === 'chat') {
    return entry === 'plan' || entry === 'goal'
      ? '纯对话预设不允许发起该任务入口'
      : ''
  }
  const label = entry === 'plan' ? '制定计划' : entry === 'goal' ? '设定目标' : '多模型对比'
  return `当前能力预设不允许${label}`
}
