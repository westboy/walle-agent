import { createSSRApp, h } from 'vue'
import { renderToString } from 'vue/server-renderer'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import BrowserPanel from './BrowserPanel.vue'

const state = vi.hoisted(() => ({
  store: {
    tabs: [] as Array<Record<string, unknown>>,
    activeTabId: '',
    status: null as Record<string, unknown> | null,
    surface: null as Record<string, unknown> | null,
    surfaceBusy: false,
    surfaceError: '',
    running: false,
    busy: false,
    pendingOpenCount: 0,
    webViewRevision: 0,
    error: '',
  },
}))

vi.mock('@/api', () => ({ Browser: { OpenURL: vi.fn() } }))
vi.mock('@/stores/browser', () => ({
  useBrowserStore: () => state.store,
  BROWSER_ZOOM: { default: 1, min: 0.25, max: 5, step: 0.1 },
  isBlankBrowserTab: (tab: { url?: string } | null | undefined) => !!tab && !!tab.url && tab.url.toLowerCase() === 'about:blank',
}))

async function render(browserTabId?: string): Promise<string> {
  const app = createSSRApp({ render: () => h(BrowserPanel, { browserTabId }) })
  return renderToString(app)
}

describe('BrowserPanel', () => {
  beforeEach(() => {
    state.store.tabs = []
    state.store.activeTabId = ''
    state.store.status = null
    state.store.surface = null
    state.store.surfaceBusy = false
    state.store.surfaceError = ''
    state.store.running = false
    state.store.busy = false
    state.store.pendingOpenCount = 0
    state.store.webViewRevision = 0
    state.store.error = ''
  })

  it('未启动时提供明确的启动入口', async () => {
    const html = await render()
    expect(html).toContain('浏览器未启动')
    expect(html).toContain('启动浏览器')
  })

  it('只呈现真实网页与系统浏览器出口，不再提供快照或正文阅读', async () => {
    state.store.running = true
    state.store.status = { state: 'running', message: '受管浏览器已就绪' }
    state.store.surface = { state: 'attached', supported: true, attached: true, visible: true, message: '网页已在右侧打开' }
    state.store.tabs = [{ id: 'tab-1', title: '示例页面', url: 'https://example.com', loading: false, canGoBack: true, zoomFactor: 1.25 }]
    state.store.activeTabId = 'tab-1'
    const html = await render('tab-1')
    expect(html).toContain('aria-label="网页地址"')
    expect(html).toContain('aria-label="更多浏览器操作"')
    expect(html).toContain('复制网页地址')
    expect(html).toContain('在系统浏览器打开')
    expect(html).toContain('aria-label="网页状态与比例"')
    expect(html).toContain('网页已就绪')
    expect(html).toContain('aria-label="缩小网页"')
    expect(html).toContain('aria-label="放大网页"')
    expect(html).toContain('>125%</button>')
    expect(html).not.toContain('页面快照')
    expect(html).not.toContain('阅读正文')
    expect(html).not.toContain('aria-label="浏览器标签页"')
    expect(html).not.toContain('受管浏览器已就绪')
    expect(html).not.toContain('网页已在右侧打开，可直接点击、滚动和输入')
  })

  it('页面加载中和显示异常时底部状态同步变化', async () => {
    state.store.running = true
    state.store.surface = { state: 'attached', supported: true, attached: true, visible: true, message: '已停靠' }
    state.store.tabs = [{ id: 'tab-1', title: '示例页面', url: 'https://example.com', loading: true, canGoBack: false, zoomFactor: 1 }]
    state.store.activeTabId = 'tab-1'
    const loadingHTML = await render('tab-1')
    expect(loadingHTML).toContain('正在加载页面')
    expect(loadingHTML).not.toContain('网页已就绪')

    state.store.tabs = [{ id: 'tab-1', title: '示例页面', url: 'https://example.com', loading: false, canGoBack: false, zoomFactor: 1, errorCode: 'navigation_failed' }]
    const errorHTML = await render('tab-1')
    expect(errorHTML).toContain('页面显示异常')
    expect(errorHTML).not.toContain('网页已就绪')
  })

  it('比例未知时显示占位并禁用调整', async () => {
    state.store.running = true
    state.store.surface = { state: 'attached', supported: true, attached: true, visible: true, message: '已停靠' }
    state.store.tabs = [{ id: 'tab-1', title: '示例页面', url: 'https://example.com', loading: false, canGoBack: false, zoomFactor: 0 }]
    state.store.activeTabId = 'tab-1'
    const html = await render('tab-1')
    expect(html).toContain('>—</button>')
    expect(html).toMatch(/<button[^>]*aria-label="放大网页"[^>]*disabled/)
  })

  it('不支持原生表面时只提供重试和系统浏览器出口', async () => {
    state.store.running = true
    state.store.surface = { state: 'unsupported', supported: false, attached: false, visible: false, message: '不支持' }
    state.store.tabs = [{ id: 'tab-1', title: '示例页面', url: 'https://example.com', loading: false, canGoBack: false }]
    state.store.activeTabId = 'tab-1'
    const html = await render('tab-1')
    expect(html).toContain('当前平台暂不支持内嵌网页，请在系统浏览器打开。')
    expect(html).toContain('在系统浏览器打开')
    expect(html).not.toContain('查看快照')
    expect(html).not.toContain('browser-preview')
    expect(html).not.toContain('browser-reader')
  })

  it('空白标签渲染默认页并禁用网页专属操作', async () => {
    state.store.running = true
    state.store.tabs = [{ id: 'tab-1', title: '', url: 'about:blank', loading: false, canGoBack: false }]
    state.store.activeTabId = 'tab-1'
    const html = await render('tab-1')
    expect(html).toContain('browser-new-tab')
    expect(html).toContain('新建网页')
    expect(html).not.toContain('browser-surface-host')
    expect(html).not.toContain('页面快照')
    expect(html).not.toContain('阅读正文')
    expect(html).not.toContain('aria-label="网页状态与比例"')
    expect(html).toMatch(/<button[^>]*role="menuitem"[^>]*disabled[^>]*>复制网页地址<\/button>/)
  })

  it('占位标签不会回退显示当前活动网页', async () => {
    state.store.running = true
    state.store.tabs = [{ id: 'tab-1', title: '旧页面', url: 'https://example.com', loading: false, canGoBack: false }]
    state.store.activeTabId = 'tab-1'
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
    const html = await render('tab-1')
    expect(html).toContain('browser-surface-host')
    expect(html).not.toContain('browser-tabs')
    expect(html).toContain('browser-status-bar')
    expect(html).not.toContain('browser-status-detail')
  })
})
