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

  it('聊天相对文件链接在捕获阶段交给右侧预览，不进入 Markdown 默认限制', () => {
    const handler = chatViewSource.split('function onChatMarkdownLinkClick')[1]?.split('\nfunction ')[0] ?? ''
    expect(chatViewSource).toContain('@click.capture="onChatMarkdownLinkClick"')
    expect(chatViewSource).toContain("import { chatMarkdownFileLink } from '@/composables/markdownLinks'")
    expect(handler).toContain('chatMarkdownFileLink(link.getAttribute(\'href\') ?? \'\')')
    expect(handler).toContain('event.preventDefault()')
    expect(handler).toContain('event.stopPropagation()')
    expect(handler).toContain('openWorkspaceFile(fileLink.path)')
  })
})

describe('右侧浏览器入口集成', () => {
  it('对话页头与空态都可打开右侧浏览器标签', () => {
    expect(chatViewSource).toContain(':browser-open="browserOpen"')
    expect(chatViewSource).toContain('@open-browser="openBrowser"')
    expect(chatViewSource).toContain('function openBrowser(): void')
    expect(chatViewSource).toContain('workspaceStore.openBrowser()')
    expect(chatViewSource).toContain('class="empty-browser-toggle"')
  })
})
