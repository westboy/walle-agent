import { describe, expect, it } from 'vitest'
import { dialogueDisplayTitle } from './dialogueLabels'

describe('dialogue display titles', () => {
  it('uses the new product term for empty and legacy default titles', () => {
    expect(dialogueDisplayTitle()).toBe('新对话')
    expect(dialogueDisplayTitle('新会话')).toBe('新对话')
  })

  it('preserves user-authored titles', () => {
    expect(dialogueDisplayTitle('  修复构建问题  ')).toBe('修复构建问题')
    expect(dialogueDisplayTitle('会话记录')).toBe('会话记录')
  })
})
