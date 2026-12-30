import { createSSRApp, defineComponent, h } from 'vue'
import { renderToString } from 'vue/server-renderer'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import WorkspaceTabs from './WorkspaceTabs.vue'
import workspaceTabsSource from './WorkspaceTabs.vue?raw'

const state = vi.hoisted(() => ({
  tabs: [] as Array<Record<string, unknown>>,
  pinTab: vi.fn(),
  newBrowserTab: vi.fn(),
  closeBrowserTab: vi.fn().mockResolvedValue(true),
}))

vi.mock('@/stores/workspace', () => ({
  useWorkspaceStore: () => ({
    get tabs() { return state.tabs },
    get activeTab() { return state.tabs[0] },
    state: { maximized: false },
    reviewTurns: [],
    pinTab: state.pinTab,
    newBrowserTab: state.newBrowserTab,
    setActiveTab: vi.fn(),
    closeTab: vi.fn(),
    openBrowser: vi.fn(),
  }),
}))
vi.mock('@/stores/file', () => ({ useFileStore: () => ({ isAdditionalRoot: false }) }))
vi.mock('@/stores/browser', () => ({ useBrowserStore: () => ({ closeTab: state.closeBrowserTab }) }))

async function render(): Promise<string> {
  const app = createSSRApp({ render: () => h(WorkspaceTabs) })
  app.component('n-dropdown', defineComponent({ setup(_, { slots }) { return () => h('div', slots.default?.()) } }))
  return renderToString(app)
}

describe('工作区文件标签', () => {
  beforeEach(() => {
    state.pinTab.mockReset()
  })

  it('只给文件预览标签提供固定入口', async () => {
    state.tabs = [
      { id: 'file:preview', kind: 'file', path: 'docs/a.md', preview: true },
      { id: 'file:docs/b.md', kind: 'file', path: 'docs/b.md', preview: false },
    ]
    const html = await render()

    expect(html.match(/aria-label="固定标签：/g)).toHaveLength(1)
    expect(html).toContain('固定标签：docs/a.md')
    expect(html).not.toContain('固定标签：docs/b.md')
  })

  it('当前标签使用轻底和下划线，滚动条默认透明', () => {
    expect(workspaceTabsSource).toContain('height: var(--w-page-header-height);')
    expect(workspaceTabsSource).toContain('.tab-wrap.active { background: var(--w-workspace-active-bg); color: var(--w-color-selected-text); }')
    expect(workspaceTabsSource).toContain('.tab-wrap.active::after { background: var(--w-color-primary); }')
    expect(workspaceTabsSource).toContain('scrollbar-color: transparent transparent;')
    expect(workspaceTabsSource).toContain('var(--w-scrollbar-thumb)')
  })

  it('浏览器网页标签显示标题并以网址作为悬停说明', async () => {
    state.tabs = [{ id: 'browser:tab-1', kind: 'browser', browserTabId: 'tab-1', title: '示例页面', url: 'https://example.com/' }]
    const html = await render()
    expect(html).toContain('示例页面')
    expect(html).toContain('title="https://example.com/"')
  })

  it('提供新建网页入口并使用网页标题作为顶层标签', () => {
    expect(workspaceTabsSource).toContain("{ label: '新建网页', key: 'browser' }")
    expect(workspaceTabsSource).toContain("case 'browser': return 'globe'")
    expect(workspaceTabsSource).toContain("case 'browser': return tab.title || '新标签页'")
    expect(workspaceTabsSource).toContain("workspaceStore.newBrowserTab()")
  })
})
