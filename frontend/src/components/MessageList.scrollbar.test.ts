import { describe, expect, it } from 'vitest'
import messageListSource from './MessageList.vue?raw'

describe('消息流滚动条显示契约', () => {
  it('内容超出时默认显示细滑块，交互时增强而不改变滚动容器', () => {
    const rule = messageListSource.match(/\.message-list \{([\s\S]*?)\n\}/)?.[1] ?? ''
    expect(rule).toContain('--message-scroll-thumb: var(--w-scrollbar-thumb);')
    expect(rule).toContain('overflow-y: auto;')
    expect(rule).toContain('scrollbar-gutter: stable;')
    expect(messageListSource).toContain('.message-list:is(:hover, :focus-within, :active) { --message-scroll-thumb: var(--w-scrollbar-thumb-hover); }')
    expect(messageListSource).toContain('.message-list:active::-webkit-scrollbar-thumb { background: var(--w-scrollbar-thumb-hover); }')
    expect(messageListSource).not.toContain('--message-scroll-thumb: transparent;')
  })
})
