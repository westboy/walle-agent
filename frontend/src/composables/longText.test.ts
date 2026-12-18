import { describe, expect, it } from 'vitest'
import { LONG_TEXT_CHAR_LIMIT, LONG_TEXT_LINE_LIMIT, longTextPreview } from './longText'

describe('长文本预览', () => {
  it('短文本原样返回，不提供展开入口', () => {
    const result = longTextPreview('读取 README.md 前 20 行')
    expect(result.truncated).toBe(false)
    expect(result.preview).toBe('读取 README.md 前 20 行')
    expect(result.lines).toBe(1)
  })

  it('超过行数阈值时只保留前 12 行预览', () => {
    const text = Array.from({ length: 30 }, (_, index) => `line ${index + 1}`).join('\n')
    const result = longTextPreview(text)
    expect(result.truncated).toBe(true)
    expect(result.lines).toBe(30)
    expect(result.preview.split('\n')).toHaveLength(LONG_TEXT_LINE_LIMIT)
    expect(text.startsWith(result.preview)).toBe(true)
  })

  it('单行超长文本按字符截断', () => {
    const text = 'x'.repeat(LONG_TEXT_CHAR_LIMIT + 50)
    const result = longTextPreview(text)
    expect(result.truncated).toBe(true)
    expect(result.preview.length).toBe(LONG_TEXT_CHAR_LIMIT)
    expect(text.startsWith(result.preview)).toBe(true)
  })

  it('未达阈值时不截断', () => {
    const text = Array.from({ length: LONG_TEXT_LINE_LIMIT - 1 }, (_, index) => `line ${index + 1}`).join('\n')
    expect(longTextPreview(text).truncated).toBe(false)
  })
})
