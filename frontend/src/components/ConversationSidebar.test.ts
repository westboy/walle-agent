import { describe, expect, it } from 'vitest'
import sidebarSource from './ConversationSidebar.vue?raw'

describe('会话列表运行状态', () => {
  it('为运行中的会话显示低干扰状态点', () => {
    expect(sidebarSource).toContain('v-if="convStore.isConversationRunning(row.conversation.id)"')
    expect(sidebarSource).toContain('class="conv-running"')
    expect(sidebarSource).toContain('aria-hidden="true"')
    expect(sidebarSource).toContain("label.push('运行中')")
  })

  it('状态点仅短暂脉冲且尊重减少动态效果', () => {
    expect(sidebarSource).toContain('@keyframes conv-running-pulse')
    expect(sidebarSource).toContain('animation-iteration-count: 3')
    expect(sidebarSource).toContain('@media (prefers-reduced-motion: no-preference)')
  })
})
