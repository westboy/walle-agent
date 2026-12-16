import { describe, expect, it } from 'vitest'
import { compactTokens, metricNumber } from './observabilityFormat'

describe('会话指标数字格式', () => {
  it('普通数字始终保留一位小数', () => {
    expect(metricNumber(95)).toBe('95.0')
    expect(metricNumber(95.25)).toBe('95.3')
    expect(metricNumber(null)).toBe('未记录')
  })

  it('紧凑 Token 数字始终保留一位小数', () => {
    expect(compactTokens(21_000_000)).toBe('21.0M')
    expect(compactTokens(4_800_000)).toBe('4.8M')
    expect(compactTokens(0)).toBe('0.0')
  })
})
