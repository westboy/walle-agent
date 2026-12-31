// @vitest-environment happy-dom
import { createApp, defineComponent, h, nextTick, ref } from 'vue'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import WorkspaceTabs from './WorkspaceTabs.vue'

const state = vi.hoisted(() => ({
  tabs: [] as Array<Record<string, unknown>>,
  closeTab: vi.fn(),
  closeBrowserTab: vi.fn(),
  setSurfaceOccluded: vi.fn(),
}))

vi.mock('@/stores/workspace', () => ({
  useWorkspaceStore: () => ({
    get tabs() { return state.tabs },
    get activeTab() { return state.tabs[0] },
    state: { maximized: false },
    reviewTurns: [],
    pinTab: vi.fn(),
    newBrowserTab: vi.fn(),
    setActiveTab: vi.fn(),
    closeTab: state.closeTab,
    openBrowser: vi.fn(),
  }),
}))
vi.mock('@/stores/file', () => ({ useFileStore: () => ({ isAdditionalRoot: false }) }))
vi.mock('@/stores/browser', () => ({ useBrowserStore: () => ({ closeTab: state.closeBrowserTab, setSurfaceOccluded: state.setSurfaceOccluded }) }))

let app: ReturnType<typeof createApp> | undefined

async function flush(): Promise<void> {
  await Promise.resolve()
  await nextTick()
  await Promise.resolve()
  await nextTick()
}

describe('工作区标签关闭', () => {
  beforeEach(() => {
    state.tabs = [{ id: 'browser:tab-1', kind: 'browser', browserTabId: 'tab-1', title: '示例网页' }]
    state.closeTab.mockReset()
    state.closeBrowserTab.mockReset().mockResolvedValue(true)
    state.setSurfaceOccluded.mockReset()
  })

  afterEach(() => {
    app?.unmount()
    app = undefined
    document.body.innerHTML = ''
  })

  it('关闭网页标签时同步关闭受管浏览器标签', async () => {
    const host = document.createElement('div')
    document.body.append(host)
    app = createApp({ render: () => h(WorkspaceTabs) })
    app.component('n-dropdown', defineComponent({ setup(_, { slots }) { return () => h('div', slots.default?.()) } }))
    app.mount(host)
    await flush()

    host.querySelector<HTMLButtonElement>('[aria-label="关闭标签：示例网页"]')!.click()
    await flush()

    expect(state.closeBrowserTab).toHaveBeenCalledWith('tab-1')
  })

  it('新建网页菜单打开时遮挡原生表面并在关闭后释放', async () => {
    const host = document.createElement('div')
    document.body.append(host)
    app = createApp({ render: () => h(WorkspaceTabs) })
    app.component('n-dropdown', defineComponent({
      setup(_, { emit }) {
        const open = ref(false)
        return () => h('button', {
          class: 'add-menu-toggle',
          onClick: () => {
            open.value = !open.value
            emit('update:show', open.value)
          },
        }, '切换菜单')
      },
    }))
    app.mount(host)
    await flush()

    host.querySelector<HTMLButtonElement>('.add-menu-toggle')!.click()
    await flush()
    expect(state.setSurfaceOccluded).toHaveBeenCalledWith('workspace-tabs:add-menu', true)

    host.querySelector<HTMLButtonElement>('.add-menu-toggle')!.click()
    await flush()
    expect(state.setSurfaceOccluded).toHaveBeenCalledWith('workspace-tabs:add-menu', false)
  })
})
