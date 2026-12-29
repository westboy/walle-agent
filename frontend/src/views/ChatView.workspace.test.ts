import { describe, expect, it } from 'vitest'
import chatViewSource from './ChatView.vue?raw'

describe('新对话右侧工作区入口集成', () => {
  it('仅在已载入的空对话且工作区未展开时显示右上角图标入口', () => {
    expect(chatViewSource).toContain("import WorkspaceToggleButton from '@/components/WorkspaceToggleButton.vue'")
    expect(chatViewSource).toContain('<WorkspaceToggleButton')
    expect(chatViewSource).toContain('v-if="activeId && isEmpty && !historyLoading && !workspaceOpen"')
    expect(chatViewSource).toContain('class="empty-workspace-toggle"')
    expect(chatViewSource).toContain(':open="workspaceOpen"')
    expect(chatViewSource).toContain('@toggle="toggleWorkspace"')
  })

  it('工作区展开后由现有对话页头接管开关，不再叠加空态入口', () => {
    expect(chatViewSource).toContain('v-if="activeId && (!isEmpty || historyLoading || workspaceOpen)"')
    expect(chatViewSource).not.toContain('SidebarReopenButton')
    expect(chatViewSource).not.toContain('show-workspace-action')
  })
})
