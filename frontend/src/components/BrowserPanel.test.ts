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
    pages: {} as Record<string, Record<string, unknown>>,
    status: null as Record<string, unknown> | null,
    surface: null as Record<string, unknown> | null,
    surfaceBusy: false,
    surfaceError: '',
    running: false,
    busy: false,
    pendingOpenCount: 0,
    pageLoadingTabId: '',
    error: '',
    readPage: vi.fn(),
    ensureOpen: vi.fn(),
    refresh: vi.fn(),
    startListening: vi.fn(),
    stopListening: vi.fn(),
  },
}))

vi.mock('@/api', () => ({ Browser: { OpenURL: vi.fn() } }))
vi.mock('@/stores/browser', () => ({ useBrowserStore: () => state.store }))

async function render(browserTabId?: string): Promise<string> {
  const app = createSSRApp({ render: () => h(BrowserPanel, { browserTabId }) })
  return renderToString(app)
}

describe('BrowserPanel', () => {
  beforeEach(() => {
    state.store.tabs = []
    state.store.activeTabId = ''
    state.store.activeTab = null
    state.store.activePage = null
    state.store.pages = {}
    state.store.status = null
    state.store.surface = null
    state.store.surfaceBusy = false
    state.store.surfaceError = ''
    state.store.running = false
    state.store.busy = false
    state.store.pendingOpenCount = 0
    state.store.error = ''
  })

  it('未启动时提供明确的启动入口', async () => {
    const html = await render()
    expect(html).toContain('浏览器未启动')
    expect(html).toContain('启动浏览器')
  })

  it('默认只呈现网页，并将快照与正文能力收进更多菜单', async () => {
    state.store.running = true
    state.store.status = { state: 'running', message: '受管浏览器已就绪' }
    state.store.surface = { state: 'attached', supported: true, attached: true, visible: true, message: '网页已在右侧打开' }
    state.store.tabs = [{ id: 'tab-1', title: '示例页面', url: 'https://example.com', loading: false, canGoBack: true }]
    state.store.activeTabId = 'tab-1'
    state.store.activeTab = state.store.tabs[0]
    const html = await render('tab-1')
    expect(html).toContain('aria-label="网页地址"')
    expect(html).toContain('aria-label="更多浏览器操作"')
    expect(html).toContain('页面快照')
    expect(html).toContain('阅读正文')
    expect(html).not.toContain('aria-label="浏览器标签页"')
    expect(html).not.toContain('受管浏览器已就绪')
    expect(html).not.toContain('网页已在右侧打开，可直接点击、滚动和输入')
  })

  it('不支持原生表面时默认进入快照降级视图', async () => {
    state.store.running = true
    state.store.surface = { state: 'unsupported', supported: false, attached: false, visible: false, message: '不支持' }
    state.store.tabs = [{ id: 'tab-1', title: '示例页面', url: 'https://example.com', loading: false, canGoBack: false }]
    state.store.activeTabId = 'tab-1'
    state.store.activeTab = state.store.tabs[0]
    state.store.activePage = {
      tabId: 'tab-1', title: '示例页面', url: 'https://example.com', text: '示例正文',
      screenshotDataUrl: 'data:image/jpeg;base64,eA==', previewAvailable: true,
    }
    state.store.pages = { 'tab-1': state.store.activePage }
    const html = await render('tab-1')
    expect(html).toContain('data:image/jpeg;base64,eA==')
    expect(html).toContain('返回网页')
  })
})

  it('占位标签不会回退显示当前活动网页', async () => {
    state.store.running = true
    state.store.tabs = [{ id: 'tab-1', title: '旧页面', url: 'https://example.com', loading: false, canGoBack: false }]
    state.store.activeTabId = 'tab-1'
    state.store.activeTab = state.store.tabs[0]
    const html = await render()
    expect(html).toContain('还没有打开网页')
    expect(html).not.toContain('旧页面')
  })

  it('原生表面就绪时不显示常驻说明或第二层标签栏', async () => {
    state.store.running = true
    state.store.status = { state: 'running', message: '网页已在右侧打开' }
    state.store.surface = { state: 'attached', supported: true, attached: true, visible: true, message: '网页已在右侧打开' }
    state.store.tabs = [{ id: 'tab-1', title: '示例页面', url: 'https://example.com', loading: false, canGoBack: false }]
    state.store.activeTabId = 'tab-1'
    state.store.activeTab = state.store.tabs[0]
    const html = await render('tab-1')
    expect(html).toContain('browser-surface-host')
    expect(html).not.toContain('browser-tabs')
    expect(html).not.toContain('browser-status')
    expect(html).not.toContain('browser-view-tabs')
  })
