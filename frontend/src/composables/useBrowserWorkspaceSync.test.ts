// @vitest-environment happy-dom
import { effectScope, nextTick, reactive } from 'vue'
import { describe, expect, it, vi } from 'vitest'
import { useBrowserWorkspaceSync } from './useBrowserWorkspaceSync'

const state = vi.hoisted(() => ({
  browser: { tabs: [] as Array<{ id: string; title?: string; url?: string }>, activeTabId: '', pendingOpenCount: 0, activatingTabId: '' },
  workspace: { stateKey: 'c|root|primary', syncBrowserTabs: vi.fn() },
}))

vi.mock('@/stores/browser', () => ({ useBrowserStore: () => state.browser }))
vi.mock('@/stores/workspace', () => ({ useWorkspaceStore: () => state.workspace }))

describe('useBrowserWorkspaceSync', () => {
  it('立即投影浏览器标签，并在标签或会话状态变化时重新同步', async () => {
    state.browser = reactive({ tabs: [{ id: 'tab-1', title: '示例', url: 'https://example.com/' }], activeTabId: 'tab-1', pendingOpenCount: 0, activatingTabId: '' })
    state.workspace = reactive({ stateKey: 'c|root|primary', syncBrowserTabs: vi.fn() })
    const scope = effectScope()
    scope.run(() => useBrowserWorkspaceSync())

    expect(state.workspace.syncBrowserTabs).toHaveBeenLastCalledWith(state.browser.tabs, 'tab-1', false, '')
    state.browser.tabs.push({ id: 'tab-2', title: '第二页', url: 'https://two.example/' })
    state.browser.activeTabId = 'tab-2'
    await nextTick()
    expect(state.workspace.syncBrowserTabs).toHaveBeenLastCalledWith(state.browser.tabs, 'tab-2', false, '')

    state.workspace.stateKey = 'other|root|primary'
    await nextTick()
    expect(state.workspace.syncBrowserTabs).toHaveBeenCalledTimes(3)
    scope.stop()
  })
})
