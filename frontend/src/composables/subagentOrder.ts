import type { SubagentState } from '@/stores/conversation'

type AnchoredSubagent = Pick<SubagentState, 'progressBatchId' | 'progressCallId' | 'batchIndex'>

/** 从持久事件中读取批次输入序号；缺失或非法时保留未知，不按到达顺序伪造。 */
export function subagentBatchIndex(payload: unknown): number | undefined {
  if (!payload || typeof payload !== 'object') return undefined
  const value = (payload as Record<string, unknown>).batchIndex
  return typeof value === 'number' && Number.isSafeInteger(value) && value >= 0 ? value : undefined
}

/**
 * 只在同一父调用锚点内稳定排序，保持不同调用之间的原始位置。
 * 直接按 batchIndex 全局排序会让多个 task_batch 相互穿插，因此按原槽位回填组内结果。
 */
export function orderSubagentsByBatchIndex<T extends AnchoredSubagent>(items: readonly T[]): T[] {
  const result = [...items]
  const groups = new Map<string, { positions: number[]; values: T[] }>()
  for (let index = 0; index < items.length; index++) {
    const item = items[index]
    if (!item.progressBatchId || !item.progressCallId) continue
    const key = `${item.progressBatchId}\u0000${item.progressCallId}`
    const group = groups.get(key) ?? { positions: [], values: [] }
    group.positions.push(index)
    group.values.push(item)
    groups.set(key, group)
  }
  for (const group of groups.values()) {
    if (group.values.length < 2) continue
    const ordered = group.values.map((value, index) => ({ value, index })).sort((left, right) => {
      const leftIndex = left.value.batchIndex
      const rightIndex = right.value.batchIndex
      if (typeof leftIndex === 'number' && typeof rightIndex === 'number') return leftIndex - rightIndex || left.index - right.index
      if (typeof leftIndex === 'number') return -1
      if (typeof rightIndex === 'number') return 1
      return left.index - right.index
    })
    group.positions.forEach((position, index) => { result[position] = ordered[index].value })
  }
  return result
}
