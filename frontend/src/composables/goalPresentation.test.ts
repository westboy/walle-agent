import { describe, expect, it } from 'vitest'
import { formatActiveDuration, goalPrimaryAction, goalStatusLabel } from './goalPresentation'

describe('goal presentation', () => {
  it('使用服务端允许的动作，验收通过后优先确认达成', () => {
    expect(goalPrimaryAction({status:'awaiting_review', allowedActions:['confirm','resume']})).toBe('confirm')
    expect(goalPrimaryAction({status:'awaiting_review', allowedActions:['review','resume']})).toBe('review')
    expect(goalPrimaryAction({status:'blocked', allowedActions:['clarify']})).toBe('clarify')
    expect(goalPrimaryAction({status:'blocked', allowedActions:['confirm_criteria']})).toBe('confirm_criteria')
    expect(goalPrimaryAction({status:'active', allowedActions:['pause']})).toBe('pause')
    expect(goalPrimaryAction({status:'paused', allowedActions:['resume']})).toBe('resume')
    expect(goalPrimaryAction({status:'awaiting_review', allowedActions:['confirm']},true)).toBe('none')
    expect(goalPrimaryAction({status:'blocked', allowedActions:[]})).toBe('none')
  })

  it('formats active duration without adding wall clock time', () => {
    expect(formatActiveDuration(3_600_000 + 65_000)).toBe('1小时1分5秒')
    expect(formatActiveDuration(0)).toBe('0秒')
  })

  it('labels goal states consistently', () => {
    expect(goalStatusLabel('awaiting_review')).toBe('待验收')
    expect(goalStatusLabel('blocked')).toBe('需要你处理')
    expect(goalStatusLabel('unexpected_state')).toBe('状态未知')
  })
})
