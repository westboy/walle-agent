// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createApp, h, nextTick, type App } from 'vue'
import PresetPanel from './PresetPanel.vue'

const mocks = vi.hoisted(() => ({
  setConversationPreset: vi.fn(),
  success: vi.fn(),
  error: vi.fn(),
}))

vi.mock('naive-ui', () => ({
  useMessage: () => ({ success: mocks.success, error: mocks.error }),
}))
vi.mock('@/stores/conversation', () => ({
  useConversationStore: () => ({
    activeId: 'c',
    activeConversation: { presetId: 'standard' },
    setConversationPreset: mocks.setConversationPreset,
  }),
}))
vi.mock('@/stores/goal', () => ({ useGoalStore: () => ({ goals: [] }) }))
vi.mock('@/stores/plan', () => ({ usePlanStore: () => ({ activePlan: null }) }))
vi.mock('@/composables/usePresetCatalog', async () => {
  const { ref } = await import('vue')
  const presets = [
    {
      id: 'standard', name: '标准', description: '通用能力', icon: 'layers', capabilities: [],
      permissionMode: 'balanced', entries: ['plan', 'goal', 'compare'], builtin: true, selectable: true, order: 1,
    },
    {
      id: 'chat', name: '纯对话', description: '仅文字回答', icon: 'message', capabilities: [],
      permissionMode: 'strict', entries: ['compare'], builtin: true, selectable: true, order: 2,
    },
  ]
  return {
    usePresetCatalog: () => ({
      presets: ref(presets),
      selectablePresets: ref(presets),
      loading: ref(false),
      loadError: ref(''),
      load: vi.fn(),
    }),
  }
})
vi.mock('./Icon.vue', () => ({ default: () => null }))

let app: App | undefined
let host: HTMLDivElement

async function flush(): Promise<void> {
  await Promise.resolve()
  await nextTick()
  await Promise.resolve()
  await nextTick()
}

async function mountPanel(): Promise<void> {
  app = createApp({ render: () => h(PresetPanel) })
  app.component('NButton', (_, { attrs, slots }) => h('button', attrs, slots.default?.()))
  app.mount(host)
  await flush()
}

async function applyChatPreset(): Promise<void> {
  const button = Array.from(host.querySelectorAll<HTMLButtonElement>('button'))
    .find((item) => item.textContent?.includes('使用此预设'))
  expect(button).toBeDefined()
  button!.click()
  await flush()
}

beforeEach(() => {
  mocks.setConversationPreset.mockResolvedValue(undefined)
  host = document.createElement('div')
  document.body.append(host)
})

afterEach(() => {
  app?.unmount()
  app = undefined
  host.remove()
  vi.clearAllMocks()
})

describe('能力预设设置页反馈', () => {
  it('切换成功后不再重复提示已应用', async () => {
    await mountPanel()
    await applyChatPreset()

    expect(mocks.setConversationPreset).toHaveBeenCalledWith('chat')
    expect(mocks.success).not.toHaveBeenCalled()
    expect(mocks.error).not.toHaveBeenCalled()
  })

  it('切换失败仍展示错误', async () => {
    mocks.setConversationPreset.mockRejectedValueOnce(new Error('切换失败'))
    await mountPanel()
    await applyChatPreset()

    expect(mocks.success).not.toHaveBeenCalled()
    expect(mocks.error).toHaveBeenCalledWith('应用能力预设失败：切换失败')
  })
})
