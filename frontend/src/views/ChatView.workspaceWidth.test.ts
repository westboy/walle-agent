import { describe, expect, it } from 'vitest'
import chatViewSource from './ChatView.vue?raw'
import chatHeaderSource from '@/components/ChatHeader.vue?raw'
import workspacePanelSource from '@/components/WorkspacePanel.vue?raw'

describe('右侧工作区分栏交互契约', () => {
  it('分隔条提供可见提示、键盘边界和双击恢复自动宽度', () => {
    expect(chatViewSource).toContain('title="拖动调整工作区宽度，双击恢复自动宽度"')
    expect(chatViewSource).toContain('@keydown.home.prevent="setWorkspaceWidth(MIN_WORKSPACE_WIDTH)"')
    expect(chatViewSource).toContain('@keydown.end.prevent="setWorkspaceWidth(maxWorkspaceWidth)"')
    expect(chatViewSource).toContain('@dblclick="resetWorkspaceWidth"')
    expect(chatViewSource).toContain(':aria-valuetext="`工作区宽度 ${workspaceWidth} 像素`"')
  })

  it('宽度计算复用自动默认值与当前窗口上限', () => {
    expect(chatViewSource).toContain('resolveWorkspaceWidth(workspaceStore.width, chatViewWidth.value)')
    expect(chatViewSource).toContain('workspaceWidthLimit(chatViewWidth.value)')
    expect(chatViewSource).toContain('workspaceStore.resetWidth()')
  })

  it('工作区最大化状态传递到浏览器面板以触发原生几何同步', () => {
    expect(workspacePanelSource).toContain(':maximized="workspaceStore.state.maximized"')
  })

  it('分隔条使用零宽轨道，透明热区覆盖边界并与页头对齐', () => {
    expect(chatViewSource).toContain("'--workspace-resizer-width': `${WORKSPACE_RESIZER_TRACK_WIDTH}px`")
    expect(chatViewSource).toContain("'--workspace-resizer-hit-width': `${workspaceResizerWidth}px`")
    expect(chatViewSource).toContain('.chat-main.has-workspace:not(.is-narrow):not(.is-maximized)')
    expect(chatViewSource).toContain('grid-template-columns: minmax(0, 1fr) var(--workspace-resizer-width) var(--workspace-width);')
    expect(chatViewSource).toContain('.workspace-resizer::after')
    expect(chatViewSource).toContain('background: var(--w-divider-handle);')
    expect(chatViewSource).toContain('.workspace-resizer:hover::after, .workspace-resizer:active::after, .workspace-resizer:focus-visible::after { background: var(--w-color-primary); }')
    expect(chatHeaderSource).toContain('grid-template-columns: minmax(0, 1fr) var(--workspace-resizer-width) var(--workspace-width);')
    expect(chatHeaderSource).toContain('transform: translateX(-50%);')
    expect(chatViewSource).toContain('transform: translateX(-50%);')

    const resizerRule = chatViewSource.match(/\.workspace-resizer \{([\s\S]*?)\n\}/)?.[1] ?? ''
    expect(resizerRule).toContain('justify-self: center;')
    expect(resizerRule).toContain('width: var(--workspace-resizer-hit-width);')
    expect(resizerRule).toContain('background: transparent;')
    expect(resizerRule).not.toContain('position: absolute')
    expect(resizerRule).not.toContain('right:')
    expect(resizerRule).not.toContain('var(--w-color-primary-soft)')
    expect(chatViewSource).not.toMatch(/\.workspace-pane \{[^}]*border-left/)
    expect(chatViewSource.indexOf('class="workspace-resizer"')).toBeLessThan(chatViewSource.indexOf('<WorkspacePanel'))
  })
})
