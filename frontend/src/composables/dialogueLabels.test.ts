import { describe, expect, it } from 'vitest'
import type { MessageDTO } from '@/api'
import { dialogueDisplayTitle, messageDisplayText } from './dialogueLabels'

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

 it('只把服务端标记的目标系统轮次渲染为进度摘要', () => {
  const message = { parts: [{ type: 'text', content: '内部执行指令' }], goalTurn: 2, goalSystemTurn: true } as MessageDTO
  expect(messageDisplayText(message)).toBe('目标进度 · 第 2 轮')
  expect(messageDisplayText({ ...message, goalSystemTurn: false })).toBe('内部执行指令')
})
