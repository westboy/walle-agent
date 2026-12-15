import type { ProgressCallDTO, ProgressPartDTO } from '@/api'

export interface ProgressCallRow {
  key: string
  batchId: string
  revision: number
  call: ProgressCallDTO
}

export function uniqueProgressCalls(batches: ProgressPartDTO[]): ProgressCallRow[] {
  const seen = new Set<string>()
  return batches.flatMap((batch) => [...batch.calls]
    .sort((a, b) => a.ordinal - b.ordinal)
    .filter((call) => {
      if (seen.has(call.id)) return false
      seen.add(call.id)
      return true
    })
    .map((call) => ({ key: `${batch.id}:${call.id}`, batchId: batch.id, revision: batch.revision, call })),
  )
}

export function countUniqueProgressCalls(batches: ProgressPartDTO[]): number {
  return uniqueProgressCalls(batches).length
}

// 布局保留所有请求，只有守卫确认已启动的调用计入执行次数。
export function progressExecutionSummary(rows: ProgressCallRow[], includeSkipped = true): string {
  const started = rows.filter(({ call }) => call.started).length
  const skipped = includeSkipped ? rows.filter(({ call }) => call.status === 'not_executed').length : 0
  const parts: string[] = []
  if (started) parts.push(`执行工具 ${started} 次`)
  if (skipped) parts.push(`${skipped} 项未执行`)
  return parts.join(' · ') || '工具批次'
}
