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
