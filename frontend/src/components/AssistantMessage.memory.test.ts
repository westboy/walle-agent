// @vitest-environment happy-dom
import { createApp, h, nextTick, ref } from 'vue'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { MessageDTO } from '@/api'
import AssistantMessage from './AssistantMessage.vue'

const outputs = vi.hoisted(() => ({
  entries: {}, load: vi.fn(), reconcile: vi.fn(), setPinned: vi.fn(), touch: vi.fn(), scheduleRefresh: vi.fn(), requestUndo: vi.fn(),
}))
const progress = vi.hoisted(() => ({ view: vi.fn(), ensure: vi.fn(), setPinned: vi.fn(), ingest: vi.fn(), touch: vi.fn() }))
vi.mock('naive-ui', () => ({ useMessage: () => ({ success: vi.fn(), error: vi.fn() }) }))
vi.mock('@/stores/conversation', () => ({ useConversationStore: () => ({
  streaming: {}, thinking: {}, modelRetries: {}, subagents: {}, toolCalls: {}, pendingApprovals: [],
  foregroundRunId: '', reconcileExhausted: {}, getRunMetrics: () => null, retryRunReconcile: vi.fn(), showRunApproval: vi.fn(),
}) }))
vi.mock('@/stores/conversationObservability', () => ({ useConversationObservabilityStore: () => ({ run: undefined }) }))
vi.mock('@/stores/messageProgress', () => ({ useMessageProgressStore: () => progress }))
vi.mock('@/stores/messageOutputs', () => ({ useMessageOutputsStore: () => outputs }))
vi.mock('@/stores/fullAccess', () => ({ useFullAccessStore: () => ({ isFullAccessRun: () => false }) }))
vi.mock('./ExecutionTimeline.vue', () => ({ default: () => h('div', { 'data-heavy': 'timeline' }) }))
vi.mock('./MessageProgress.vue', () => ({ default: () => h('div', { 'data-heavy': 'progress' }) }))
vi.mock('./MessageOutputs.vue', () => ({ default: () => h('div', { 'data-heavy': 'outputs' }) }))
vi.mock('./MarkdownContent.vue', () => ({ default: () => h('div', { 'data-heavy': 'markdown' }) }))
vi.mock('./MessageStatusLine.vue', () => ({ default: () => h('div') }))
vi.mock('./ModelRetryNotice.vue', () => ({ default: () => h('div') }))
vi.mock('./TaskDecisionCard.vue', () => ({ default: () => h('div') }))
vi.mock('./RunDiagnostics.vue', () => ({ default: () => h('div') }))

let app: ReturnType<typeof createApp> | undefined
const message: MessageDTO = { id: 'm', role: 'assistant', runId: 'r', createdAt: '', status: 'done', parts: [] }

beforeEach(() => {
  vi.clearAllMocks()
  outputs.entries = {}
})
afterEach(() => {
  app?.unmount()
  app = undefined
  vi.restoreAllMocks()
})

describe('AssistantMessage 可见性懒加载', () => {
  it('不可见历史只挂载轻量占位，不创建 Markdown 与执行详情子树', async () => {
    const visible = ref(false)
    const host = document.createElement('div')
    document.body.append(host)
    const history: MessageDTO = {
      ...message,
      parts: [{ seq: 1, type: 'text', content: '很长但当前不可见的历史正文'.repeat(200) }],
    }
    app = createApp({ render: () => h(AssistantMessage, { message: history, conversationId: 'c', visible: visible.value }) })
    app.component('NButton', (_, { slots }) => h('button', slots.default?.()))
    app.mount(host)
    await nextTick()

    expect(host.querySelector('[data-heavy="markdown"]')).toBeNull()
    expect(host.querySelector('[data-heavy="timeline"]')).toBeNull()
    expect(host.querySelector('.message-placeholder')).not.toBeNull()

    visible.value = true
    await nextTick()
    expect(host.querySelector('[data-heavy="markdown"]')).not.toBeNull()
  })

  it('不可见历史消息不加载 Run 输出，进入预取窗口后才加载', async () => {
    const visible = ref(false)
    const host = document.createElement('div')
    document.body.append(host)
    app = createApp({ render: () => h(AssistantMessage, { message, conversationId: 'c', visible: visible.value }) })
    app.component('NButton', (_, { slots }) => h('button', slots.default?.()))
    app.mount(host)
    await nextTick()
    expect(outputs.load).not.toHaveBeenCalled()
    expect(progress.setPinned).toHaveBeenCalledWith('m', false)

    visible.value = true
    await nextTick()
    expect(outputs.load).toHaveBeenCalledWith('c', 'r', 'm', false, false)
    expect(progress.setPinned).toHaveBeenCalledWith('m', true)
  })

  it('离屏占位复用上次真实高度，避免滚轮经过时整条消息突然撑开或收缩', async () => {
    const visible = ref(true)
    const host = document.createElement('div')
    document.body.append(host)
    const history: MessageDTO = {
      ...message,
      parts: [{ seq: 1, type: 'text', content: '历史正文'.repeat(80) }],
    }
    app = createApp({ render: () => h(AssistantMessage, { message: history, conversationId: 'c', visible: visible.value }) })
    app.component('NButton', (_, { slots }) => h('button', slots.default?.()))
    app.mount(host)
    await nextTick()
    const root = host.querySelector<HTMLElement>('.msg')!
    vi.spyOn(root, 'getBoundingClientRect').mockReturnValue({
      top: 0, left: 0, right: 800, bottom: 777, width: 800, height: 777, x: 0, y: 0, toJSON: () => ({}),
    } as DOMRect)

    visible.value = false
    await nextTick()

    expect(host.querySelector('.message-placeholder')?.getAttribute('style')).toContain('height: 777px')
  })

  it('离屏占位不提前扫描完整正文', async () => {
    const visible = ref(false)
    const host = document.createElement('div')
    document.body.append(host)
    const history: MessageDTO = {
      ...message,
      parts: [{ seq: 1, type: 'text', content: '历史正文'.repeat(1_000) }],
    }
    const filter = vi.spyOn(history.parts, 'filter')
    app = createApp({ render: () => h(AssistantMessage, { message: history, conversationId: 'c', visible: visible.value }) })
    app.component('NButton', (_, { slots }) => h('button', slots.default?.()))
    app.mount(host)
    await nextTick()

    expect(host.querySelector('.message-placeholder')).not.toBeNull()
    expect(filter).not.toHaveBeenCalled()
  })
})
