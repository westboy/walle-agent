import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import type { BrowserSnapshotDTO, BrowserStatusDTO } from '@/api'

const api = vi.hoisted(() => ({
  GetWorkspace: vi.fn(),
  Start: vi.fn(),
  OpenTab: vi.fn(),
  ActivateTab: vi.fn(),
  CloseTab: vi.fn(),
  Navigate: vi.fn(),
  Reload: vi.fn(),
  GoBack: vi.fn(),
  ReadPage: vi.fn(),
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
    ReadPage: api.ReadPage,
  },
  Events: { On: api.on },
}))

import { useBrowserStore } from './browser'

function status(state = 'running'): BrowserStatusDTO {
  return { state, available: true, connected: state === 'running', message: state === 'running' ? '浏览器已就绪' : '浏览器未启动', updatedAt: '2026-12-30T00:00:00Z' }
}

function snapshot(revision = 1, tabs = [{ id: 'tab-1', title: '示例', url: 'https://example.com', loading: false, canGoBack: false, updatedAt: '2026-12-30T00:00:00Z' }]): BrowserSnapshotDTO {
  return { status: status(), tabs, activeTabId: tabs[0]?.id ?? '', revision }
}

describe('browser store', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    vi.clearAllMocks()
    api.on.mockReturnValue(api.off)
    api.off.mockReturnValue(api.off)
  })

  it('按修订应用快照并清理已关闭标签页缓存', () => {
    const store = useBrowserStore()
    store.applySnapshot(snapshot(2))
    store.pages['tab-1'] = { tabId: 'tab-1', title: '示例', url: 'https://example.com', text: '正文', truncated: false, previewAvailable: false, capturedAt: '2026-12-30T00:00:00Z' }
    store.applySnapshot(snapshot(3, []))
    store.applySnapshot(snapshot(1))
    expect(store.revision).toBe(3)
    expect(store.tabs).toEqual([])
    expect(store.pages['tab-1']).toBeUndefined()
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

  it('打开网页后读取正文并缓存页面', async () => {
    api.OpenTab.mockResolvedValueOnce(snapshot(4))
    api.ReadPage.mockResolvedValueOnce({ tabId: 'tab-1', title: '示例', url: 'https://example.com', text: '正文', truncated: false, previewAvailable: true, screenshotDataUrl: 'data:image/jpeg;base64,eA==', capturedAt: '2026-12-30T00:00:00Z' })
    const store = useBrowserStore()
    store.applySnapshot(snapshot(3))
    expect(await store.openURL('https://example.com')).toBe(true)
    const page = await store.readPage('tab-1')
    await store.readPage('tab-1')
    expect(page?.text).toBe('正文')
    expect(api.ReadPage).toHaveBeenCalledTimes(1)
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
})
