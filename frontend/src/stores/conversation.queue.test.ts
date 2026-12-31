import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, disposePinia, setActivePinia, type Pinia } from 'pinia'
import type { StreamEvent } from '@/api'
import { useConversationStore } from './conversation'

const runtime = vi.hoisted(() => ({ listener: undefined as ((event: unknown) => void) | undefined, on: vi.fn() }))
const api = vi.hoisted(() => ({
  SubmitChatInput: vi.fn(),
  GetChatQueue: vi.fn(),
  ListMessages: vi.fn(),
  IsGenerating: vi.fn(),
  StopChatQueueCurrent: vi.fn(),
  GetMessageProgress: vi.fn(),
}))

vi.mock('@/api', () => ({
  ChatService: {
    SubmitChatInput: api.SubmitChatInput,
    GetChatQueue: api.GetChatQueue,
    ListMessages: api.ListMessages,
    IsGenerating: api.IsGenerating,
    StopChatQueueCurrent: api.StopChatQueueCurrent,
    GetMessageProgress: api.GetMessageProgress,
  },
  CompareService: {},
  ConfigService: {},
  FileService: { GitContext: vi.fn() },
  Dialogs: {},
  Events: { On: runtime.on },
  ProjectService: {},
  SkillService: {},
}))

function stream(type: string, runId: string, messageId: string, seq: number, payload: Record<string, unknown> = {}): StreamEvent {
  return { type, conversationId: 'c', runId, messageId, seq, payload, timestamp: Date.now() }
}

function emit(value: StreamEvent): void {
  runtime.listener?.({ data: value })
}

async function flush() {
  for (let i = 0; i < 5; i++) await Promise.resolve()
}

describe('conversation queue stream adoption', () => {
  let pinia: Pinia
  beforeEach(() => {
    pinia = createPinia()
    setActivePinia(pinia)
    vi.clearAllMocks()
    vi.stubGlobal('window', { setTimeout, clearTimeout })
    runtime.on.mockImplementation((_name: string, listener: (event: unknown) => void) => {
      runtime.listener = listener
      return vi.fn()
    })
    api.ListMessages.mockResolvedValue([])
    api.IsGenerating.mockResolvedValue(true)
    api.GetChatQueue.mockResolvedValue({ conversationId: 'c', revision: 1, paused: false, items: [] })
  })
  afterEach(() => {
    vi.clearAllTimers()
    vi.useRealTimers()
    vi.unstubAllGlobals()
    disposePinia(pinia)
  })

  it('chat_queue_changed 接管纯问答队列 Run 并回放早于事件到达的增量', async () => {
    const store = useConversationStore()
    store.activeId = 'c'
    store.startListening()

    // 增量先于队列启动事件到达，此时还没有消息绑定的 foreground 对象。
    emit(stream('delta', 'rq1', 'mq1', 1, { text: '队列回答' }))
    emit(stream('chat_queue_changed', '', '', 1, { revision: 3, activeRunId: 'rq1', activeMessageId: 'mq1' }))
    await flush()

    expect(store.foreground.c?.runId).toBe('rq1')
    expect(store.foreground.c?.messageId).toBe('mq1')
    expect(store.sending).toBe(true)
    store.stopListening()
  })

  it('旧 Run 迟到的 done 不会解绑已接管的新 Run', async () => {
    const store = useConversationStore()
    store.activeId = 'c'
    store.startListening()

    emit(stream('chat_queue_changed', '', '', 1, { revision: 2, activeRunId: 'r-old', activeMessageId: 'm-old' }))
    await flush()
    expect(store.foreground.c?.runId).toBe('r-old')

    // R2 已启动，R1 的 done 才到达。
    emit(stream('chat_queue_changed', '', '', 1, { revision: 4, activeRunId: 'r-new', activeMessageId: 'm-new' }))
    await flush()
    expect(store.foreground.c?.runId).toBe('r-new')

    emit(stream('done', 'r-old', 'm-old', 99, { status: 'done' }))
    await flush()
    expect(store.foreground.c?.runId).toBe('r-new')
    expect(store.foreground.c?.messageId).toBe('m-new')
    store.stopListening()
  })

  it('submitChatInput 对 started 回执立即绑定前台 Run', async () => {
    api.SubmitChatInput.mockResolvedValue({
      ok: true, disposition: 'started', runId: 'r-fast', userMessageId: 'u1', assistantMessageId: 'm-fast',
      snapshot: { conversationId: 'c', revision: 2, activeRunId: 'r-fast', activeMessageId: 'm-fast', paused: false, items: [] },
    })
    const store = useConversationStore()
    store.activeId = 'c'
    const res = await store.submitChatInput({ conversationId: 'c', requestId: 'req-1', delivery: 'auto', content: 'hi' } as any)
    expect(res?.disposition).toBe('started')
    expect(store.foreground.c?.runId).toBe('r-fast')
    expect(store.sending).toBe(true)
  })

  it('submitChatInput 对已入队回执不伪造正在执行的前台消息', async () => {
    api.SubmitChatInput.mockResolvedValue({
      ok: true, disposition: 'queued', itemId: 'i1', revision: 3,
      snapshot: { conversationId: 'c', revision: 3, paused: true, pauseReason: 'manual', items: [{ id: 'i1' }] },
    })
    const store = useConversationStore()
    store.activeId = 'c'
    const res = await store.submitChatInput({ conversationId: 'c', requestId: 'req-2', delivery: 'auto', content: 'hi' } as any)
    expect(res?.ok).toBe(true)
    expect(store.foreground.c).toBeUndefined()
    expect(store.sending).toBe(false)
  })
})
