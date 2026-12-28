import { describe, expect, it } from 'vitest'
import sidebarSource from './ConversationSidebar.vue?raw'
import loadingDotSource from './LoadingDot.vue?raw'
import loadingRingSource from './LoadingRing.vue?raw'

describe('会话列表展示与运行状态', () => {
  it('项目目录使用独立字体令牌和中等字重，与常规对话标题形成层级', () => {
    const projectMain = sidebarSource.match(/\.project-main\s*\{([\s\S]*?)\}/)?.[1]
    const convSelect = sidebarSource.match(/\.conv-select\s*\{([\s\S]*?)\}/)?.[1]
    expect(projectMain).toContain('font-family: var(--w-font-family-compact);')
    expect(projectMain).toContain('font-weight: var(--w-font-weight-medium);')
    expect(projectMain).toContain('color: var(--w-color-text);')
    expect(projectMain).not.toContain('font-weight: var(--w-font-weight-semibold);')
    expect(sidebarSource.match(/font-family: var\(--w-font-family-compact\);/g)).toHaveLength(1)
    expect(convSelect).toContain('font: inherit;')
    expect(convSelect).not.toContain('font-family: var(--w-font-family-compact);')
  })
  it('为运行中的会话显示渐变动画圆点', () => {
    expect(sidebarSource).toContain('v-if="convStore.isConversationRunning(row.conversation.id)"')
    expect(sidebarSource).toContain('class="conv-running"')
    expect(sidebarSource).toContain('aria-hidden="true"')
    expect(sidebarSource).toContain("label.push('运行中')")
    expect(sidebarSource).toContain("import LoadingDot from './LoadingDot.vue'")
    expect(sidebarSource).toContain('<LoadingDot />')
    expect(sidebarSource).toContain('width: 12px;')
    expect(sidebarSource).toContain('height: 12px;')
  })

  it('对话圆点使用主题渐变并支持减少动态效果', () => {
    expect(loadingDotSource).toContain('width: 8px;')
    expect(loadingDotSource).toContain('height: 8px;')
    expect(loadingDotSource).toContain('border-radius: 50%;')
    expect(loadingDotSource).toContain('linear-gradient(135deg, var(--w-color-primary-hover), var(--w-color-primary) 48%, var(--w-color-info))')
    expect(loadingDotSource).toContain('@media (prefers-reduced-motion: no-preference)')
    expect(loadingDotSource).toContain('animation: loading-dot-pulse 1.2s ease-in-out infinite;')
    expect(loadingDotSource).toContain('@keyframes loading-dot-pulse')
  })

  it('项目折叠时靠右显示运行圆环，展开后隐藏', () => {
    expect(sidebarSource).toContain('v-if="convStore.isProjectRunning(row.project.id) && !projectStore.expanded.has(row.project.id)"')
    expect(sidebarSource).toContain('class="project-running"')
    expect(sidebarSource).toContain('title="有对话运行中"')
    expect(sidebarSource).toContain('projectLabel(row.project)')
    expect(sidebarSource).toContain("label.push('有对话运行中')")
    const projectMain = sidebarSource.match(/class="project-main"[\s\S]*?<\/button>/)?.[0]
    expect(projectMain).toBeDefined()
    expect(projectMain).not.toContain('project-running')
    expect(sidebarSource.indexOf('class="project-running"')).toBeGreaterThan(sidebarSource.indexOf('class="project-action"'))
    expect(sidebarSource.match(/<LoadingRing \/>/g)).toHaveLength(1)
    expect(loadingRingSource).toContain('animation: loading-ring-turn 0.9s linear infinite;')
    expect(loadingRingSource).toContain('@media (prefers-reduced-motion: reduce)')
    expect(loadingRingSource).toContain('animation: none;')
  })

  it('已完成且未确认的会话显示绿色对勾，点击会话只清除提示', () => {
    expect(sidebarSource).toContain('hasUnacknowledgedCompletion(row.conversation)')
    expect(sidebarSource).toContain('name="check-circle"')
    expect(sidebarSource).toContain('class="conv-complete"')
    expect(sidebarSource).toContain('color: var(--w-color-success)')
    expect(sidebarSource).toContain('await convStore.selectConversation(id)')
    expect(sidebarSource).not.toContain('convStore.acknowledgeCompletion(id)')
    expect(sidebarSource).toContain('conversationCompletionBadge(conversation, taskStore.lists[conversation.id])')
    expect(sidebarSource).toContain("label.push('任务已完成')")
  })

  it('「对话」分区加号固定新建独立对话，全局新建跟随当前项目', () => {
    expect(sidebarSource).toContain('@click="group.key === \'projects\' ? onAddProject() : onNewDialogue()"')
    expect(sidebarSource).toContain('convStore.createDialogueConversation(configStore.defaultModelRef)')
    expect(sidebarSource).toContain('const conversation = await convStore.createConversation(configStore.defaultModelRef)')
    expect(sidebarSource).toContain('revealConversationSection(conversation.projectId)')
    expect(sidebarSource).toContain('convStore.createProjectConversation(project.id, configStore.defaultModelRef)')
  })

  it('每个分组使用固定条数与加载更多入口', () => {
    expect(sidebarSource).toContain('sidebarConversationItems(items, activeId.value, items.length)')
    expect(sidebarSource).toContain("kind: 'load-more-conversations'")
    expect(sidebarSource).toContain('@click="onLoadMoreConversations(row.groupKey)"')
    expect(sidebarSource).toContain('没有更多了')
    expect(sidebarSource).not.toContain('ChatService.ListConversations')
  })

  it('「对话」分区标题吸顶，滚动长列表时保持可见', () => {
    expect(sidebarSource).toContain(':class="`sidebar-group--${group.key}`"')
    const stickyHeading = sidebarSource.match(/\.sidebar-group--dialogues > \.section-heading\s*\{([\s\S]*?)\}/)?.[1]
    expect(stickyHeading).toBeDefined()
    expect(stickyHeading).toContain('position: sticky;')
    expect(stickyHeading).toContain('top: 0;')
    expect(stickyHeading).toContain('z-index: 2;')
    expect(stickyHeading).toContain('background: var(--w-shell-bg);')
  })
})
