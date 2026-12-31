import { createSSRApp, h } from 'vue'
import { renderToString } from 'vue/server-renderer'
import { describe, expect, it, vi } from 'vitest'
import ChatHeader from './ChatHeader.vue'
import headerSource from './ChatHeader.vue?raw'

vi.mock('naive-ui', () => ({ useMessage: () => ({ success: vi.fn(), error: vi.fn() }) }))
vi.mock('@/api', () => ({
  FileService: { GetWorkspaceExternalApps: vi.fn() },
  System: { IsWindows: () => false, IsMac: () => false, IsLinux: () => true },
}))
vi.mock('./TaskSummaryButton.vue', () => ({ default: () => h('span', '任务摘要') }))
vi.mock('./WorkspaceTabs.vue', () => ({ default: () => h('span', '工作区标签') }))
vi.mock('@/stores/browser', () => ({ useBrowserStore: () => ({ setSurfaceOccluded: vi.fn() }) }))

async function renderStatus(statusLabel: string, statusType: 'info' | 'warning' | 'error' | 'success' | 'default', statusActive = false) {
  const app = createSSRApp(ChatHeader, {
    projectName: 'walle-agent',
    conversationTitle: '测试对话',
    directoryLabel: '默认工作区',
    directoryTooltip: '/workspace',
    directoryPath: '/workspace',
    conversationId: 'c',
    statusLabel,
    statusType,
    statusActive,
    workspaceOpen: false,
    workspaceVisible: false,
    narrow: false,
  })
  app.component('NDropdown', (_, { slots }) => h('div', slots.default?.()))
  app.component('NButton', (_, { slots }) => h('button', slots.default?.()))
  return renderToString(app)
}

describe('对话页头状态徽标', () => {
  it('已完成状态使用成功语义类并保持只读状态语义', async () => {
    const html = await renderStatus('已完成', 'success')
    expect(html).toMatch(/class="[^"]*\bchat-status\b[^"]*"/)
    expect(html).toMatch(/class="[^"]*\bis-success\b[^"]*"/)
    expect(html).toContain('role="status"')
    expect(html).toContain('title="已完成"')
    expect(html).toContain('chat-status-dot')
    expect(html).not.toContain('is-active')
    expect(html).toContain('chat-controls-divider')
    expect(html.indexOf('chat-status')).toBeLessThan(html.indexOf('directory-primary'))
    expect(html.indexOf('directory-primary')).toBeLessThan(html.indexOf('chat-controls-divider'))
    expect(html.indexOf('chat-controls-divider')).toBeLessThan(html.indexOf('任务摘要'))
  })

  it('无状态且无完全访问时不渲染孤立分隔符', async () => {
    const app = createSSRApp(ChatHeader, {
      projectName: 'walle-agent',
      conversationTitle: '测试对话',
      directoryLabel: '默认工作区',
      directoryTooltip: '/workspace',
      directoryPath: '/workspace',
      conversationId: null,
      workspaceOpen: false,
      workspaceVisible: false,
      narrow: false,
    })
    app.component('NDropdown', (_, { slots }) => h('div', slots.default?.()))
    app.component('NButton', (_, { slots }) => h('button', slots.default?.()))
    const html = await renderToString(app)
    expect(html).not.toContain('chat-status')
    expect(html).not.toContain('chat-controls-divider')
  })

  it('运行状态保留信息色与动态状态类', async () => {
    const html = await renderStatus('运行中', 'info', true)
    expect(html).toMatch(/class="[^"]*\bchat-status\b[^"]*"/)
    expect(html).toMatch(/class="[^"]*\bis-info\b[^"]*"/)
    expect(html).toMatch(/class="[^"]*\bis-active\b[^"]*"/)
    expect(html).toContain('运行中')
  })

  it('状态背景、文字和圆点共用同一语义色令牌', () => {
    expect(headerSource).toContain('--status-tone: var(--w-color-text-3);')
    expect(headerSource).toContain('background: color-mix(in srgb, var(--status-tone) 10%, var(--w-color-surface));')
    expect(headerSource).toContain('color: color-mix(in srgb, var(--status-tone) 65%, var(--w-color-text));')
    expect(headerSource).toContain('border-radius: 999px;')
    expect(headerSource).toContain('.chat-status.is-success { --status-tone: var(--w-color-success); }')
    expect(headerSource).toContain('background: var(--status-tone);')
  })
})

describe('完全访问页头状态', () => {
  it('复用现有控制区且不创建专用整行容器', async () => {
    const app = createSSRApp({
      render: () => h(ChatHeader, {
        projectName: 'walle-agent',
        conversationTitle: '测试对话',
        directoryLabel: '默认工作区',
        directoryTooltip: '/workspace',
        directoryPath: '/workspace',
        conversationId: 'c',
        statusLabel: '就绪',
        statusType: 'default',
        workspaceOpen: true,
        workspaceVisible: true,
        narrow: true,
      }, {
        'full-access': () => h('span', { class: 'full-access-status' }, '完全访问'),
      }),
    })
    app.component('NDropdown', (_, { slots }) => h('div', slots.default?.()))
    app.component('NButton', (_, { slots }) => h('button', slots.default?.()))

    const html = await renderToString(app)
    expect(html).toContain('has-full-access')
    expect(html.indexOf('class="chat-controls"')).toBeLessThan(html.indexOf('full-access-status'))
    expect(html.indexOf('full-access-status')).toBeLessThan(html.indexOf('directory-primary'))
    expect(html.indexOf('directory-primary')).toBeLessThan(html.indexOf('chat-controls-divider'))
    expect(html.indexOf('chat-controls-divider')).toBeLessThan(html.indexOf('任务摘要'))
    expect(html).not.toContain('full-access-context')
    expect(headerSource).not.toContain('full-access-context')
  })
})

describe('对话页头工作区分栏', () => {
  async function renderWorkspaceHeader(maximized: boolean) {
    const app = createSSRApp({ render: () => h(ChatHeader, {
      projectName: 'walle-agent',
      conversationTitle: '测试对话',
      directoryLabel: '默认工作区',
      directoryTooltip: '/workspace',
      directoryPath: '/workspace',
      conversationId: 'c',
      workspaceOpen: true,
      workspaceVisible: true,
      narrow: false,
      maximized,
    }) })
    app.component('NDropdown', (_, { slots }) => h('div', slots.default?.()))
    app.component('NButton', (_, { slots }) => h('button', slots.default?.()))
    return renderToString(app)
  }

  it('桌面分栏为分隔条保留独立轨道', async () => {
    const html = await renderWorkspaceHeader(false)
    expect(html).toContain('workspace-resizer-spacer')
    expect(html).not.toContain('is-maximized')
    expect(headerSource).toContain('grid-template-columns: minmax(0, 1fr) var(--workspace-resizer-width) var(--workspace-width);')
    expect(headerSource).toContain('.workspace-resizer-spacer::before')
    expect(headerSource).toContain('.workspace-controls { min-width: 0; }')
  })

  it('复用新对话空态相同的右侧工作区图标开关', () => {
    expect(headerSource).toContain("import WorkspaceToggleButton from './WorkspaceToggleButton.vue'")
    expect(headerSource).toContain('<WorkspaceToggleButton')
    expect(headerSource).toContain(':open="workspaceOpen"')
    expect(headerSource).toContain("@toggle=\"emit('toggle-workspace')\"")
  })

  it('最大化时隐藏对话上下文并让工作区标签占满页头', async () => {
    const html = await renderWorkspaceHeader(true)
    expect(html).toContain('is-maximized')
    expect(html).not.toContain('workspace-resizer-spacer')
    expect(headerSource).toContain('.chat-header.has-workspace.is-maximized { grid-template-columns: minmax(0, 1fr); }')
    expect(headerSource).toContain('.chat-header.is-maximized .chat-context { display: none; }')
  })
})

describe('代码编辑器按钮图标', () => {
  it('应用图标加载前显示代码主按钮，同时保留通用项目操作下拉', async () => {
    const app = createSSRApp(ChatHeader, {
      projectName: 'walle-agent',
      conversationTitle: '测试对话',
      directoryLabel: '默认工作区',
      directoryTooltip: '/workspace',
      directoryPath: '/workspace',
      conversationId: 'c',
      workspaceOpen: false,
      workspaceVisible: false,
      narrow: false,
    })

    app.component('NDropdown', (_, { slots }) => h('div', slots.default?.()))
    const html = await renderToString(app)
    expect(html.match(/class="directory directory-(?:primary|more)"/g)).toHaveLength(2)
    expect(html).toContain('directory-split')
    expect(html).toContain('directory-primary')
    expect(html).toContain('directory-more')
    expect(html).toContain('directory-chevron')
    expect(html).toContain('aria-haspopup="menu"')
    expect(html).not.toContain('directory-menu')
    expect(html).not.toContain('<img')
  })

  it('按钮容器具有默认背景和边框，悬停使用主色浅底', () => {
    const splitStyle = headerSource.match(/\.directory-split \{([\s\S]*?)\n\}/)?.[1] ?? ''
    expect(splitStyle).toContain('border: 1px solid var(--w-color-border);')
    expect(splitStyle).toContain('background: var(--w-color-surface-2);')
    expect(headerSource).toContain('background: var(--w-color-primary-soft);')
  })
})
