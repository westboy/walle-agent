import { describe, expect, it } from 'vitest'
import type { PresetDTO } from '@/api'
import { presetEntryDisabledReason, presetSwitchDisabledReason } from './usePresetAvailability'

const standard: PresetDTO = {
  id: 'standard', name: '标准', description: '', icon: 'chat', capabilities: [],
  permissionMode: 'balanced', entries: ['plan', 'goal', 'compare'], builtin: true, selectable: true, order: 10,
}
const chat: PresetDTO = {
  ...standard, id: 'chat', name: '纯对话', entries: ['compare'], order: 15,
}

describe('能力预设可用性', () => {
  it('执行中、有计划和目标时给出不可切换原因', () => {
    expect(presetSwitchDisabledReason(standard, { activeId: 'other', sending: true })).toContain('执行结束')
    expect(presetSwitchDisabledReason(standard, { activeId: 'other', hasActivePlan: true })).toContain('计划')
    expect(presetSwitchDisabledReason(standard, { activeId: 'other', hasActiveGoal: true })).toContain('目标')
    expect(presetSwitchDisabledReason(standard, { activeId: 'other' })).toBe('')
  })

  it('纯对话禁用计划和目标但保留多模型对比', () => {
    expect(presetEntryDisabledReason(chat, 'plan')).toContain('纯对话')
    expect(presetEntryDisabledReason(chat, 'goal')).toContain('纯对话')
    expect(presetEntryDisabledReason(chat, 'compare')).toBe('')
    expect(presetEntryDisabledReason(standard, 'plan')).toBe('')
  })

  it('旧版空 entries 保持全部允许', () => {
    expect(presetEntryDisabledReason({ ...standard, entries: [] }, 'goal')).toBe('')
  })
})
