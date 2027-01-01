// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createApp, h, nextTick, type App } from 'vue'
import { createPinia, setActivePinia, type Pinia } from 'pinia'
import Composer from './Composer.vue'
import { useWorkspaceStore } from '@/stores/workspace'

const mocks = vi.hoisted(() => ({
  submitChatInput: vi.fn(),
  listPresets: vi.fn(),
  messageWarning: vi.fn(),
}))

vi.mock('naive-ui', async (importOriginal) => ({
  ...await importOriginal<typeof import('naive-ui')>(),
  useMessage: () => ({ warning: mocks.messageWarning, error: mocks.messageWarning }),
}))
vi.mock('@/api', () => ({
  ConfigService: { ListPresets: mocks.listPresets },
  SkillService: { ListSkills: vi.fn().mockResolvedValue([]) },
  ChatService: { GetChatQueue: vi.fn().mockResolvedValue(null), DiscardAttachment: vi.fn() },
}))
vi.mock('@/stores/config', () => ({
  useConfigStore: () => ({ defaultModelRef: 'p::m', availableModels: () => [{ ref: 'p::m', label: '模型 M', reasoningEfforts: [] }] }),
}))
vi.mock('@/stores/conversation', () => ({
  useConversationStore: () => ({
    activeId: 'c', foregroundRunId: 'run-1', fullAccessConfirming: false,
    setConversationPreset: vi.fn(), submitChatInput: mocks.submitChatInput,
  }),
}))
vi.mock('@/stores/fullAccess', () => ({
  useFullAccessStore: () => ({ available: false, availability: {}, sessionFor: () => undefined, refreshAvailability: vi.fn(), refresh: vi.fn() }),
}))
vi.mock('@/stores/gitContext', () => ({
  useGitContextStore: () => ({ snapshot: null, notice: null, setScope: vi.fn(), setRunning: vi.fn(), startListening: vi.fn(), stopListening: vi.fn() }),
  gitBranchLabel: () => '', gitBranchTitle: () => '',
}))
vi.mock('@/composables/useTaskContinuation', async () => {
  const { ref: r } = await import('vue')
  return { useTaskContinuation: () => ({ target: r(null), targetTask: r(null), stale: r(false), clearTarget: vi.fn(), reselectTarget: vi.fn() }) }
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
        return () => h('div', [
          ...(props.items as Array<{ key: string; label: string; disabled?: boolean }>).map((item) =>
            h('button', { 'data-key': item.key, disabled: item.disabled, onClick: () => emit('select', item.key) }, item.label)),
        ])
      },
    }),
  }
})
vi.mock('./ComposerNotices.vue', () => ({ default: () => null }))

let app: App | null = null
let pinia: Pinia

async function flush() {
  for (let i = 0; i < 5; i++) { await Promise.resolve(); await nextTick() }
}

async function mountBusyComposer(sending = true, extra: Record<string, unknown> = {}) {
  pinia = createPinia()
  setActivePinia(pinia)
  useWorkspaceStore(pinia).syncConversation('c', '/workspace')
  const host = document.createElement('div')
  document.body.appendChild(host)
  app = createApp({ render: () => h(Composer, { sending, stopping: false, canSend: true, conversationId: 'c', workspaceBound: true, ...extra }) })
  app.use(pinia)
  app.component('NPopover', (_, { slots }) => h('div', [slots.trigger?.()]))
  app.component('NInput', (_, { attrs }) => h('textarea', {
    value: attrs.value, placeholder: attrs.placeholder, disabled: attrs.disabled,
    onInput: (event: Event) => (attrs['onUpdate:value'] as (v: string) => void)?.((event.target as HTMLTextAreaElement).value),
    onKeydown: attrs.onKeydown,
  }))
  app.component('NButton', (_, { attrs, slots }) => h('button', attrs, [attrs.icon as string, slots.default?.(), slots.icon?.()]))
  app.component('NSelect', () => h('select'))
  app.component('NModal', () => null)
  app.mount(host)
  await flush()
  return host
}

describe('Composer queue interactions', () => {
  beforeEach(() => {
    document.body.innerHTML = ''
    vi.clearAllMocks()
    mocks.listPresets.mockResolvedValue([{ id: 'standard', name: '标准', permissionMode: 'balanced', entries: [], builtin: true, selectable: true }])
  })
  afterEach(() => { app?.unmount(); app = null })

  it('运行中空文本只显示停止按钮，有内容切换为发送按钮并排队', async () => {
    mocks.submitChatInput.mockResolvedValue({ ok: true, disposition: 'queued', itemId: 'q1' })
    const host = await mountBusyComposer(true)
    const textarea = host.querySelector<HTMLTextAreaElement>('textarea')!
    expect(textarea.disabled).toBe(false)
    expect(textarea.getAttribute('placeholder')).toBe('Enter 排队发送，Cmd/Ctrl+Enter 立即发送')

    // 空文本：底栏严格两列（左侧选项 + 右侧唯一按钮），唯一按钮是停止。
    const foot = host.querySelector('.composer-foot')!
    expect(foot.children).toHaveLength(2)
    expect(foot.children[1].classList.contains('stop-btn')).toBe(true)
    expect(foot.querySelectorAll('button.stop-btn')).toHaveLength(1)
    expect(foot.querySelectorAll('button[aria-label="发送"]')).toHaveLength(0)

    // 输入内容后：停止按钮消失，同一个位置变成发送按钮。
    textarea.value = '排在下一条'
    textarea.dispatchEvent(new Event('input', { bubbles: true }))
    await flush()
    expect(foot.children).toHaveLength(2)
    const sendButton = foot.children[1] as HTMLButtonElement
    expect(foot.querySelector('.stop-btn')).toBeNull()
    expect(sendButton.getAttribute('aria-label')).toBe('发送')
    expect(sendButton.disabled).toBe(false)

    // 点击发送按钮即提交到队列（auto）。
    sendButton.click()
    await flush()
    expect(mocks.submitChatInput).toHaveBeenCalledTimes(1)
    expect(mocks.submitChatInput.mock.calls[0][0]).toMatchObject({ conversationId: 'c', delivery: 'auto', content: '排在下一条' })
    expect(useWorkspaceStore().state.composerDraft).toBe('')

    // 再输入内容按 Enter 同样进入队列。
    textarea.value = '第二条排队'
    textarea.dispatchEvent(new Event('input', { bubbles: true }))
    await flush()
    textarea.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }))
    await flush()
    expect(mocks.submitChatInput).toHaveBeenCalledTimes(2)
    expect(mocks.submitChatInput.mock.calls[1][0]).toMatchObject({ delivery: 'auto', content: '第二条排队' })
  })

  it('点击空文本时的停止按钮触发取消当前生成', async () => {
    const host = await mountBusyComposer(true)
    const stop = host.querySelector<HTMLButtonElement>('.stop-btn')!
    stop.click()
    await flush()
    expect(mocks.submitChatInput).not.toHaveBeenCalled()
  })

  it('运行中 Ctrl+Enter 与 Cmd+Enter 触发立即发送并携带目标 Run ID', async () => {
    mocks.submitChatInput.mockResolvedValue({ ok: true, disposition: 'queued', itemId: 's1' })
    const host = await mountBusyComposer(true)
    const textarea = host.querySelector<HTMLTextAreaElement>('textarea')!

    // 空文本按 Ctrl+Enter 不发起空插话。
    textarea.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', ctrlKey: true, bubbles: true }))
    await flush()
    expect(mocks.submitChatInput).not.toHaveBeenCalled()

    textarea.value = '先别改这里，改另一处'
    textarea.dispatchEvent(new Event('input', { bubbles: true }))
    await flush()
    textarea.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', ctrlKey: true, bubbles: true }))
    await flush()
    expect(mocks.submitChatInput).toHaveBeenCalledTimes(1)
    expect(mocks.submitChatInput.mock.calls[0][0]).toMatchObject({ delivery: 'steer', expectedActiveRunId: 'run-1', content: '先别改这里，改另一处' })

    textarea.value = '再补充一句'
    textarea.dispatchEvent(new Event('input', { bubbles: true }))
    await flush()
    textarea.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', metaKey: true, bubbles: true }))
    await flush()
    expect(mocks.submitChatInput).toHaveBeenCalledTimes(2)
    expect(mocks.submitChatInput.mock.calls[1][0]).toMatchObject({ delivery: 'steer', content: '再补充一句' })
  })

  it('IME 组合输入期间 Enter 不提交；Shift+Enter 换行不提交', async () => {
    const host = await mountBusyComposer(true)
    const textarea = host.querySelector<HTMLTextAreaElement>('textarea')!
    textarea.value = '拼音尚未上屏'
    textarea.dispatchEvent(new Event('input', { bubbles: true }))
    await flush()
    const ime = new KeyboardEvent('keydown', { key: 'Enter', bubbles: true })
    Object.defineProperty(ime, 'isComposing', { value: true })
    textarea.dispatchEvent(ime)
    textarea.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', shiftKey: true, bubbles: true }))
    await flush()
    expect(mocks.submitChatInput).not.toHaveBeenCalled()
  })

  it('提交回执迟到时只消费提交时快照，不清除用户后续输入', async () => {
    let resolveSubmit!: (value: unknown) => void
    mocks.submitChatInput.mockImplementationOnce(() => new Promise((resolve) => { resolveSubmit = resolve }))
    const host = await mountBusyComposer(true)
    const textarea = host.querySelector<HTMLTextAreaElement>('textarea')!
    textarea.value = '第一次提交的队列内容'
    textarea.dispatchEvent(new Event('input', { bubbles: true }))
    await flush()
    textarea.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }))
    await flush()

    textarea.value = '等待回执时继续写的新内容'
    textarea.dispatchEvent(new Event('input', { bubbles: true }))
    await flush()
    resolveSubmit({ ok: true, disposition: 'queued', itemId: 'q-late' })
    await flush()

    expect(useWorkspaceStore().state.composerDraft).toBe('等待回执时继续写的新内容')
  })

  it('队列拒绝提交时不消费草稿并显示中文原因', async () => {
    mocks.submitChatInput.mockResolvedValue({ ok: false, errorCode: 'queue_full', message: '当前对话待执行消息已达上限，请先处理部分消息。' })
    const host = await mountBusyComposer(true)
    const textarea = host.querySelector<HTMLTextAreaElement>('textarea')!
    textarea.value = '超出上限的消息'
    textarea.dispatchEvent(new Event('input', { bubbles: true }))
    await flush()
    textarea.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }))
    await flush()
    expect(useWorkspaceStore().state.composerDraft).toBe('超出上限的消息')
    expect(host.querySelector('[role="alert"]')?.textContent).toContain('已达上限')
  })

  it.each([
    { name: '计划模式', props: { activePlan: { id: 'plan-1', status: 'draft', currentVersion: 1, versions: [], runs: [], generationRunId: '', revision: 1, createdAt: '', updatedAt: '', conversationId: 'c', projectId: '' } } },
    { name: '目标运行', props: { goalRunning: true } },
  ])('$name 禁用普通队列入口，按键和点击都不调用 SubmitChatInput', async ({ props }) => {
    const host = await mountBusyComposer(true, props)
    const textarea = host.querySelector<HTMLTextAreaElement>('textarea')!
    textarea.value = '特殊模式输入'
    textarea.dispatchEvent(new Event('input', { bubbles: true }))
    await flush()
    textarea.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }))
    textarea.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', ctrlKey: true, bubbles: true }))
    await flush()
    host.querySelector<HTMLButtonElement>('button[aria-label="发送"]')?.click()
    await flush()
    expect(mocks.submitChatInput).not.toHaveBeenCalled()
  })

  it('多模型对比模式不调用普通队列入口', async () => {
    const host = await mountBusyComposer(true)
    host.querySelector<HTMLButtonElement>('[data-key="compare"]')!.click()
    await flush()
    const textarea = host.querySelector<HTMLTextAreaElement>('textarea')!
    textarea.value = '对比这个问题'
    textarea.dispatchEvent(new Event('input', { bubbles: true }))
    await flush()
    textarea.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }))
    textarea.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', metaKey: true, bubbles: true }))
    await flush()
    host.querySelector<HTMLButtonElement>('button[aria-label="发送"]')?.click()
    await flush()
    expect(mocks.submitChatInput).not.toHaveBeenCalled()
  })

  it('空闲时普通 Enter 也走统一队列入口，不直接 emit send 越过已有队项', async () => {
    mocks.submitChatInput.mockResolvedValue({ ok: true, disposition: 'queued', itemId: 'q-behind' })
    const host = await mountBusyComposer(false)
    const textarea = host.querySelector<HTMLTextAreaElement>('textarea')!
    textarea.value = '排在已有队列后面'
    textarea.dispatchEvent(new Event('input', { bubbles: true }))
    await flush()
    textarea.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }))
    await flush()
    expect(mocks.submitChatInput).toHaveBeenCalledTimes(1)
    expect(mocks.submitChatInput.mock.calls[0][0]).toMatchObject({ delivery: 'auto', content: '排在已有队列后面' })
    expect(useWorkspaceStore().state.composerDraft).toBe('')
  })
})
