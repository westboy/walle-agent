import { describe, expect, it } from 'vitest'
import sidebarSource from './ConversationSidebar.vue?raw'

describe('会话列表运行状态', () => {
  it('为运行中的会话显示低干扰状态点', () => {
    expect(sidebarSource).toContain('v-if="convStore.isConversationRunning(row.conversation.id)"')
    expect(sidebarSource).toContain('class="conv-running"')
    expect(sidebarSource).toContain('aria-hidden="true"')
    expect(sidebarSource).toContain("label.push('运行中')")
  })

  it('状态点保持静态以避免列表滚动重绘', () => {
    expect(sidebarSource).toContain('background: var(--w-color-primary);')
    expect(sidebarSource).not.toContain('@keyframes conv-running-pulse')
    expect(sidebarSource).not.toContain('animation-name: conv-running-pulse')
    expect(sidebarSource).not.toContain('box-shadow: 0 0 0 2px color-mix')
  })
})
