// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createApp, h, nextTick, ref, type App } from 'vue'
import Composer from './Composer.vue'

const mocks = vi.hoisted(() => ({
  listPresets: vi.fn(),
  setConversationPreset: vi.fn(),
  refreshAvailability: vi.fn(),
  fullAccess: {
    available: false,
    checking: false,
    availability: null as { message?: string } | null,
    sessionFor: () => undefined,
  },
}))

vi.mock('naive-ui', async (importOriginal) => ({
  ...await importOriginal<typeof import('naive-ui')>(),
  useMessage: () => ({ warning: vi.fn() }),
}))
vi.mock('@/api', () => ({
  ConfigService: { ListPresets: mocks.listPresets },
  ChatService: {},
  SkillService: {},
}))
vi.mock('@/stores/config', () => ({
  useConfigStore: () => ({ defaultModelRef: '', availableModels: () => [] }),
}))
vi.mock('@/stores/conversation', () => ({
  useConversationStore: () => ({
    activeId: 'c',
    fullAccessConfirming: false,
    setConversationPreset: mocks.setConversationPreset,
  }),
}))
vi.mock('@/stores/conversationTasks', () => ({ useConversationTasksStore: () => ({}) }))
vi.mock('@/stores/fullAccess', () => ({
  useFullAccessStore: () => ({
    ...mocks.fullAccess,
    refreshAvailability: mocks.refreshAvailability,
  }),
}))
vi.mock('@/stores/gitContext', () => ({
  useGitContextStore: () => ({
    snapshot: null,
    notice: null,
    setScope: vi.fn(),
    setRunning: vi.fn(),
    startListening: vi.fn(),
    stopListening: vi.fn(),
  }),
  gitBranchLabel: () => '',
  gitBranchTitle: () => '',
}))
vi.mock('@/stores/workspace', () => ({
  useWorkspaceStore: () => ({
    state: { composerDraft: '', attachments: [], pastedTexts: [], stateKey: 'c', open: false },
    setComposerDraft: vi.fn(),
    clearComposerDraft: vi.fn(),
    toggle: vi.fn(),
  }),
}))
vi.mock('@/composables/useSettingsDialog', () => ({ useSettingsDialog: () => ({ open: vi.fn() }) }))
vi.mock('@/composables/useTaskContinuation', async () => {
  const { ref } = await import('vue')
  return {
    useTaskContinuation: () => ({
      target: ref(null), targetTask: ref(null), stale: ref(false),
      clearTarget: vi.fn(), reselectTarget: vi.fn(),
    }),
  }
})
vi.mock('./Icon.vue', () => ({ default: () => null }))
vi.mock('./ModelPicker.vue', () => ({ default: () => null }))
vi.mock('./AttachmentCard.vue', () => ({ default: () => null }))
vi.mock('./PlanStatusCard.vue', () => ({ default: () => null }))
vi.mock('./ChatQueueBar.vue', () => ({ default: () => null }))
vi.mock('./ComposerMenu.vue', async () => {
  const { defineComponent, h } = await import('vue')
  return {
    default: defineComponent({
      props: { items: { type: Array, default: () => [] }, title: String },
      emits: ['select', 'open'],
      setup(props, { emit }) {
        return () => h('div', { 'data-menu-title': props.title }, [
          ...(props.items as Array<{ key: string; label: string; desc?: string; disabled?: boolean }>).map((item) =>
            h('button', {
              'data-key': item.key,
              disabled: item.disabled,
              onClick: () => emit('select', item.key),
            }, item.desc ? `${item.label}：${item.desc}` : item.label)),
          h('button', { 'data-open': true, onClick: () => emit('open') }, 'open'),
        ])
      },
    }),
  }
})

const presets = [
  {
    id: 'standard', name: '标准', description: '通用能力', icon: 'layers', capabilities: [],
    permissionMode: 'balanced', entries: ['plan', 'goal', 'compare'], builtin: true, selectable: true, order: 1,
  },
  {
    id: 'plan', name: '计划', description: '只读规划', icon: 'clipboard-list', capabilities: [],
    permissionMode: 'strict', entries: [], builtin: true, selectable: true, order: 3,
  },
  {
    id: 'chat', name: '纯对话', description: '仅文字回答', icon: 'message', capabilities: [],
    permissionMode: 'strict', entries: ['compare'], builtin: true, selectable: true, order: 2,
  },
]

let app: App | undefined
let host: HTMLDivElement

async function flush(): Promise<void> {
  await Promise.resolve()
  await nextTick()
  await Promise.resolve()
  await nextTick()
}

async function mountComposer(): Promise<void> {
  const activePresetId = ref('standard')
  mocks.setConversationPreset.mockImplementation(async (id: string) => {
    activePresetId.value = id
  })
  app = createApp({
    render: () => h(Composer, {
      sending: false, stopping: false, canSend: true, conversationId: 'c', workspaceBound: true,
      activePresetId: activePresetId.value,
    }),
  })
  app.component('NPopover', (_, { slots }) => h('div', [slots.trigger?.(), slots.default?.()]))
  app.component('NInput', (_, { attrs }) => h('textarea', { placeholder: attrs.placeholder, disabled: attrs.disabled }))
  app.component('NButton', (_, { attrs, slots }) => h('button', attrs, slots.default?.()))
  app.component('NSelect', () => h('select'))
  app.component('NModal', () => h('div'))
  app.mount(host)
  await flush()
}

async function selectPreset(id: string): Promise<void> {
  const button = host.querySelector<HTMLButtonElement>(`[data-key="${id}"]`)
  expect(button).not.toBeNull()
  button!.click()
  await flush()
}

beforeEach(() => {
  mocks.listPresets.mockResolvedValue(presets)
  mocks.setConversationPreset.mockResolvedValue(undefined)
  mocks.refreshAvailability.mockResolvedValue(undefined)
  mocks.fullAccess.available = false
  mocks.fullAccess.checking = false
  mocks.fullAccess.availability = null
  host = document.createElement('div')
  document.body.append(host)
})

afterEach(() => {
  app?.unmount()
  app = undefined
  host.remove()
  vi.clearAllMocks()
})

describe('完全访问可用性反馈', () => {
  it('不可用时保留入口，点击后显示简短原因', async () => {
    mocks.fullAccess.availability = { message: '完全访问暂不可用' }
    await mountComposer()
    const item = host.querySelector<HTMLButtonElement>('[data-key="full-access"]')
    expect(item).not.toBeNull()
    expect(item?.disabled).toBe(false)
    expect(item?.textContent).toContain('完全访问暂不可用')
    item!.click()
    await flush()
    expect(host.textContent).toContain('完全访问暂不可用')
  })

  it('计划模式不可用时显示入口原因', async () => {
    mocks.fullAccess.available = true
    mocks.fullAccess.availability = { message: '' }
    await mountComposer()
    await selectPreset('plan')

    const item = host.querySelector<HTMLButtonElement>('[data-key="full-access"]')
    expect(item?.disabled).toBe(true)
    expect(item?.textContent).toContain('当前任务入口不可用')
  })

  it('纯对话预设隐藏审批与完全访问入口', async () => {
    mocks.fullAccess.available = true
    mocks.fullAccess.availability = { message: '' }
    await mountComposer()
    await selectPreset('chat')

    expect(host.querySelector('[data-key="full-access"]')).toBeNull()
    expect(host.querySelector('[data-key="balanced"]')).toBeNull()
    expect(host.querySelector('[data-key="auto"]')).toBeNull()
  })

  it('打开审批菜单时主动重试可用性探测', async () => {
    await mountComposer()
    host.querySelector<HTMLButtonElement>('[data-menu-title^="需批准"] [data-open]')?.click()
    await flush()
    expect(mocks.refreshAvailability).toHaveBeenCalledTimes(1)
  })
})

describe('能力预设切换反馈', () => {
  it('成功切换后不重复显示已应用提示', async () => {
    await mountComposer()
    await selectPreset('chat')

    expect(mocks.setConversationPreset).toHaveBeenCalledWith('chat')
    expect(host.textContent).not.toContain('已应用')
    expect(host.querySelector('.composer-hint[role="status"]')).toBeNull()
  })

  it('切换到纯对话并退出计划时不显示已切换提示', async () => {
    await mountComposer()
    await selectPreset('plan')
    expect(host.querySelector('.composer-action-chip')).not.toBeNull()

    await selectPreset('chat')

    expect(mocks.setConversationPreset).toHaveBeenCalledWith('chat')
    expect(host.querySelector('.composer-action-chip')).toBeNull()
    expect(host.textContent).not.toContain('已切换为')
    expect(host.textContent).not.toContain('已应用')
  })

  it('切换失败仍显示错误提示', async () => {
    mocks.setConversationPreset.mockRejectedValueOnce(new Error('切换失败'))
    await mountComposer()
    await selectPreset('chat')

    expect(host.querySelector('[role="alert"]')?.textContent).toContain('切换失败')
    expect(host.textContent).not.toContain('已应用')
  })
})
