import { createSSRApp, h } from 'vue'
import { renderToString } from 'vue/server-renderer'
import { describe, expect, it, vi } from 'vitest'
import type { MessageDTO } from '@/api'
import UserMessage from './UserMessage.vue'

vi.mock('@/api', () => ({}))
vi.mock('./AttachmentCard.vue', () => ({ default: () => h('div') }))
const toast = vi.hoisted(() => ({ success: vi.fn(), error: vi.fn() }))
vi.mock('naive-ui', () => ({ useMessage: () => toast }))

function message(content: string): MessageDTO {
  return {
    id: 'u', role: 'user', runId: '', createdAt: '2026-12-16T14:53:00+08:00', status: 'done',
    parts: [{ seq: 1, type: 'text', content }],
  }
}

async function render(content: string, controls: { copy?: () => void } = {}): Promise<string> {
  const app = createSSRApp({
    render: () => h(UserMessage, { message: message(content), conversationId: 'c' }),
  })
  app.component('NButton', (_, { attrs, slots }) => {
    if (attrs.title === '复制消息') controls.copy = attrs.onClick as () => void
    return h('button', { title: attrs.title, 'aria-label': attrs['aria-label'] }, slots.icon?.())
  })
  return renderToString(app)
}

describe('用户长消息', () => {
  it('默认折叠并显示统计与展开收起入口，完整原文仍保留在文档中', async () => {
    const content = Array.from({ length: 12 }, (_, index) => `第 ${index + 1} 行`).join('\n')
    const html = await render(content)

    expect(html).toContain('<details class="user-long-text"')
    expect(html).toContain('12 行 · 74 个字符')
    expect(html).toContain('显示更多')
    expect(html).toContain('收起')
    expect(html).toContain('第 12 行')
  })

  it('短消息保持普通气泡输出', async () => {
    const html = await render('普通短消息')

    expect(html).not.toContain('<details')
    expect(html).toContain('普通短消息')
  })
})

describe('用户消息元信息', () => {
  it('显示发送日期时间和复制入口', async () => {
    const html = await render('一条消息')

    expect(html).toContain('datetime="2026-12-16T14:53:00+08:00"')
    expect(html).toContain('2026/12/16')
    expect(html).toContain('14:53')
    expect(html).toContain('title="复制消息"')
    expect(html).toContain('aria-label="复制消息"')
  })

  it('长文本复制完整原文并显示成功反馈', async () => {
    const content = Array.from({ length: 12 }, (_, index) => `第 ${index + 1} 行`).join('\n')
    const controls: { copy?: () => void } = {}
    const writeText = vi.fn().mockResolvedValue(undefined)
    vi.stubGlobal('navigator', { clipboard: { writeText } })
    try {
      await render(content, controls)
      expect(controls.copy).toBeTypeOf('function')
      await controls.copy!()
      expect(writeText).toHaveBeenCalledWith(content)
      expect(toast.success).toHaveBeenCalledWith('已复制消息')
    } finally {
      vi.unstubAllGlobals()
    }
  })
})
