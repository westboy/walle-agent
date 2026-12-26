import type { ProgressCallDTO, ProgressPartDTO } from '@/api'
import { hasToolDisplayName, toolDisplayName } from './toolPresentation'

export interface ProgressCallRow {
  key: string
  batchId: string
  revision: number
  call: ProgressCallDTO
}

// 相邻同名调用归并后的一行计数；key 取首条调用的稳定标识，追加调用不会改变组身份。
export interface ProgressCallRun {
  key: string
  tool: string
  rows: ProgressCallRow[]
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

export function successfulFileWriteCallSignature(batches: ProgressPartDTO[]): string {
  return uniqueProgressCalls(batches)
    .filter(({ call }) => call.status === 'succeeded' && (call.tool === 'file_write' || call.tool === 'document_render'))
    .map(({ batchId, call }) => `${batchId}:${call.id}`)
    .join('|')
}

export function countUniqueProgressCalls(batches: ProgressPartDTO[]): number {
  return uniqueProgressCalls(batches).length
}

// 相邻同名调用归并成一行计数：只合并连续的同工具调用，其余调用保持原顺序与位置。
export function groupProgressCallRuns(rows: ProgressCallRow[]): ProgressCallRun[] {
  const runs: ProgressCallRun[] = []
  for (const row of rows) {
    const previous = runs.at(-1)
    if (previous && previous.tool === row.call.tool) {
      previous.rows.push(row)
      continue
    }
    runs.push({ key: `run:${row.key}`, tool: row.call.tool, rows: [row] })
  }
  return runs
}

export function progressExecutionIssues(rows: ProgressCallRow[], needsReview = false): string[] {
  const waitingApproval = rows.filter(({ call }) => call.status === 'waiting_approval').length
  const failed = rows.filter(({ call }) => call.status === 'failed').length
  const unknownRows = rows.filter(({ call }) => call.status === 'unknown')
  const review = needsReview ? unknownRows.filter(({ call }) => call.reviewable === true).length : 0
  const unresolved = unknownRows.filter(({ call }) => !needsReview || call.reviewable !== true)
  const timeouts = unresolved.filter(({ call }) => call.tool === 'shell_exec').length
  const other = unresolved.length - timeouts
  return [
    waitingApproval ? `${waitingApproval} 项等待审批` : '',
    failed ? `${failed} 项失败` : '',
    timeouts ? `${timeouts} 项命令超时` : '',
    other ? `${other} 项结果未完成` : '',
    review ? `${review} 项待核验` : '',
  ].filter(Boolean)
}

// 布局保留所有请求，只有守卫确认已启动的调用计入执行次数。
export function progressExecutionSummary(rows: ProgressCallRow[], includeSkipped = true, includeIssues = true, needsReview = false): string {
  const startedRows = rows.filter(({ call }) => call.started)
  const started = startedRows.length
  const skipped = includeSkipped ? rows.filter(({ call }) => call.status === 'not_executed').length : 0
  const tools = new Set(startedRows.map(({ call }) => call.tool))
  const parts: string[] = []
  if (started) {
    const tool = tools.size === 1 ? startedRows[0].call.tool : ''
    parts.push(tool && hasToolDisplayName(tool) ? `${toolDisplayName(tool)} · ${started} 次调用` : `执行过程（${started} 次调用）`)
  }
  if (skipped) parts.push(`${skipped} 项未执行`)
  if (!parts.length) parts.push('执行过程')
  if (includeIssues) parts.push(...progressExecutionIssues(rows, needsReview))
  return parts.join(' · ')
}
