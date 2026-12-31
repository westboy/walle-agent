import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import type { BrowserSnapshotDTO, BrowserStatusDTO, BrowserTabDTO } from '@/api'

const api = vi.hoisted(() => ({
  GetWorkspace: vi.fn(),
  Start: vi.fn(),
  OpenTab: vi.fn(),
  ActivateTab: vi.fn(),
  CloseTab: vi.fn(),
  Navigate: vi.fn(),
  Reload: vi.fn(),
  GoBack: vi.fn(),
  SetZoomFactor: vi.fn(),
  AttachSurface: vi.fn(),
  SetSurfaceVisible: vi.fn(),
  on: vi.fn(),
  off: vi.fn(),
}))

vi.mock('@/api', () => ({
  BrowserService: {
    GetWorkspace: api.GetWorkspace,
    Start: api.Start,
    OpenTab: api.OpenTab,
    ActivateTab: api.ActivateTab,
    CloseTab: api.CloseTab,
    Navigate: api.Navigate,
    Reload: api.Reload,
    GoBack: api.GoBack,
    SetZoomFactor: api.SetZoomFactor,
    AttachSurface: api.AttachSurface,
    SetSurfaceVisible: api.SetSurfaceVisible,
  },
  Events: { On: api.on },
}))

import { isBlankBrowserTab, useBrowserStore } from './browser'

function status(state = 'running'): BrowserStatusDTO {
  return { state, available: true, connected: state === 'running', message: state === 'running' ? '浏览器已就绪' : '浏览器未启动', updatedAt: '2026-12-30T00:00:00Z' }
}

function tab(id: string, url: string): BrowserTabDTO {
  return { id, title: '示例', url, loading: false, canGoBack: false, zoomFactor: 1, updatedAt: '2026-12-30T00:00:00Z' }
}

function snapshot(revision = 1, tabs = [tab('tab-1', 'https://example.com')], activeTabId = tabs[0]?.id ?? ''): BrowserSnapshotDTO {
  return { status: status(), tabs, activeTabId, revision }
}

describe('browser store', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    vi.resetAllMocks()
    api.on.mockReturnValue(api.off)
    api.off.mockReturnValue(api.off)
  })

  it('按修订应用快照并忽略迟到修订', () => {
    const store = useBrowserStore()
    store.applySnapshot(snapshot(2))
    store.applySnapshot(snapshot(3, []))
    store.applySnapshot(snapshot(1))
    expect(store.revision).toBe(3)
    expect(store.tabs).toEqual([])
    expect(store.activeTabId).toBe('')
  })

  it('首次打开会启动浏览器并创建空白标签页', async () => {
    api.GetWorkspace.mockResolvedValueOnce({ ...snapshot(1, []), status: status('stopped') }).mockResolvedValueOnce(snapshot(2, []))
    api.Start.mockResolvedValueOnce(status())
    api.OpenTab.mockResolvedValueOnce(snapshot(3))
    const store = useBrowserStore()
    expect(await store.ensureOpen()).toBe(true)
    expect(api.Start).toHaveBeenCalledTimes(1)
    expect(api.OpenTab).toHaveBeenCalledWith('about:blank')
    expect(store.activeTabId).toBe('tab-1')
  })

  it('导航和刷新只操作真实网页，不提供页面读取入口', async () => {
    api.Navigate.mockResolvedValueOnce(snapshot(4))
    api.Reload.mockResolvedValueOnce(snapshot(5))
    const store = useBrowserStore()
    store.applySnapshot(snapshot(3))
    expect('readPage' in store).toBe(false)
    expect('pages' in store).toBe(false)
    expect(await store.navigate('tab-1', 'https://example.com/next')).toBe(true)
    expect(await store.reload('tab-1')).toBe(true)
    expect(api.Navigate).toHaveBeenCalledExactlyOnceWith('tab-1', 'https://example.com/next')
    expect(api.Reload).toHaveBeenCalledExactlyOnceWith('tab-1')
  })

  it('按标签保存比例并通过原生接口调整', async () => {
    api.SetZoomFactor.mockResolvedValueOnce(snapshot(4, [{ ...tab('tab-1', 'https://example.com'), zoomFactor: 1.3 }]))
    const store = useBrowserStore()
    store.applySnapshot(snapshot(3))
    expect(await store.setZoomFactor('tab-1', 1.3)).toBe(true)
    expect(api.SetZoomFactor).toHaveBeenCalledExactlyOnceWith('tab-1', 1.3)
    expect(store.tabs[0]?.zoomFactor).toBe(1.3)
  })

  it('比例调整失败后回查真实状态，不保留失效缓存', async () => {
    api.SetZoomFactor.mockRejectedValueOnce(new Error('native zoom failure'))
    api.GetWorkspace.mockResolvedValueOnce(snapshot(5, [{ ...tab('tab-1', 'https://example.com'), zoomFactor: 0.9 }]))
    const store = useBrowserStore()
    store.applySnapshot(snapshot(4, [{ ...tab('tab-1', 'https://example.com'), zoomFactor: 1.2 }]))
    expect(await store.setZoomFactor('tab-1', 1.3)).toBe(false)
    expect(api.GetWorkspace).toHaveBeenCalledTimes(1)
    expect(store.tabs[0]?.zoomFactor).toBe(0.9)
    expect(store.error).toContain('调整网页比例失败')
  })

  it('激活期间迟到快照不会覆盖目标标签', async () => {
    let resolveActivation!: (value: BrowserSnapshotDTO) => void
    api.ActivateTab.mockReturnValueOnce(new Promise<BrowserSnapshotDTO>((resolve) => { resolveActivation = resolve }))
    const tabs = [tab('tab-1', 'https://one.example/'), tab('tab-2', 'https://two.example/')]
    const store = useBrowserStore()
    store.applySnapshot(snapshot(1, tabs, 'tab-1'))

    const activating = store.activateTab('tab-2')
    store.applySnapshot(snapshot(2, tabs, 'tab-1'))
    expect(store.activatingTabId).toBe('tab-2')
    expect(store.activeTabId).toBe('tab-1')

    resolveActivation(snapshot(3, tabs, 'tab-2'))
    expect(await activating).toBe(true)
    expect(store.activeTabId).toBe('tab-2')
    expect(store.activatingTabId).toBe('')
  })

  it('表面请求串行执行且后续隐藏不会被在途挂载丢弃', async () => {
    let resolveAttach!: (value: Record<string, unknown>) => void
    api.AttachSurface.mockReturnValueOnce(new Promise((resolve) => { resolveAttach = resolve }))
    api.SetSurfaceVisible.mockResolvedValueOnce({ state: 'attached', supported: true, attached: true, visible: false, message: '已隐藏' })
    const store = useBrowserStore()
    store.setSurfacePresented(true)
    const rect = { x: 0, y: 0, width: 600, height: 400, viewportWidth: 1000, viewportHeight: 700 }

    const attaching = store.attachSurface(rect)
    const hiding = store.setSurfaceVisible(false)
    expect(api.SetSurfaceVisible).not.toHaveBeenCalled()
    resolveAttach({ state: 'attached', supported: true, attached: true, visible: true, message: '已显示' })
    expect(await attaching).toBe(true)
    await hiding

    expect(api.SetSurfaceVisible).toHaveBeenCalledExactlyOnceWith(false)
    expect(store.surface?.visible).toBe(false)
  })

  it('识别内部空白标签且不将缺失标签当作网页', () => {
    expect(isBlankBrowserTab(null)).toBe(false)
    expect(isBlankBrowserTab(tab('tab-1', 'about:blank'))).toBe(true)
    expect(isBlankBrowserTab(tab('tab-1', 'https://example.com'))).toBe(false)
  })

  it('浮层打开时挂载的网页表面保持隐藏', async () => {
    api.AttachSurface.mockResolvedValueOnce({ state: 'attached', supported: true, attached: true, visible: true, message: '已显示' })
    api.SetSurfaceVisible.mockResolvedValueOnce({ state: 'attached', supported: true, attached: true, visible: false, message: '已隐藏' })
    const store = useBrowserStore()
    store.setSurfacePresented(true)
    store.setSurfaceOccluded('menu', true)

    expect(await store.attachSurface({ x: 0, y: 0, width: 600, height: 400, viewportWidth: 1000, viewportHeight: 700 })).toBe(true)
    expect(api.SetSurfaceVisible).toHaveBeenCalledExactlyOnceWith(false)
    expect(store.surface?.visible).toBe(false)
  })

  it('多个浮层按引用计数隐藏，最后一个关闭后才恢复网页', async () => {
    api.AttachSurface.mockResolvedValueOnce({ state: 'attached', supported: true, attached: true, visible: true, message: '已显示' })
    api.SetSurfaceVisible
      .mockResolvedValueOnce({ state: 'attached', supported: true, attached: true, visible: false, message: '已隐藏' })
      .mockResolvedValueOnce({ state: 'attached', supported: true, attached: true, visible: true, message: '已显示' })
    const store = useBrowserStore()
    store.setSurfacePresented(true)
    await store.attachSurface({ x: 0, y: 0, width: 600, height: 400, viewportWidth: 1000, viewportHeight: 700 })

    store.setSurfaceOccluded('first', true)
    await vi.waitFor(() => expect(store.surface?.visible).toBe(false))
    store.setSurfaceOccluded('second', true)
    store.setSurfaceOccluded('first', false)
    await Promise.resolve()
    expect(api.SetSurfaceVisible).toHaveBeenCalledTimes(1)

    store.setSurfaceOccluded('second', false)
    await vi.waitFor(() => expect(store.surface?.visible).toBe(true))
    expect(api.SetSurfaceVisible).toHaveBeenNthCalledWith(2, true)
  })

  it('浮层快速关闭不会被在途隐藏请求覆盖', async () => {
    let resolveHide!: (value: Record<string, unknown>) => void
    api.AttachSurface.mockResolvedValueOnce({ state: 'attached', supported: true, attached: true, visible: true, message: '已显示' })
    api.SetSurfaceVisible
      .mockReturnValueOnce(new Promise((resolve) => { resolveHide = resolve }))
      .mockResolvedValueOnce({ state: 'attached', supported: true, attached: true, visible: true, message: '已显示' })
    const store = useBrowserStore()
    store.setSurfacePresented(true)
    await store.attachSurface({ x: 0, y: 0, width: 600, height: 400, viewportWidth: 1000, viewportHeight: 700 })
    expect(api.SetSurfaceVisible).not.toHaveBeenCalled()

    store.setSurfaceOccluded('menu', true)
    await vi.waitFor(() => expect(api.SetSurfaceVisible).toHaveBeenCalledTimes(1))
    expect(api.SetSurfaceVisible).toHaveBeenNthCalledWith(1, false)
    store.setSurfaceOccluded('menu', false)
    expect(store.surfaceOccluders).toEqual({})
    expect(store.surfaceCanBeVisible).toBe(true)
    expect(store.surfaceBusy).toBe(true)
    resolveHide({ state: 'attached', supported: true, attached: true, visible: false, message: '已隐藏' })
    await vi.waitFor(() => expect(store.surfaceBusy).toBe(false))
    expect(store.surface?.visible).toBe(true)
    expect(api.SetSurfaceVisible).toHaveBeenNthCalledWith(2, true)
  })

  it('面板不再呈现网页时隐藏原生表面', async () => {
    api.AttachSurface.mockResolvedValueOnce({ state: 'attached', supported: true, attached: true, visible: true, message: '已显示' })
    api.SetSurfaceVisible.mockResolvedValueOnce({ state: 'attached', supported: true, attached: true, visible: false, message: '已隐藏' })
    const store = useBrowserStore()
    store.setSurfacePresented(true)
    await store.attachSurface({ x: 0, y: 0, width: 600, height: 400, viewportWidth: 1000, viewportHeight: 700 })

    store.setSurfacePresented(false)
    await vi.waitFor(() => expect(store.surface?.visible).toBe(false))
    expect(api.SetSurfaceVisible).toHaveBeenCalledExactlyOnceWith(false)
  })

  it('监听浏览器摘要事件并忽略迟到修订', () => {
    const store = useBrowserStore()
    store.applySnapshot(snapshot(5))
    store.startListening()
    const handler = api.on.mock.calls[0]?.[1] as (event: unknown) => void
    handler({ data: snapshot(4) })
    handler({ data: snapshot(6, []) })
    expect(store.revision).toBe(6)
    expect(store.tabs).toEqual([])
    store.stopListening()
    expect(api.off).toHaveBeenCalledTimes(1)
  })

  it('ensureRunning 只启动浏览器，不提前创建标签页', async () => {
    api.GetWorkspace.mockResolvedValueOnce({ ...snapshot(1, []), status: status('stopped') }).mockResolvedValueOnce(snapshot(2, []))
    api.Start.mockResolvedValueOnce(status())
    const store = useBrowserStore()
    expect(await store.ensureRunning()).toBe(true)
    expect(api.Start).toHaveBeenCalledTimes(1)
    expect(api.OpenTab).not.toHaveBeenCalled()
    expect(store.tabs).toEqual([])
  })

  it('停靠表面后保存安全状态并控制可见性', async () => {
    api.AttachSurface.mockResolvedValueOnce({ state: 'attached', supported: true, attached: true, visible: true, message: '网页已在右侧打开' })
    api.SetSurfaceVisible.mockResolvedValueOnce({ state: 'attached', supported: true, attached: true, visible: false, message: '网页已暂时隐藏' })
    const store = useBrowserStore()
    store.setSurfacePresented(true)
    const rect = { x: 10, y: 20, width: 600, height: 400, viewportWidth: 1000, viewportHeight: 700 }
    expect(await store.attachSurface(rect)).toBe(true)
    expect(api.AttachSurface).toHaveBeenCalledWith(rect)
    expect(store.surface?.attached).toBe(true)
    await store.setSurfaceVisible(false)
    expect(store.surface?.visible).toBe(false)
  })

  it('聊天链接复用文档标签并在锚点不同时导航到完整地址', async () => {
    const tabs = [tab('tab-1', 'https://example.com/'), tab('tab-2', 'https://other.example/')]
    api.GetWorkspace.mockResolvedValueOnce(snapshot(7, tabs, 'tab-2'))
    api.Navigate.mockResolvedValueOnce(snapshot(8, [tab('tab-1', 'https://example.com/#section'), tabs[1]], 'tab-1'))
    const store = useBrowserStore()

    expect(await store.openOrReuseURL('https://example.com/#section')).toBe(true)
    expect(api.Navigate).toHaveBeenCalledExactlyOnceWith('tab-1', 'https://example.com/#section')
    expect(api.ActivateTab).not.toHaveBeenCalled()
    expect(api.OpenTab).not.toHaveBeenCalled()
    expect(store.activeTabId).toBe('tab-1')
  })

  it('聊天链接优先复用当前空白标签页', async () => {
    const tabs = [tab('tab-1', 'about:blank')]
    api.GetWorkspace.mockResolvedValueOnce(snapshot(9, tabs))
    api.Navigate.mockResolvedValueOnce(snapshot(10, [tab('tab-1', 'https://example.com/')]))
    const store = useBrowserStore()

    expect(await store.openOrReuseURL('https://example.com')).toBe(true)
    expect(api.Navigate).toHaveBeenCalledExactlyOnceWith('tab-1', 'https://example.com/')
    expect(api.OpenTab).not.toHaveBeenCalled()
  })

  it('首次聊天链接启动浏览器并直接打开目标网页', async () => {
    api.GetWorkspace
      .mockResolvedValueOnce({ ...snapshot(11, []), status: status('stopped') })
      .mockResolvedValueOnce(snapshot(12, []))
    api.Start.mockResolvedValueOnce(status())
    api.OpenTab.mockResolvedValueOnce(snapshot(13))
    const store = useBrowserStore()

    expect(await store.openOrReuseURL('https://example.com')).toBe(true)
    expect(api.Start).toHaveBeenCalledTimes(1)
    expect(api.OpenTab).toHaveBeenCalledExactlyOnceWith('https://example.com/')
  })

  it('聊天打开请求通知面板切换网页并跟踪待处理数量', async () => {
    api.GetWorkspace.mockResolvedValueOnce(snapshot(14, []))
    api.OpenTab.mockResolvedValueOnce(snapshot(15))
    const store = useBrowserStore()

    const opening = store.openOrReuseURL('https://example.com')
    expect(store.pendingOpenCount).toBe(1)
    expect(store.webViewRevision).toBe(1)
    await opening
    expect(store.pendingOpenCount).toBe(0)
  })

  it('受管浏览器启动失败时返回 false 并清理待处理状态', async () => {
    api.GetWorkspace.mockResolvedValueOnce({ ...snapshot(19, []), status: status('stopped') })
    api.Start.mockRejectedValueOnce(new Error('browser unavailable'))
    const store = useBrowserStore()

    expect(await store.openOrReuseURL('https://example.com')).toBe(false)
    expect(store.running).toBe(false)
    expect(store.pendingOpenCount).toBe(0)
    expect(api.OpenTab).not.toHaveBeenCalled()
  })

  it('拒绝带用户信息或控制字符的聊天地址', async () => {
    const store = useBrowserStore()
    expect(await store.openOrReuseURL('https://user:password@example.com')).toBe(false)
    expect(await store.openOrReuseURL('https://example.com/\u0000path')).toBe(false)
    expect(api.GetWorkspace).not.toHaveBeenCalled()
    expect(api.OpenTab).not.toHaveBeenCalled()
  })

  it('并发的聊天打开请求按顺序执行而不会丢弃', async () => {
    api.GetWorkspace.mockResolvedValueOnce(snapshot(16, [])).mockResolvedValueOnce(snapshot(18, [tab('tab-1', 'https://one.example/')]))
    api.OpenTab.mockResolvedValueOnce(snapshot(17, [tab('tab-1', 'https://one.example/')]))
    const store = useBrowserStore()

    const first = store.openOrReuseURL('https://one.example')
    const second = store.openOrReuseURL('https://two.example')
    expect(await first).toBe(true)
    expect(await second).toBe(true)
    expect(api.OpenTab).toHaveBeenNthCalledWith(1, 'https://one.example/')
    expect(api.OpenTab).toHaveBeenNthCalledWith(2, 'https://two.example/')
    expect(store.pendingOpenCount).toBe(0)
  })
})
