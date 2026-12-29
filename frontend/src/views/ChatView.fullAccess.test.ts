import { describe, expect, it } from 'vitest'
import chatViewSource from './ChatView.vue?raw'

describe('完全访问页头状态', () => {
  it('只显示模式名称和撤回入口，授权说明保留在悬停提示中', () => {
    expect(chatViewSource).toContain('<span role="status">完全访问</span>')
    expect(chatViewSource).toContain('title="当前会话已授权完全访问，可随时撤回"')
    expect(chatViewSource).toContain('aria-label="撤回当前会话的完全访问权限"')
    expect(chatViewSource).not.toContain('完全访问 · 已授权')
    expect(chatViewSource).not.toContain('full-access-label-short')
  })
})
