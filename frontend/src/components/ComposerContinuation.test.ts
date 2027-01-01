// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createApp, h, nextTick, ref, type App } from 'vue'
import { createPinia, setActivePinia, type Pinia } from 'pinia'
import type { ConversationTaskDTO } from '@/api'
import { useConversationTasksStore } from '@/stores/conversationTasks'
import { useWorkspaceStore } from '@/stores/workspace'
import Composer from './Composer.vue'

const mocks = vi.hoisted(() => ({
  continueTask: vi.fn(),
  listTasks: vi.fn(),
  listPresets: vi.fn(),
  messageWarning: vi.fn(),
  prepareFullAccess: vi.fn(),
  confirmFullAccess: vi.fn(),
  send: vi.fn(),
  submitChatInput: vi.fn(),
  fullAccess: { available: false, availability: { message: '完全访问暂不可用测试' } },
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
    availableModels: () => [{ ref: 'p::m', label: '模型 M', reasoningEfforts: ['low', 'high'], reasoningEffort: 'low' }],
  }),
}))
vi.mock('@/stores/conversation', () => ({
  useConversationStore: () => ({
    activeId: 'c',
    fullAccessConfirming: false,
    continueTask: mocks.continueTask,
    setConversationPreset: vi.fn(),
    prepareFullAccess: mocks.prepareFullAccess,
    confirmFullAccess: mocks.confirmFullAccess,
    sendWithFullAccessSession: vi.fn(),
    submitChatInput: mocks.submitChatInput,
  }),
}))
vi.mock('@/stores/fullAccess', () => ({
  useFullAccessStore: () => ({
    available: mocks.fullAccess.available,
    checking: false,
    availability: mocks.fullAccess.availability,
    sessionFor: () => undefined,
    refreshAvailability: vi.fn(),
    refresh: vi.fn(),
  }),
}))
vi.mock('@/composables/useSettingsDialog', () => ({ useSettingsDialog: () => ({ open: vi.fn() }) }))
vi.mock('./Icon.vue', () => ({ default: () => null }))
vi.mock('./ModelPicker.vue', async () => {
  const { defineComponent, h } = await import('vue')
  return {
    default: defineComponent({
      props: ['effort', 'allowEffort'],
      emits: ['effort', 'select'],
      setup(props, { emit }) {
        return () => h('button', {
          'data-effort': props.effort ?? '',
          onClick: () => emit('effort', 'high'),
        }, props.effort ? `推理等级：${props.effort}` : '推理等级：默认')
      },
    }),
  }
})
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
const composerPlacement = ref('center')
const composerReasoningEffort = ref('')

async function flush(): Promise<void> {
  for (let i = 0; i < 4; i++) {
    await Promise.resolve()
    await nextTick()
  }
}

async function mountComposer(extra: Record<string, unknown> = {}): Promise<ReturnType<typeof useConversationTasksStore>> {
  pinia = createPinia()
  setActivePinia(pinia)
  const tasks = useConversationTasksStore(pinia)
  useWorkspaceStore(pinia).syncConversation('c', '/workspace')
  app = createApp({
    render: () => h(Composer, {
      key: composerPlacement.value,
      sending: false, stopping: false, canSend: true, conversationId: 'c', workspaceBound: true,
      reasoningEffort: composerReasoningEffort.value,
      onUpdateEffort: (value: string) => { composerReasoningEffort.value = value },
      ...extra,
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

function pasteLongText(value: string): void {
  const event = Object.assign(new Event('paste', { bubbles: true, cancelable: true }), {
    clipboardData: { getData: () => value },
  })
  host.querySelector('textarea')!.dispatchEvent(event)
  expect(event.defaultPrevented).toBe(true)
}

describe('任务续作与完全访问发送', () => {
  beforeEach(() => {
    composerPlacement.value = 'center'
    composerReasoningEffort.value = ''
    mocks.send.mockReset()
    mocks.continueTask.mockReset().mockResolvedValue({ ok: true })
    mocks.messageWarning.mockReset()
    mocks.prepareFullAccess.mockReset()
    mocks.confirmFullAccess.mockReset()
    mocks.fullAccess.available = false
    mocks.fullAccess.availability = { message: '完全访问暂不可用测试' }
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
    document.body.querySelectorAll('[data-composer-busy]').forEach(dialog => dialog.remove())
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

  it('普通任务续作保留附件并把有序 ID 传入请求', async () => {
    const pinia = createPinia()
    setActivePinia(pinia)
    const tasks = useConversationTasksStore(pinia)
    useWorkspaceStore(pinia).syncConversation('c', '/workspace')
    useWorkspaceStore(pinia).state.attachments = [{
      key: 1, name: 'notes.txt', size: 3,
      info: { id: 'attachment-1', name: 'notes.txt', mediaType: 'text/plain', size: 3, width: 0, height: 0, delivery: 'inline' },
    }]
    const original = makeTask()
    tasks.lists.c = [original]
    tasks.requestResume(original, 'supplement')
    app = createApp({ render: () => h(Composer, { sending: false, stopping: false, canSend: true, conversationId: 'c', workspaceBound: true }) })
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
    expect(host.textContent).not.toContain('附件仅用于普通对话')
    const textarea = host.querySelector('textarea')!
    textarea.value = '请结合附件继续'
    textarea.dispatchEvent(new Event('input', { bubbles: true }))
    await flush()
    buttonsByText('补充信息')[0].click()
    await flush()
    expect(mocks.continueTask).toHaveBeenCalledTimes(1)
    expect(mocks.continueTask.mock.calls[0][1]).toMatchObject({ action: 'supplement', attachmentIds: ['attachment-1'] })
  })

  it('续作发送成功后清空输入框并解除任务关联', async () => {
    const tasks = await mountComposer()
    const original = makeTask()
    tasks.lists.c = [original]
    tasks.requestResume(original, 'supplement')
    await flush()

    const textarea = host.querySelector('textarea')!
    textarea.value = '验收通过'
    textarea.dispatchEvent(new Event('input', { bubbles: true }))
    await flush()
    buttonsByText('补充信息')[0].click()
    await flush()

    expect(mocks.continueTask).toHaveBeenCalledTimes(1)
    expect(textarea.value).toBe('')
    expect(tasks.resumeTarget).toBeNull()
    expect(host.querySelector('.composer-task')).toBeNull()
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

  it('过期目标在任务上下文条内显示警告，只保留一个「刷新任务」入口，底部圆形发送禁用', async () => {
    const tasks = await mountComposer()
    const current = makeTask(2)
    tasks.lists.c = [current]
    tasks.requestResume(makeTask(1), 'continue')
    await flush()

    expect(buttonsByText('刷新任务')).toHaveLength(1)
    const bar = host.querySelector('.composer-task')
    expect(buttonsByText('刷新任务')[0].closest('.composer-task')).toBe(bar)
    expect(bar?.classList.contains('is-stale')).toBe(true)
    const stale = bar?.querySelector('.task-target-stale')
    expect(stale?.textContent).toContain('任务状态已更新')
    expect(stale?.getAttribute('role')).toBe('status')
    const bottomSend = host.querySelector<HTMLButtonElement>('.composer-foot .send-btn')
    expect(bottomSend?.disabled).toBe(true)
    expect(host.querySelector('.composer-notices')).toBeNull()
    expect(host.querySelector('.composer-feedback-stack')).toBeNull()
    expect(mocks.continueTask).not.toHaveBeenCalled()
  })

  it('完全访问准备期间显示居中弹窗，不占用输入卡或底栏', async () => {
    mocks.fullAccess.available = true
    mocks.fullAccess.availability = { message: '' }
    mocks.prepareFullAccess.mockReturnValue(new Promise(() => {}))
    await mountComposer()

    host.querySelector<HTMLButtonElement>('[data-key="full-access"]')!.click()
    await flush()

    const textarea = host.querySelector('textarea')!
    textarea.value = '整理项目'
    textarea.dispatchEvent(new Event('input', { bubbles: true }))
    await flush()
    host.querySelector<HTMLButtonElement>('.composer-foot .send-btn')!.click()
    await flush()

    expect(mocks.prepareFullAccess).toHaveBeenCalledTimes(1)
    const dialog = document.body.querySelector('[data-composer-busy]')
    expect(dialog?.textContent).toContain('正在准备…')
    expect(dialog?.querySelector('[role="dialog"]')?.getAttribute('aria-modal')).toBe('true')
    expect(host.querySelector('.composer-notices')).toBeNull()
    expect(host.querySelector('.composer-card')?.textContent).not.toContain('正在准备…')
  })

  it.each([
    { name: '新输入框没有新增草稿', addDraft: false },
    { name: '新输入框粘贴了相同的长文本并填写新正文', addDraft: true },
  ])('首次完全访问发送在输入框重挂载后只清理本次草稿：$name', async ({ addDraft }) => {
    const pending = Promise.withResolvers<{ runId: string }>()
    mocks.fullAccess.available = true
    mocks.prepareFullAccess.mockResolvedValue({ id: 'preview-1', conversationId: 'c' })
    mocks.confirmFullAccess.mockReturnValue(pending.promise)
    await mountComposer()

    const longText = '第一行日志\n'.repeat(100).trimEnd()
    pasteLongText(longText)
    const originalInput = host.querySelector('textarea')!
    originalInput.value = '请分析日志'
    originalInput.dispatchEvent(new Event('input', { bubbles: true }))
    host.querySelector<HTMLButtonElement>('[data-key="full-access"]')!.click()
    await flush()
    host.querySelector<HTMLButtonElement>('.composer-foot .send-btn')!.click()
    await flush()
    expect(mocks.prepareFullAccess).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({
      content: `${longText}\n\n请分析日志`,
    }))
    expect(mocks.confirmFullAccess).toHaveBeenCalledExactlyOnceWith('c', 'preview-1')

    composerPlacement.value = 'docked'
    await flush()
    const dockedInput = host.querySelector('textarea')!
    expect(dockedInput).not.toBe(originalInput)
    expect(dockedInput.value).toBe('请分析日志')
    if (addDraft) {
      pasteLongText(longText)
      dockedInput.value = '下一条消息'
      dockedInput.dispatchEvent(new Event('input', { bubbles: true }))
    }
    await flush()
    const cardsBeforeReceipt = host.querySelectorAll('.pasted-text-card')
    expect(cardsBeforeReceipt).toHaveLength(addDraft ? 2 : 1)

    pending.resolve({ runId: 'run-1' })
    await flush()

    const remainingCards = host.querySelectorAll('.pasted-text-card')
    expect(remainingCards).toHaveLength(addDraft ? 1 : 0)
    if (addDraft) expect(remainingCards[0]).toBe(cardsBeforeReceipt[1])
    expect(dockedInput.value).toBe(addDraft ? '下一条消息' : '')
  })

  it('取消完全访问确认不清理待发送长文本', async () => {
    mocks.fullAccess.available = true
    mocks.prepareFullAccess.mockResolvedValue({ id: 'preview-1', conversationId: 'c' })
    mocks.confirmFullAccess.mockResolvedValue(null)
    await mountComposer()

    pasteLongText('未发送的日志\n'.repeat(100))
    host.querySelector<HTMLButtonElement>('[data-key="full-access"]')!.click()
    await flush()
    host.querySelector<HTMLButtonElement>('.composer-foot .send-btn')!.click()
    await flush()

    expect(mocks.confirmFullAccess).toHaveBeenCalledExactlyOnceWith('c', 'preview-1')
    expect(host.querySelectorAll('.pasted-text-card')).toHaveLength(1)
  })

  it('目标启动推导期间显示居中弹窗说明状态', async () => {
    await mountComposer({ goalStarting: true })
    await flush()

    const dialog = document.body.querySelector('[data-composer-busy]')
    expect(dialog?.textContent).toContain('正在推导完成标准…')
    expect(dialog?.querySelector('[role="dialog"]')?.getAttribute('aria-modal')).toBe('true')
    expect(host.querySelector('.composer-card')?.textContent).not.toContain('正在推导完成标准…')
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

  it('任务过期警告留在任务条，完全访问错误进入输入卡提示条，两者可同时展示', async () => {
    const tasks = await mountComposer()
    tasks.lists.c = [makeTask(2)]
    tasks.requestResume(makeTask(1), 'continue')
    await flush()

    host.querySelector<HTMLButtonElement>('[data-key="full-access"]')!.click()
    await flush()

    expect(host.querySelector('.composer-task .task-target-stale')?.textContent).toContain('任务状态已更新')
    const notice = host.querySelector('[data-notice-id="full-access-error"]')
    expect(notice?.textContent).toContain('完全访问暂不可用测试')
    expect(notice?.closest('.composer-notices')).not.toBeNull()
    expect(notice?.closest('.composer-card')).not.toBeNull()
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

  it('推理等级在输入框重挂载后保留并用于发送', async () => {
    mocks.submitChatInput.mockReset().mockResolvedValue({ ok: true, disposition: 'started', runId: 'r1', assistantMessageId: 'm1' })
    await mountComposer({ onSend: mocks.send })
    const effortButton = host.querySelector<HTMLButtonElement>('[data-effort]')!
    effortButton.click()
    await flush()
    expect(composerReasoningEffort.value).toBe('high')

    composerPlacement.value = 'docked'
    await flush()
    const remountedEffortButton = host.querySelector<HTMLButtonElement>('[data-effort]')!
    expect(remountedEffortButton).not.toBe(effortButton)
    expect(remountedEffortButton.dataset.effort).toBe('high')

    const textarea = host.querySelector('textarea')!
    textarea.value = '测试思考强度'
    textarea.dispatchEvent(new Event('input', { bubbles: true }))
    await flush()
    host.querySelector<HTMLButtonElement>('.composer-foot .send-btn')!.click()
    await flush()

    expect(mocks.submitChatInput).toHaveBeenCalledTimes(1)
    expect(mocks.submitChatInput.mock.calls[0][0]).toMatchObject({
      content: '测试思考强度', modelRef: 'p::m', presetId: 'standard', reasoningEffort: 'high', delivery: 'auto',
    })
  })
})
