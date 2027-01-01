import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, disposePinia, setActivePinia, type Pinia } from 'pinia'
import type { StreamEvent } from '@/api'
import { useConversationStore } from './conversation'
import { useConversationTasksStore } from './conversationTasks'
import { useChatQueueStore } from './chatQueue'

const runtime = vi.hoisted(() => ({ listener: undefined as ((event: unknown) => void) | undefined, on: vi.fn() }))
const api = vi.hoisted(() => ({
  SubmitChatInput: vi.fn(),
  GetChatQueue: vi.fn(),
  ListMessages: vi.fn(),
  GetRunMessageStatus: vi.fn(),
  IsGenerating: vi.fn(),
  StopChatQueueCurrent: vi.fn(),
  GetMessageProgress: vi.fn(),
}))

vi.mock('@/api', () => ({
  ChatService: {
    SubmitChatInput: api.SubmitChatInput,
    GetChatQueue: api.GetChatQueue,
    ListMessages: api.ListMessages,
    GetRunMessageStatus: api.GetRunMessageStatus,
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
    vi.useFakeTimers()
    vi.stubGlobal('window', { setTimeout, clearTimeout })
    runtime.on.mockImplementation((_name: string, listener: (event: unknown) => void) => {
      runtime.listener = listener
      return vi.fn()
    })
    api.ListMessages.mockResolvedValue([])
    api.GetRunMessageStatus.mockResolvedValue('streaming')
    api.IsGenerating.mockResolvedValue(true)
    api.GetChatQueue.mockResolvedValue({ conversationId: 'c', revision: 1, paused: false, items: [] })
  })
  afterEach(() => {
    vi.clearAllTimers()
    vi.useRealTimers()
    vi.unstubAllGlobals()
    disposePinia(pinia)
  })

  function listen() {
    const store = useConversationStore()
    store.activeId = 'c'
    store.conversations = [{ id: 'c', projectId: 'p', title: '排队测试' }] as any
    store.startListening()
    return store
  }

  function snapshot(id: string, revision: number) {
    return { conversationId: 'c', revision, activeRunId: `r${id}`, activeMessageId: `m${id}`, paused: false, items: [] }
  }

  function started(id: string, revision: number) {
    return { ok: true, disposition: 'started', runId: `r${id}`, assistantMessageId: `m${id}`, revision, snapshot: snapshot(id, revision) }
  }

  function submit(store: ReturnType<typeof useConversationStore>) {
    return store.submitChatInput({ conversationId: 'c', requestId: 'request', delivery: 'auto', content: '消息' } as any)
  }

  function announce(id: string, revision: number) {
    emit(stream('chat_queue_changed', '', '', 1, { revision, activeRunId: `r${id}`, activeMessageId: `m${id}` }))
  }

  it.each(['done', 'cancelled', 'error'])('%s 只结束当前执行，输入框、会话和项目恢复空闲且保留待完成任务', async (status) => {
    const store = listen()
    api.SubmitChatInput.mockResolvedValueOnce(started('1', 2))
    await submit(store)
    const tasks = useConversationTasksStore()
    tasks.lists.c = [{ id: 'task', conversationId: 'c', status: 'ready', revision: 3 }] as any
    expect(store.isProjectRunning('p')).toBe(true)
    expect(store.isConversationRunning('c')).toBe(true)
    emit(stream(status === 'error' ? 'error' : 'done', 'r1', 'm1', 3, { status }))
    expect(store.sending).toBe(false)
    expect(store.foregroundRunId).toBeNull()
    expect(store.isConversationRunning('c')).toBe(false)
    expect(store.isProjectRunning('p')).toBe(false)
    expect(tasks.lists.c?.[0]?.status).toBe('ready')
  })

  it('结束事件缺失时自动回查持久终态，旧任务缓存与迟到的启动通知不能再点亮会话', async () => {
    const store = listen()
    api.SubmitChatInput.mockResolvedValueOnce(started('1', 2))
    await submit(store)
    useConversationTasksStore().lists.c = [{ id: 'task', conversationId: 'c', status: 'running', activeRunId: 'r1', revision: 1 }] as any
    api.IsGenerating.mockResolvedValue(false)
    api.GetRunMessageStatus.mockResolvedValue('done')
    await vi.advanceTimersByTimeAsync(2_000)
    expect(api.IsGenerating).toHaveBeenCalledWith('c')
    expect(store.foreground.c).toBeUndefined()
    announce('1', 2)
    await flush()
    expect(store.foregroundRunId).toBeNull()
    expect(store.sending).toBe(false)
    expect(store.isProjectRunning('p')).toBe(false)
  })

  it('启动事件和终态先于提交回执到达，迟到回执不复活已结束的 Run', async () => {
    const store = listen()
    let resolve!: (result: ReturnType<typeof started>) => void
    api.SubmitChatInput.mockReturnValueOnce(new Promise((done) => { resolve = done }))
    const pending = submit(store)
    await flush()
    api.GetChatQueue.mockResolvedValue(snapshot('1', 2))
    announce('1', 2)
    await flush()
    expect(store.foregroundRunId).toBe('r1')
    emit(stream('done', 'r1', 'm1', 3, { status: 'done' }))
    expect(store.foregroundRunId).toBeNull()
    resolve(started('1', 2))
    expect((await pending)?.ok).toBe(true)
    expect(store.foregroundRunId).toBeNull()
    expect(store.streaming.m1).toBeUndefined()
    expect(store.isConversationRunning('c')).toBe(false)
  })

  it('刷新未返回时低修订通知和提交回执不能切换插话目标或覆盖新流', async () => {
    const store = listen()
    api.GetChatQueue.mockReturnValue(new Promise(() => {}))
    announce('1', 2)
    announce('2', 4)
    emit(stream('delta', 'r2', 'm2', 1, { text: '新回复' }))
    announce('1', 2)
    expect(store.foregroundRunId).toBe('r2')
    api.SubmitChatInput.mockResolvedValueOnce(started('1', 2))
    await submit(store)
    expect(store.foregroundRunId).toBe('r2')
    expect(store.streaming.m2?.buffer).toBe('新回复')
    expect(useChatQueueStore().snapshotFor('c')?.activeRunId).not.toBe('r1')
  })

  it('快照比事件新时按快照接管，不用旧通知覆盖当前执行', async () => {
    const store = listen()
    api.GetChatQueue.mockResolvedValue(snapshot('2', 5))
    announce('1', 2)
    await flush()
    expect(store.foregroundRunId).toBe('r2')
    announce('1', 2)
    expect(store.foregroundRunId).toBe('r2')
  })

  it('未选中的会话只收到任务标记时，旧 Run 收尾不清除新 Run 的项目标记', () => {
    const store = listen()
    store.activeId = 'other'
    emit(stream('conversation_task_changed', 'r2', 'm2', 1, { taskId: 'task', revision: 4, activeRunId: 'r2', activeMessageId: 'm2' }))
    emit(stream('done', 'r1', 'm1', 9, { status: 'done' }))
    expect(store.isConversationRunning('c')).toBe(true)
    expect(store.isProjectRunning('p')).toBe(true)
    emit(stream('done', 'r2', 'm2', 9, { status: 'done' }))
    expect(store.isProjectRunning('p')).toBe(false)
  })

  it('切到其他会话后，旧 Run 的终态不能释放仍在运行的新前台请求', async () => {
    const store = listen()
    announce('1', 2)
    announce('2', 4)
    store.activeId = 'other'
    emit(stream('done', 'r1', 'm1', 9, { status: 'done' }))
    await flush()
    expect(store.foreground.c?.runId).toBe('r2')
    expect(store.isConversationRunning('c')).toBe(true)
    expect(store.isProjectRunning('p')).toBe(true)
    emit(stream('done', 'r2', 'm2', 1, { status: 'done' }))
    expect(store.isProjectRunning('p')).toBe(false)
  })

  it('极速回复的终态早于启动通知与回执，不复活已完成的 Run 或影响同项目其他会话', async () => {
    const store = listen()
    store.conversations.push({ id: 'other', projectId: 'p', title: '其他会话' } as any)
    emit({ ...stream('chat_queue_changed', '', '', 1, { revision: 8, activeRunId: 'otherRun', activeMessageId: 'otherMsg' }), conversationId: 'other' })
    emit(stream('done', 'r1', 'm1', 2, { status: 'done' }))
    api.SubmitChatInput.mockResolvedValueOnce(started('1', 3))
    api.GetChatQueue.mockResolvedValue(snapshot('1', 3))
    announce('1', 3)
    await submit(store)
    await flush()
    expect(store.foregroundRunId).toBeNull()
    expect(store.isConversationRunning('c')).toBe(false)
    expect(store.isProjectRunning('p')).toBe(true)
    emit({ ...stream('done', 'otherRun', 'otherMsg', 1, { status: 'done' }), conversationId: 'other' })
    expect(store.isProjectRunning('p')).toBe(false)
  })

  it('回查在途切换到下一轮，不被上一轮的迟到结果解除绑定', async () => {
    const store = listen()
    let resolve!: (value: boolean) => void
    api.IsGenerating.mockReturnValueOnce(new Promise<boolean>((done) => { resolve = done }))
    announce('1', 2)
    await vi.advanceTimersByTimeAsync(2_000)
    expect(api.IsGenerating).toHaveBeenCalledTimes(1)
    announce('2', 4)
    resolve(false)
    await flush()
    expect(store.foregroundRunId).toBe('r2')
    expect(store.isProjectRunning('p')).toBe(true)
    await vi.advanceTimersByTimeAsync(2_000)
    expect(api.IsGenerating).toHaveBeenCalledTimes(2)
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
