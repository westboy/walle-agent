// @vitest-environment happy-dom
import { createApp, h, nextTick, reactive } from 'vue'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import BrowserPanel from './BrowserPanel.vue'

const state = vi.hoisted(() => ({ store: {} as Record<string, unknown> }))
vi.mock('@/api', () => ({ Browser: { OpenURL: vi.fn() } }))
vi.mock('@/stores/browser', () => ({
  useBrowserStore: () => state.store,
  BROWSER_ZOOM: { default: 1, min: 0.25, max: 5, step: 0.1 },
  isBlankBrowserTab: (tab: { url?: string } | null | undefined) => !!tab && !!tab.url && tab.url.toLowerCase() === 'about:blank',
}))

let app: ReturnType<typeof createApp> | undefined

async function flush(): Promise<void> {
  await Promise.resolve()
  await nextTick()
  await Promise.resolve()
  await nextTick()
}

describe('BrowserPanel 聊天链接联动', () => {
  beforeEach(() => {
    const tab = { id: 'tab-1', title: '示例', url: 'https://example.com', loading: false, canGoBack: false, zoomFactor: 1 }
    state.store = reactive({
      tabs: [tab], activeTabId: 'tab-1', activeTab: tab,
      status: { state: 'running', message: '浏览器已就绪' },
      surface: { state: 'attached', supported: true, attached: true, visible: true, message: '已停靠' },
      surfaceBusy: false, surfaceError: '', running: true, busy: false, error: '',
      pendingOpenCount: 0, webViewRevision: 0,
      ensureRunning: vi.fn().mockResolvedValue(true),
      newTab: vi.fn().mockResolvedValue(true), refresh: vi.fn().mockResolvedValue(undefined),
      navigate: vi.fn().mockResolvedValue(true), openURL: vi.fn().mockResolvedValue(true),
      setZoomFactor: vi.fn().mockResolvedValue(true),
      startListening: vi.fn(), stopListening: vi.fn(), attachSurface: vi.fn().mockResolvedValue(true),
      setSurfaceVisible: vi.fn().mockResolvedValue(undefined), clearSurface: vi.fn(),
      setSurfacePresented: vi.fn(), setSurfaceOccluded: vi.fn(), syncSurfaceVisibility: vi.fn().mockResolvedValue(undefined),
    })
  })

  afterEach(() => {
    app?.unmount()
    app = undefined
    vi.restoreAllMocks()
    document.body.innerHTML = ''
  })

  it('收到聊天打开信号后重新确保真实网页表面挂载', async () => {
    vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockReturnValue({
      x: 0, y: 0, left: 0, top: 0, right: 600, bottom: 400, width: 600, height: 400,
      toJSON: () => ({}),
    } as DOMRect)
    const host = document.createElement('div')
    document.body.append(host)
    app = createApp({ render: () => h(BrowserPanel, { browserTabId: 'tab-1' }) })
    app.mount(host)
    await flush()
    expect(state.store.attachSurface).toHaveBeenCalledTimes(1)

    state.store.webViewRevision = Number(state.store.webViewRevision) + 1
    await flush()
    expect(state.store.attachSurface).toHaveBeenCalledTimes(2)
    expect(host.querySelector('.browser-web')).not.toBeNull()
    expect(host.querySelector('.browser-preview')).toBeNull()
    expect(host.querySelector('.browser-reader')).toBeNull()
  })

  it('聊天打开请求待处理时面板不会抢先创建空白标签页', async () => {
    state.store.tabs = []
    state.store.activeTabId = ''
    state.store.activeTab = null
    state.store.pendingOpenCount = 1
    const host = document.createElement('div')
    document.body.append(host)
    app = createApp({ render: () => h(BrowserPanel) })
    app.mount(host)
    await flush()

    expect(state.store.newTab).not.toHaveBeenCalled()
  })

  it('顶层新建网页占位即使已有标签也会创建新标签', async () => {
    const host = document.createElement('div')
    document.body.append(host)
    app = createApp({ render: () => h(BrowserPanel) })
    app.mount(host)
    await flush()

    expect(state.store.newTab).toHaveBeenCalledTimes(1)
  })

  it('空白标签显示默认新标签页且不挂载原生网页', async () => {
    const tab = { id: 'tab-1', title: '', url: 'about:blank', loading: false, canGoBack: false, zoomFactor: 1 }
    state.store.tabs = [tab]
    state.store.activeTabId = 'tab-1'
    state.store.activeTab = tab
    const host = document.createElement('div')
    document.body.append(host)
    app = createApp({ render: () => h(BrowserPanel, { browserTabId: 'tab-1' }) })
    app.mount(host)
    await flush()

    expect(host.querySelector('.browser-new-tab')).not.toBeNull()
    expect(host.textContent).toContain('新建网页')
    expect(host.querySelector('.browser-surface-host')).toBeNull()
    expect(state.store.attachSurface).not.toHaveBeenCalled()

    const input = host.querySelector<HTMLInputElement>('[aria-label="新标签页地址"]')!
    input.value = 'example.com'
    input.dispatchEvent(new Event('input', { bubbles: true }))
    host.querySelector('.browser-new-tab-form')!.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }))
    await flush()
    expect(state.store.navigate).toHaveBeenCalledWith('tab-1', 'example.com')
  })

  it('工作区最大化改变尺寸时，即使表面操作忙也补做几何同步', async () => {
    vi.spyOn(window, 'requestAnimationFrame').mockImplementation((callback) => {
      callback(0)
      return 1
    })
    vi.spyOn(window, 'cancelAnimationFrame').mockImplementation(() => {})
    const addListener = vi.spyOn(window, 'addEventListener')
    let width = 600
    let height = 400
    vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(() => ({
      x: 0, y: 0, left: 0, top: 0, right: width, bottom: height, width, height,
      toJSON: () => ({}),
    } as DOMRect))
    const host = document.createElement('div')
    document.body.append(host)
    app = createApp({ render: () => h(BrowserPanel, { browserTabId: 'tab-1' }) })
    app.mount(host)
    await flush()
    await vi.waitFor(() => expect(addListener).toHaveBeenCalledWith('resize', expect.any(Function)))
    expect(state.store.attachSurface).toHaveBeenCalledTimes(1)

    state.store.surfaceBusy = true
    width = 1200
    height = 700
    window.dispatchEvent(new window.Event('resize'))
    expect(window.requestAnimationFrame).toHaveBeenCalled()

    await vi.waitFor(() => {
      expect(state.store.attachSurface).toHaveBeenCalledTimes(2)
    })
    expect(state.store.attachSurface).toHaveBeenLastCalledWith(expect.objectContaining({
      width: 1200,
      height: 700,
    }))
    state.store.surfaceBusy = false
  })

  it('工作区最大化状态切换后主动同步原生网页几何', async () => {
    const layout = reactive({ maximized: false })
    let width = 600
    let height = 400
    vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(() => ({
      x: 0, y: 0, left: 0, top: 0, right: width, bottom: height, width, height,
      toJSON: () => ({}),
    } as DOMRect))
    const host = document.createElement('div')
    document.body.append(host)
    app = createApp({
      render: () => h(BrowserPanel, { browserTabId: 'tab-1', maximized: layout.maximized }),
    })
    app.mount(host)
    await flush()
    expect(state.store.attachSurface).toHaveBeenCalledTimes(1)

    layout.maximized = true
    width = 1200
    height = 700
    await flush()

    await vi.waitFor(() => expect(state.store.attachSurface).toHaveBeenCalledTimes(2))
    expect(state.store.attachSurface).toHaveBeenLastCalledWith(expect.objectContaining({
      width: 1200,
      height: 700,
    }))
  })

  it('底部比例控件按当前标签调整并支持恢复 100%', async () => {
    const host = document.createElement('div')
    document.body.append(host)
    app = createApp({ render: () => h(BrowserPanel, { browserTabId: 'tab-1' }) })
    app.mount(host)
    await flush()

    const zoomIn = host.querySelector<HTMLButtonElement>('[aria-label="放大网页"]')!
    const reset = host.querySelector<HTMLButtonElement>('[aria-label="恢复网页比例为 100%"]')!
    expect(zoomIn.disabled).toBe(false)
    expect(reset.disabled).toBe(true)
    zoomIn.click()
    await flush()
    expect(state.store.setZoomFactor).toHaveBeenCalledWith('tab-1', 1.1)

    const tab = state.store.tabs as Array<Record<string, unknown>>
    tab[0]!.zoomFactor = 1.1
    await flush()
    expect(reset.disabled).toBe(false)
    expect(host.querySelector('.browser-zoom-value')?.textContent).toContain('110%')
    reset.click()
    await flush()
    expect(state.store.setZoomFactor).toHaveBeenLastCalledWith('tab-1', 1)
  })

  it('浏览器更多菜单打开时遮挡原生表面，关闭后释放', async () => {
    const host = document.createElement('div')
    document.body.append(host)
    app = createApp({ render: () => h(BrowserPanel, { browserTabId: 'tab-1' }) })
    app.mount(host)
    await flush()

    const details = host.querySelector<HTMLDetailsElement>('.browser-more')!
    details.open = true
    details.dispatchEvent(new Event('toggle'))
    await nextTick()
    expect(state.store.setSurfaceOccluded).toHaveBeenCalledWith('browser-panel:more-menu', true)

    details.removeAttribute('open')
    details.dispatchEvent(new Event('toggle'))
    await nextTick()
    expect(state.store.setSurfaceOccluded).toHaveBeenCalledWith('browser-panel:more-menu', false)
  })
})
