import { createSSRApp, h } from 'vue'
import { renderToString } from 'vue/server-renderer'
import { describe, expect, it } from 'vitest'
import type { MessageDTO } from '@/api'
import ConversationMinimap from './ConversationMinimap.vue'

function message(id: string, role: string, content: string): MessageDTO {
  return {
    id,
    role,
    runId: role === 'assistant' ? id : '',
    createdAt: '',
    status: 'done',
    parts: [{ seq: 1, type: 'text', content }],
  }
}

const shortMessages = [
  message('u1', 'user', '第一个问题'),
  message('a1', 'assistant', '第一个回答'),
  message('u2', 'user', '第二个问题'),
  message('a2', 'assistant', '第二个回答'),
]

async function render(messages: MessageDTO[] = shortMessages): Promise<string> {
  const root = createSSRApp({
    render: () => h(ConversationMinimap, { messages, conversationId: 'c' }),
  })
  root.component('NPopover', (_, { slots }) => h('div', [slots.trigger?.(), slots.default?.()]))
  return renderToString(root)
}

describe('对话轮次迷你导航', () => {
  it('默认不设置常驻选中项', async () => {
    const html = await render()

    expect(html).not.toContain('aria-current')
    expect(html).not.toContain('is-current')
  })

  it('不同长度的轮次仍使用统一琴键', async () => {
    const html = await render([
      message('u1', 'user', '短'), message('a1', 'assistant', '短'),
      message('u2', 'user', '中'), message('a2', 'assistant', '中'.repeat(100)),
      message('u3', 'user', '长'), message('a3', 'assistant', '长'.repeat(300)),
    ])

    expect(html.match(/minimap-item/g)).toHaveLength(3)
    expect(html).not.toMatch(/key-(short|medium|long)/)
  })
})
