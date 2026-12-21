import { describe, expect, it } from 'vitest'
import sidebarSource from './ConversationSidebar.vue?raw'
import loadingRingSource from './LoadingRing.vue?raw'

describe('会话列表运行状态', () => {
  it('为运行中的会话显示轻量加载圆环', () => {
    expect(sidebarSource).toContain('v-if="convStore.isConversationRunning(row.conversation.id)"')
    expect(sidebarSource).toContain('class="conv-running"')
    expect(sidebarSource).toContain('aria-hidden="true"')
    expect(sidebarSource).toContain("label.push('运行中')")
    expect(sidebarSource).toContain("import LoadingRing from './LoadingRing.vue'")
    expect(sidebarSource.match(/<LoadingRing \/>/g)).toHaveLength(2)
  })

  it('加载标识复用全局圆环并支持减少动态效果', () => {
    expect(sidebarSource).toContain('display: inline-flex;')
    expect(sidebarSource).toContain('width: 12px;')
    expect(sidebarSource).toContain('height: 12px;')
    expect(sidebarSource).toContain('color: var(--w-color-primary);')
    expect(loadingRingSource).toContain('animation: loading-ring-turn 0.9s linear infinite;')
    expect(loadingRingSource).toContain('@media (prefers-reduced-motion: reduce)')
    expect(loadingRingSource).toContain('animation: none;')
  })

  it('项目行聚合其下会话的运行状态', () => {
    expect(sidebarSource).toContain('v-if="convStore.isProjectRunning(row.project.id)"')
    expect(sidebarSource).toContain('class="project-running"')
    expect(sidebarSource).toContain('title="有对话运行中"')
    expect(sidebarSource).toContain('projectLabel(row.project)')
    expect(sidebarSource).toContain("label.push('有对话运行中')")
    expect(sidebarSource).toContain('.conv-running, .project-running')
  })

  it('每个分组使用固定条数与加载更多入口', () => {
    expect(sidebarSource).toContain('sidebarConversationItems(items, activeId.value, items.length)')
    expect(sidebarSource).toContain("kind: 'load-more-conversations'")
    expect(sidebarSource).toContain('@click="onLoadMoreConversations(row.groupKey)"')
    expect(sidebarSource).toContain('没有更多了')
    expect(sidebarSource).not.toContain('ChatService.ListConversations')
  })
})
