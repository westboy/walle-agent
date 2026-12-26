import { describe, expect, it } from 'vitest'
import type { ProgressCallDTO, ProgressPartDTO } from '@/api'
import { groupProgressCallRuns, progressExecutionIssues, progressExecutionSummary, successfulFileWriteCallSignature, uniqueProgressCalls } from './progressTools'
import { toolDisplayName } from './toolPresentation'

function call(id: string, tool: string, status: string, started: boolean, extra: Partial<ProgressCallDTO> = {}): ProgressCallDTO {
  return { id, tool, ordinal: Number(id), revision: 1, label: tool, status, started, reason: '', ...extra }
}

function rows(calls: ProgressCallDTO[]): ProgressPartDTO {
  return { id: 'batch', revision: 1, calls } as ProgressPartDTO
}

describe('工具执行摘要', () => {
  it('未知请求保留展示位置，不计入实际执行次数，重复快照不增加计数', () => {
    const calls = ['1', '2', '3', '4'].map(id => call(id, 'file_read', 'succeeded', true))
    calls.push(call('5', 'unknown_tool', 'not_executed', false))
    const part = rows(calls)
    const result = uniqueProgressCalls([part, part])
    expect(result).toHaveLength(5)
    expect(progressExecutionSummary(result)).toBe('读取文件 · 4 次调用 · 1 项未执行')
    expect(toolDisplayName(result[4].call.tool)).toBe('未知工具')
  })

  it('未启动的请求和真实执行失败区分统计', () => {
    const calls = [call('1', 'unknown_tool', 'not_executed', false), call('2', 'file_write', 'waiting_approval', false)]
    const result = uniqueProgressCalls([rows(calls)])
    expect(progressExecutionSummary(result)).toBe('1 项未执行 · 1 项等待审批')
    result[1].call = call('2', 'file_write', 'failed', true)
    expect(progressExecutionSummary(result)).toBe('修改文件 · 1 次调用 · 1 项未执行 · 1 项失败')
  })

  it('有可靠中文名的单一工具显示名称，未收录工具回退执行过程而不裸显英文 key', () => {
    expect(progressExecutionSummary(uniqueProgressCalls([rows([
      call('1', 'document_render', 'succeeded', true),
    ])]))).toBe('生成文档 · 1 次调用')
    const summary = progressExecutionSummary(uniqueProgressCalls([rows([
      call('1', 'my_plugin_tool', 'succeeded', true),
    ])]))
    expect(summary).toBe('执行过程（1 次调用）')
    expect(summary).not.toContain('my_plugin_tool')
  })

  it('折叠摘要优先露出等待审批数量，混合已执行或失败时也不遗漏', () => {
    const waitingOnly = uniqueProgressCalls([rows([
      call('1', 'file_write', 'waiting_approval', false),
      call('2', 'shell_exec', 'waiting_approval', false),
    ])])
    expect(progressExecutionSummary(waitingOnly)).toContain('2 项等待审批')
    expect(progressExecutionSummary(waitingOnly)).not.toBe('执行过程')

    const mixed = uniqueProgressCalls([rows([
      call('1', 'file_read', 'succeeded', true),
      call('2', 'file_write', 'waiting_approval', false),
      call('3', 'grep', 'failed', true),
    ])])
    expect(progressExecutionSummary(mixed)).toBe('执行过程（2 次调用） · 1 项等待审批 · 1 项失败')
    expect(progressExecutionIssues(mixed)).toEqual(['1 项等待审批', '1 项失败'])
  })

  it('异构批次使用执行过程，并保留失败与结果未知计数', () => {
    const result = uniqueProgressCalls([rows([
      call('1', 'dir_list', 'succeeded', true),
      call('2', 'file_read', 'failed', true),
      call('3', 'shell_exec', 'unknown', true),
    ])])
    expect(progressExecutionSummary(result)).toBe('执行过程（3 次调用） · 1 项失败 · 1 项命令超时')
  })

  it('可核验的未知操作单列为待核验，不重复计入结果未知', () => {
    const result = uniqueProgressCalls([rows([
      call('1', 'file_write', 'unknown', true, { reviewable: true }),
      call('2', 'shell_exec', 'unknown', true),
    ])])
    expect(progressExecutionSummary(result, true, true, true)).toBe('执行过程（2 次调用） · 1 项命令超时 · 1 项待核验')
  })
})

describe('同类调用归并', () => {
  it('相邻同名调用归并成计数行，不同工具保持原顺序', () => {
    const result = uniqueProgressCalls([rows([
      call('1', 'file_read', 'succeeded', true),
      call('2', 'file_read', 'succeeded', true),
      call('3', 'grep', 'succeeded', true),
      call('4', 'file_read', 'succeeded', true),
    ])])
    const runs = groupProgressCallRuns(result)
    expect(runs.map((run) => `${run.tool} ×${run.rows.length}`))
      .toEqual(['file_read ×2', 'grep ×1', 'file_read ×1'])
    expect(runs[0].key).toBe(`run:${result[0].key}`)
    expect(runs[0].rows.map((row) => row.call.id)).toEqual(['1', '2'])
  })

  it('追加同名调用沿用首条调用的组身份', () => {
    const first = groupProgressCallRuns(uniqueProgressCalls([rows([call('1', 'file_read', 'succeeded', true)])]))
    const second = groupProgressCallRuns(uniqueProgressCalls([rows([
      call('1', 'file_read', 'succeeded', true),
      call('2', 'file_read', 'succeeded', true),
    ])]))
    expect(second).toHaveLength(1)
    expect(second[0].key).toBe(first[0].key)
    expect(second[0].rows).toHaveLength(2)
  })
})

describe('文件变更回查签名', () => {
  it('只包含已成功的文件写入调用，供丢失事件后的输出回查', () => {
    const part = rows([
      call('1', 'file_write', 'succeeded', true),
      call('2', 'file_write', 'failed', true),
      call('3', 'document_render', 'succeeded', true),
      call('4', 'shell_exec', 'succeeded', true),
    ])
    expect(successfulFileWriteCallSignature([part, part])).toBe('batch:1|batch:3')
  })
})
