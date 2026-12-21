import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, disposePinia, setActivePinia, type Pinia } from 'pinia'
import { ChatService, type SendResult, type StreamEvent } from '@/api'
import { useConversationStore } from './conversation'

const runtime = vi.hoisted(() => ({
  listener: undefined as ((event: unknown) => void) | undefined,
  on: vi.fn(),
}))

vi.mock('@/api', () => ({
  ChatService: {
    SendMessage: vi.fn(),
    ListMessages: vi.fn(),
    IsGenerating: vi.fn(),
  },
  CompareService: {},
  ConfigService: {},
  Dialogs: {},
  Events: { On: runtime.on },
  ProjectService: {},
  SkillService: {},
}))

function event(type: string, seq: number, payload: Record<string, unknown> = {}): StreamEvent {
  return { type, conversationId: 'c', messageId: 'm', runId: 'r', seq, payload, timestamp: 1 }
}

function emit(value: StreamEvent): void {
  runtime.listener?.({ data: value })
}

describe('conversation context compression status', () => {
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
    vi.mocked(ChatService.ListMessages).mockResolvedValue([])
  })

  afterEach(() => {
    vi.clearAllTimers()
    vi.useRealTimers()
    vi.unstubAllGlobals()
    disposePinia(pinia)
  })

  it.each(['done', 'error', 'cancelled'] as const)('clears the temporary status on %s', (terminal) => {
    const store = useConversationStore()
    store.activeId = 'c'
    store.streaming.m = { buffer: '', status: 'streaming', lastSeq: 0 }
    store.startListening()

    emit(event('context_compression_status', 1, { status: 'running' }))
    expect(store.contextCompressing.m).toBe(true)

    if (terminal === 'error') emit(event('error', 2, { code: 'context_compression_failed', message: '整理失败' }))
    else emit(event('done', 2, { status: terminal === 'cancelled' ? 'cancelled' : 'done' }))
    expect(store.contextCompressing.m).toBeUndefined()

    emit(event('context_compression_status', 3, { status: 'running' }))
    expect(store.contextCompressing.m).toBeUndefined()
  })

  it('expires the temporary status if no terminal event arrives', () => {
    vi.useFakeTimers()
    vi.stubGlobal('window', { setTimeout, clearTimeout })
    const store = useConversationStore()
    store.activeId = 'c'
    store.streaming.m = { buffer: '', status: 'streaming', lastSeq: 0 }
    store.startListening()

    emit(event('context_compression_status', 1, { status: 'running' }))
    expect(store.contextCompressing.m).toBe(true)
    vi.advanceTimersByTime(65_000)
    expect(store.contextCompressing.m).toBeUndefined()
  })

  it('buffers compression status that arrives before SendResult', async () => {
    vi.useFakeTimers()
    vi.stubGlobal('window', { setTimeout, clearTimeout })
    let resolveSend!: (result: SendResult) => void
    const pendingSend = new Promise<SendResult>((resolve) => {
      resolveSend = resolve
    })
    vi.mocked(ChatService.SendMessage).mockReturnValue(pendingSend as unknown as ReturnType<typeof ChatService.SendMessage>)
    const store = useConversationStore()
    store.activeId = 'c'
    store.startListening()

    const sending = store.send('继续整理', 'p::m')
    await Promise.resolve()
    expect(ChatService.SendMessage).toHaveBeenCalledOnce()

    emit(event('context_compression_status', 1, { status: 'running' }))
    expect(store.contextCompressing.m).toBeUndefined()

    resolveSend({ userMessageId: 'u', assistantMessageId: 'm', runId: 'r' })
    await sending
    expect(store.contextCompressing.m).toBe(true)
  })
})
