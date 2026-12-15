import { describe, expect, it } from 'vitest'
import type { ProgressCallDTO, ProgressPartDTO } from '@/api'
import { progressExecutionSummary, uniqueProgressCalls } from './progressTools'
import { toolDisplayName } from './toolPresentation'

function call(id: string, tool: string, status: string, started: boolean): ProgressCallDTO {
  return { id, tool, ordinal: Number(id), revision: 1, label: tool, status, started, reason: '' }
}

describe('工具执行摘要', () => {
  it('未知请求保留展示位置，不计入实际执行次数，重复快照不增加计数', () => {
    const calls = ['1', '2', '3', '4'].map(id => call(id, 'file_read', 'succeeded', true))
    calls.push(call('5', 'unknown_tool', 'not_executed', false))
    const part = { id: 'batch', revision: 1, calls } as ProgressPartDTO
    const rows = uniqueProgressCalls([part, part])
    expect(rows).toHaveLength(5)
    expect(progressExecutionSummary(rows)).toBe('执行工具 4 次 · 1 项未执行')
    expect(toolDisplayName(rows[4].call.tool)).toBe('未知工具')
  })

  it('未启动的请求和真实执行失败区分统计', () => {
    const calls = [call('1', 'unknown_tool', 'not_executed', false), call('2', 'file_write', 'waiting_approval', false)]
    const rows = uniqueProgressCalls([{ id: 'batch', revision: 1, calls } as ProgressPartDTO])
    expect(progressExecutionSummary(rows)).toBe('1 项未执行')
    rows[1].call = call('2', 'file_write', 'failed', true)
    expect(progressExecutionSummary(rows)).toBe('执行工具 1 次 · 1 项未执行')
  })
})
