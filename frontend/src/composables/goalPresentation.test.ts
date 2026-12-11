import { describe, expect, it } from 'vitest'
import { formatActiveDuration, goalPrimaryAction, goalStatusLabel } from './goalPresentation'

describe('goal presentation', () => {
  it('offers confirmation only for unknown items awaiting review', () => {
    expect(goalPrimaryAction({ status: 'awaiting_review', criteria: [{ status: 'unknown' }] })).toBe('confirm')
    expect(goalPrimaryAction({ status: 'active', criteria: [{ status: 'unknown' }] })).toBe('pause')
    expect(goalPrimaryAction({ status: 'failed', criteria: [] })).toBe('replace')
    expect(goalPrimaryAction({ status: 'awaiting_review', criteria: [{ status: 'satisfied' }] }, true)).toBe('none')
  })

  it('formats active duration without adding wall clock time', () => {
    expect(formatActiveDuration(3_600_000 + 65_000)).toBe('1小时1分5秒')
    expect(formatActiveDuration(0)).toBe('0秒')
  })

  it('labels goal states consistently', () => {
    expect(goalStatusLabel('awaiting_review')).toBe('待验收')
    expect(goalStatusLabel('blocked')).toBe('受阻待介入')
  })
})
