// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createApp, h, nextTick, type App } from 'vue'
import { createPinia, setActivePinia, type Pinia } from 'pinia'
import type { ConversationTaskDTO } from '@/api'
import { useConversationTasksStore } from '@/stores/conversationTasks'
import Composer from './Composer.vue'

const mocks = vi.hoisted(() => ({
  continueTask: vi.fn(),
  listTasks: vi.fn(),
  listPresets: vi.fn(),
  messageWarning: vi.fn(),
}))

vi.mock('naive-ui', async (importOriginal) => ({
  ...await importOriginal<typeof import('naive-ui')>(),
  useMessage: () => ({ warning: mocks.messageWarning }),
}))

vi.mock('@/api', () => ({
  ConfigService: { ListPresets: mocks.listPresets },
  SkillService: { ListSkills: vi.fn().mockResolvedValue([]) },
  ChatService: {
    ListConversationTasks: mocks.listTasks,
    DiscardAttachment: vi.fn(),
  },
}))
vi.mock('@/stores/config', () => ({
  useConfigStore: () => ({
    defaultModelRef: 'p::m',
    availableModels: () => [{ ref: 'p::m', label: '模型 M' }],
  }),
}))
vi.mock('@/stores/conversation', () => ({
  useConversationStore: () => ({
    activeId: 'c',
    fullAccessConfirming: false,
    continueTask: mocks.continueTask,
    setConversationPreset: vi.fn(),
    prepareFullAccess: vi.fn(),
    confirmFullAccess: vi.fn(),
    sendWithFullAccessSession: vi.fn(),
  }),
}))
vi.mock('@/stores/fullAccess', () => ({
  useFullAccessStore: () => ({
    available: false,
    checking: false,
    availability: { message: '完全访问暂不可用测试' },
    sessionFor: () => undefined,
    refreshAvailability: vi.fn(),
    refresh: vi.fn(),
  }),
}))
vi.mock('@/stores/workspace', async () => {
  const { reactive } = await import('vue')
  const state = reactive({
    composerDraft: '',
    attachments: [] as unknown[],
    pastedTexts: [] as Array<{ id: number; text: string }>,
  })
  return {
    __testState: state,
    useWorkspaceStore: () => ({
      state,
      stateKey: 'c',
      open: false,
      setComposerDraft: (value: string) => { state.composerDraft = value },
      clearComposerDraft: () => true,
      toggle: vi.fn(),
    }),
  }
})
vi.mock('@/composables/useSettingsDialog', () => ({ useSettingsDialog: () => ({ open: vi.fn() }) }))
vi.mock('./Icon.vue', () => ({ default: () => null }))
vi.mock('./ModelPicker.vue', () => ({ default: () => null }))
vi.mock('./AttachmentCard.vue', () => ({ default: () => null }))
vi.mock('./PlanStatusCard.vue', () => ({ default: () => null }))
vi.mock('./ComposerMenu.vue', async () => {
  const { defineComponent, h } = await import('vue')
  return {
    default: defineComponent({
      props: { items: { type: Array, default: () => [] }, title: String },
      emits: ['select', 'open'],
      setup(props, { emit }) {
        return () => h('div', { 'data-menu-title': props.title }, [
          ...(props.items as Array<{ key: string; label: string; disabled?: boolean }>).map((item) =>
            h('button', {
              'data-key': item.key,
              disabled: item.disabled,
              onClick: () => emit('select', item.key),
            }, item.label)),
        ])
      },
    }),
  }
})

async function workspaceModuleState() {
  const mod = await import('@/stores/workspace') as unknown as {
    __testState: { composerDraft: string; attachments: unknown[]; pastedTexts: Array<{ id: number; text: string }> }
  }
  return mod.__testState
}

function makeTask(revision = 1, allowedActions: string[] = ['continue', 'supplement']): ConversationTaskDTO {
  return {
    id: 'task-1', conversationId: 'c', title: '修复失败', objective: '修复',
    completionCriteria: '', source: 'chat', status: 'ready', stopReason: '', revision,
    activeRunId: '', lastRunId: 'run-1', planId: '', goalId: '', checkpointSummary: '',
    progress: { total: 1, completed: 0, inProgress: 0, pending: 1, needsReview: 0 },
    recovery: {
      kind: 'inspect_failure', reasonCode: 'operation_failed_repeated', primaryAction: 'view_run',
      secondaryActions: [], allowedActions,
    },
    workItems: [], operations: [],
  } as unknown as ConversationTaskDTO
}

let app: App | undefined
let host: HTMLDivElement
let pinia: Pinia

async function flush(): Promise<void> {
  for (let i = 0; i < 4; i++) {
    await Promise.resolve()
    await nextTick()
  }
}

async function mountComposer(): Promise<ReturnType<typeof useConversationTasksStore>> {
  pinia = createPinia()
  setActivePinia(pinia)
  const tasks = useConversationTasksStore(pinia)
  app = createApp({
    render: () => h(Composer, {
      sending: false, stopping: false, canSend: true, conversationId: 'c', workspaceBound: true,
    }),
  })
  app.use(pinia)
  app.component('NPopover', (_, { slots }) => h('div', [slots.trigger?.(), slots.default?.()]))
  app.component('NInput', (_, { attrs, slots }) => h('div', null, [h('textarea', {
    value: attrs.value,
    placeholder: attrs.placeholder,
    disabled: attrs.disabled,
    onInput: (event: Event) => {
      const emitValue = attrs['onUpdate:value'] as ((value: string) => void) | undefined
      emitValue?.((event.target as HTMLTextAreaElement).value)
    },
    onKeydown: attrs.onKeydown,
  }), ...(slots.default?.() ?? [])]))
  app.component('NButton', (_, { attrs, slots }) => h('button', attrs, slots.default?.()))
  app.component('NSelect', () => h('select'))
  app.component('NModal', () => null)
  app.mount(host)
  await flush()
  return tasks
}

function buttonsByText(text: string): HTMLButtonElement[] {
  return [...host.querySelectorAll<HTMLButtonElement>('button')].filter((button) => button.textContent?.trim() === text)
}

describe('任务续作输入与刷新治理', () => {
  beforeEach(async () => {
    const state = await workspaceModuleState()
    state.composerDraft = ''
    state.attachments = []
    state.pastedTexts = []
    mocks.continueTask.mockReset().mockResolvedValue({ ok: true })
    mocks.messageWarning.mockReset()
    mocks.listTasks.mockReset().mockResolvedValue([])
    mocks.listPresets.mockReset().mockResolvedValue([{
      id: 'standard', name: '标准', description: '通用', icon: 'layers', capabilities: [],
      permissionMode: 'balanced', entries: ['plan', 'goal', 'compare'], builtin: true, selectable: true, order: 1,
    }])
    host = document.createElement('div')
    document.body.append(host)
  })

  afterEach(() => {
    app?.unmount()
    app = undefined
    host.remove()
    vi.restoreAllMocks()
  })

  it('supplement 使用专用占位文案，有正文时按原补充文本发送', async () => {
    const tasks = await mountComposer()
    const original = makeTask()
    tasks.lists.c = [original]
    tasks.requestResume(original, 'supplement')
    await flush()

    const textarea = host.querySelector('textarea')!
    expect(textarea.getAttribute('placeholder')).toBe('补充执行要求、限制条件或期望结果…')

    textarea.value = '请只改测试文件'
    textarea.dispatchEvent(new Event('input', { bubbles: true }))
    await flush()
    textarea.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }))
    await flush()

    expect(mocks.continueTask).toHaveBeenCalledTimes(1)
    expect(mocks.continueTask.mock.calls[0][1]).toMatchObject({ content: '请只改测试文件', action: 'supplement' })
  })

  it('supplement 空输入通过弹出提示拦截发送并给出固定中文提示，不伪造「继续」', async () => {
    const tasks = await mountComposer()
    const original = makeTask()
    tasks.lists.c = [original]
    tasks.requestResume(original, 'supplement')
    await flush()

    const sendButton = buttonsByText('补充信息')[0]
    expect(sendButton).toBeTruthy()
    sendButton.click()
    await flush()

    expect(mocks.continueTask).not.toHaveBeenCalled()
    expect(mocks.messageWarning).toHaveBeenCalledExactlyOnceWith('请输入补充信息后再发送。')
    expect(host.textContent).not.toContain('请输入补充信息后再发送。')
    expect(host.textContent).not.toContain('任务状态已更新，刷新后再继续。')
  })

  it('过期目标只保留一个「刷新任务」入口，底部圆形发送禁用且提示为温和说明', async () => {
    const tasks = await mountComposer()
    const current = makeTask(2)
    tasks.lists.c = [current]
    tasks.requestResume(makeTask(1), 'continue')
    await flush()

    expect(buttonsByText('刷新任务')).toHaveLength(1)
    expect(buttonsByText('刷新任务')[0].closest('.composer-task')).not.toBeNull()
    const bottomSend = host.querySelector<HTMLButtonElement>('.composer-foot .send-btn')
    expect(bottomSend?.disabled).toBe(true)
    expect(host.textContent).toContain('任务状态已更新，请刷新后继续。')
    const hint = [...host.querySelectorAll('.composer-hint')].find((el) => el.textContent?.includes('任务状态已更新'))
    expect(hint?.classList.contains('full-access-error')).toBe(false)
    expect(hint?.getAttribute('role')).not.toBe('alert')
    expect(mocks.continueTask).not.toHaveBeenCalled()
  })

  it('刷新后发现原补充动作已不可用：解除关联并提示，不静默改发 continue', async () => {
    const tasks = await mountComposer()
    tasks.lists.c = [makeTask(2, ['continue'])]
    tasks.requestResume(makeTask(1), 'supplement')
    mocks.listTasks.mockResolvedValue([makeTask(2, ['continue'])])
    await flush()

    buttonsByText('刷新任务')[0].click()
    await flush()

    expect(tasks.resumeTarget).toBeNull()
    expect(mocks.continueTask).not.toHaveBeenCalled()
    expect(host.textContent).toContain('任务当前状态已变化，原关联操作已失效，请重新选择操作。')
    expect(buttonsByText('刷新任务')).toHaveLength(0)
  })

  it('刷新后任务已不存在：解除死目标并提示，不再残留刷新按钮', async () => {
    const tasks = await mountComposer()
    tasks.lists.c = [makeTask(2)]
    tasks.requestResume(makeTask(1), 'continue')
    mocks.listTasks.mockResolvedValue([])
    await flush()

    buttonsByText('刷新任务')[0].click()
    await flush()

    expect(tasks.resumeTarget).toBeNull()
    expect(buttonsByText('刷新任务')).toHaveLength(0)
    expect(host.textContent).toContain('未找到该任务，已取消关联')
  })

  it('过期提示不吞掉完全访问错误，两者可同时展示', async () => {
    const tasks = await mountComposer()
    tasks.lists.c = [makeTask(2)]
    tasks.requestResume(makeTask(1), 'continue')
    await flush()

    host.querySelector<HTMLButtonElement>('[data-key="full-access"]')!.click()
    await flush()

    expect(host.textContent).toContain('任务状态已更新，请刷新后继续。')
    expect(host.textContent).toContain('完全访问暂不可用测试')
  })

  it('续作失败刷新任务后不自动弹开页头概览浮层，失败原因留在输入区', async () => {
    const tasks = await mountComposer()
    const openOverview = vi.spyOn(tasks, 'openOverview')
    const original = makeTask()
    tasks.lists.c = [original]
    tasks.requestResume(original, 'supplement')
    const reviewed = { ...makeTask(2), status: 'needs_review' } as ConversationTaskDTO
    mocks.listTasks.mockResolvedValue([reviewed])
    mocks.continueTask.mockRejectedValue(new Error('补充执行被拒绝：基线冲突'))
    await flush()

    const textarea = host.querySelector('textarea')!
    textarea.value = '补充说明'
    textarea.dispatchEvent(new Event('input', { bubbles: true }))
    await flush()
    buttonsByText('补充信息')[0].click()
    await flush()

    expect(openOverview).not.toHaveBeenCalled()
    expect(tasks.overviewRequest).toBeNull()
    expect(host.textContent).toContain('补充执行被拒绝：基线冲突')
  })
})
