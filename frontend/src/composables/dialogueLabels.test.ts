import { describe, expect, it } from 'vitest'
import type { MessageDTO } from '@/api'
import { dialogueDisplayTitle, messageDisplayText, messagePreviewText } from './dialogueLabels'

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

describe('message previews', () => {
  it('预览只读取有限前缀，不拼接百万字历史正文', () => {
    const parts = [
      { seq: 1, type: 'text', content: '历'.repeat(1_000_000) },
      {
        seq: 2,
        type: 'text',
        get content(): string { throw new Error('预览不应继续读取后续正文') },
      },
    ]
    const message = { parts } as MessageDTO

    expect(messagePreviewText(message, ' ', 120)).toBe('历'.repeat(120))
  })

  it('保留计划、目标轮次与附件预览语义', () => {
    expect(messagePreviewText({ planGenerationId: 'plan' } as MessageDTO, ' ', 120)).toBe('实施计划')
    expect(messagePreviewText({ goalSystemTurn: true, goalTurn: 3 } as MessageDTO, ' ', 120)).toBe('目标进度 · 第 3 轮')
    expect(messagePreviewText({
      parts: [],
      attachments: [{ id: '1', name: 'a.txt', width: 0, height: 0, size: 1, mimeType: 'text/plain' }],
    } as unknown as MessageDTO, ' ', 120)).toBe('a.txt')
  })
})
