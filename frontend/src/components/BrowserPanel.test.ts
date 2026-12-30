import { createSSRApp, h } from 'vue'
import { renderToString } from 'vue/server-renderer'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import BrowserPanel from './BrowserPanel.vue'

const state = vi.hoisted(() => ({
  store: {
    tabs: [] as Array<Record<string, unknown>>,
    activeTabId: '',
    activeTab: null as Record<string, unknown> | null,
    activePage: null as Record<string, unknown> | null,
    status: null as Record<string, unknown> | null,
    running: false,
    busy: false,
    pageLoadingTabId: '',
    error: '',
    readPage: vi.fn(),
    ensureOpen: vi.fn(),
    refresh: vi.fn(),
    startListening: vi.fn(),
    stopListening: vi.fn(),
  },
}))

vi.mock('@/stores/browser', () => ({ useBrowserStore: () => state.store }))

async function render(): Promise<string> {
  const app = createSSRApp({ render: () => h(BrowserPanel) })
  return renderToString(app)
}

describe('BrowserPanel', () => {
  beforeEach(() => {
    state.store.tabs = []
    state.store.activeTabId = ''
    state.store.activeTab = null
    state.store.activePage = null
    state.store.status = null
    state.store.running = false
    state.store.busy = false
    state.store.error = ''
  })

  it('未启动时提供明确的启动入口', async () => {
    const html = await render()
    expect(html).toContain('受管浏览器尚未启动')
    expect(html).toContain('启动浏览器')
  })

  it('展示标签页、地址栏、只读快照和正文来源', async () => {
    state.store.running = true
    state.store.status = { state: 'running', message: '受管浏览器已就绪' }
    state.store.tabs = [{ id: 'tab-1', title: '示例页面', url: 'https://example.com', loading: false, canGoBack: true }]
    state.store.activeTabId = 'tab-1'
    state.store.activeTab = state.store.tabs[0]
    state.store.activePage = {
      tabId: 'tab-1', title: '示例页面', url: 'https://example.com', text: '示例正文',
      screenshotDataUrl: 'data:image/jpeg;base64,eA==', previewAvailable: true,
    }
    const html = await render()
    expect(html).toContain('示例页面')
    expect(html).toContain('aria-label="网页地址"')
    expect(html).toContain('data:image/jpeg;base64,eA==')
    expect(html).toContain('侧边栏提供只读快照与正文')
    expect(html).toContain('阅读正文')
  })
})
