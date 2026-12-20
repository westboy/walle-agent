import { describe, expect, it } from 'vitest'
import { approvalModeDescription, approvalModeLabel, approvalSourceIssues } from './approvalLabels'

describe('审批模式标签', () => {
  it('使用简短名称，详细差异保留在悬停说明中', () => {
    expect(approvalModeLabel('strict')).toBe('需批准')
    expect(approvalModeLabel('balanced')).toBe('需批准')
    expect(approvalModeLabel('auto')).toBe('自动执行')
    expect(approvalModeLabel('unknown')).toBe('审批')
    expect(approvalModeDescription('strict')).toContain('所有非低风险操作')
    expect(approvalModeDescription('balanced')).toContain('中高风险操作')
    expect(approvalModeDescription('auto')).toContain('高风险操作仍需批准')
  })
})

describe('审批来源完整性', () => {
  it('对话、Run 和工具身份都已知时才允许授权', () => {
    expect(approvalSourceIssues({ conversationId: 'c', runId: 'r', toolIdentity: 'builtin:file_write' }))
      .toEqual([])
  })

  it('分别说明缺失字段，空白值也视为缺失', () => {
    expect(approvalSourceIssues({ conversationId: ' ', runId: '', toolIdentity: 'builtin:file_write' }))
      .toEqual(['来源对话 ID 缺失', '来源 Run ID 缺失'])
    expect(approvalSourceIssues({ conversationId: 'c', runId: 'r' })).toEqual(['工具身份缺失'])
    expect(approvalSourceIssues()).toEqual(['来源对话 ID 缺失', '来源 Run ID 缺失', '工具身份缺失'])
  })
})
