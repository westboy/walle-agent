import { describe, expect, it } from 'vitest'
import chatViewSource from './ChatView.vue?raw'

describe('会话历史加载态', () => {
  it('历史消息未返回时显示加载态而不是欢迎空态', () => {
    expect(chatViewSource).toContain('v-if="historyLoading"')
    expect(chatViewSource.indexOf('v-if="historyLoading"')).toBeLessThan(chatViewSource.indexOf('v-else-if="isEmpty"'))
    expect(chatViewSource).toContain('正在加载对话…')
    expect(chatViewSource).toContain('convStore.messagesLoading[id]')
  })
})
