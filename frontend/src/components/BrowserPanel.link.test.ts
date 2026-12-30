// @vitest-environment happy-dom
import { createApp, h, nextTick, reactive } from 'vue'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import BrowserPanel from './BrowserPanel.vue'

const state = vi.hoisted(() => ({ store: {} as Record<string, unknown> }))
vi.mock('@/api', () => ({ Browser: { OpenURL: vi.fn() } }))
vi.mock('@/stores/browser', () => ({ useBrowserStore: () => state.store }))

let app: ReturnType<typeof createApp> | undefined

async function flush(): Promise<void> {
  await Promise.resolve()
  await nextTick()
  await Promise.resolve()
  await nextTick()
}

function viewButton(host: HTMLElement, label: string): HTMLButtonElement {
  return Array.from(host.querySelectorAll<HTMLButtonElement>('button'))
    .find(button => button.textContent?.trim() === label)!
}

describe('BrowserPanel 聊天链接联动', () => {
  beforeEach(() => {
    const tab = { id: 'tab-1', title: '示例', url: 'https://example.com', loading: false, canGoBack: false }
    state.store = reactive({
      tabs: [tab], activeTabId: 'tab-1', activeTab: tab, activePage: null,
      status: { state: 'running', message: '浏览器已就绪' },
      surface: { state: 'attached', supported: true, attached: true, visible: true, message: '已停靠' },
      surfaceBusy: false, surfaceError: '', running: true, busy: false, pageLoadingTabId: '', error: '',
      pendingOpenCount: 0, webViewRevision: 0,
      readPage: vi.fn().mockResolvedValue(null), ensureRunning: vi.fn().mockResolvedValue(true),
      newTab: vi.fn().mockResolvedValue(true), refresh: vi.fn().mockResolvedValue(undefined),
      startListening: vi.fn(), stopListening: vi.fn(), attachSurface: vi.fn().mockResolvedValue(true),
      setSurfaceVisible: vi.fn().mockResolvedValue(undefined), clearSurface: vi.fn(),
    })
  })

  afterEach(() => {
    app?.unmount()
    app = undefined
    document.body.innerHTML = ''
  })

  it('收到聊天打开信号后从阅读视图切回真实网页', async () => {
    const host = document.createElement('div')
    document.body.append(host)
    app = createApp({ render: () => h(BrowserPanel, { browserTabId: 'tab-1' }) })
    app.mount(host)
    await flush()

    viewButton(host, '页面快照').click()
    await nextTick()
    expect(viewButton(host, '页面快照').classList.contains('active')).toBe(true)
    expect(host.querySelector('.browser-preview')).not.toBeNull()

    state.store.webViewRevision = Number(state.store.webViewRevision) + 1
    await flush()
    expect(viewButton(host, '网页').classList.contains('active')).toBe(true)
    expect(host.querySelector('.browser-web')).not.toBeNull()
    expect(host.querySelector('.browser-preview')).toBeNull()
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
})
