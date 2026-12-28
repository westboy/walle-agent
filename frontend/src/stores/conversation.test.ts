import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, disposePinia, setActivePinia, type Pinia } from 'pinia'
import { ChatService, FileService, type ConversationDTO, type ConversationSummaryDTO, type GitContextDTO, type SendResult, type StreamEvent } from '@/api'
import { useConversationStore } from './conversation'
import { useFullAccessStore } from './fullAccess'
import { useGitContextStore } from './gitContext'
import { useMessageOutputsStore } from './messageOutputs'

const runtime = vi.hoisted(() => ({
  listener: undefined as ((event: unknown) => void) | undefined,
  on: vi.fn(),
}))

vi.mock('@/api', () => ({
  ChatService: {
    SendMessage: vi.fn(),
    SendWithFullAccessSession: vi.fn(),
    ContinueTask: vi.fn(),
    ContinueLegacyTask: vi.fn(),
    ListMessages: vi.fn(),
    GetConversation: vi.fn(),
    ListConversationPage: vi.fn(),
    IsGenerating: vi.fn(),
  },
  CompareService: {
    StartComparison: vi.fn(),
    RunComparison: vi.fn(),
    CancelComparison: vi.fn(),
    AdoptComparison: vi.fn(),
  },
  ConfigService: {},
  FileService: { GitContext: vi.fn() },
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
    vi.mocked(ChatService.IsGenerating).mockResolvedValue(true)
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

  it('refreshes sidebar task summaries after debounced task change events', async () => {
    vi.useFakeTimers()
    vi.stubGlobal('window', { setTimeout, clearTimeout })
    const row = {
      id: 'c', title: '任务', modelRef: 'p::m', projectId: '', workspacePath: '', workspaceMode: 'unbound',
      effectiveWorkspace: '', presetId: 'standard', pinned: false, updatedAt: '2026-12-05T10:00:00Z',
      latestTaskId: 'task-1', latestTaskStatus: 'running', latestTaskRevision: 2,
    } as ConversationSummaryDTO
    const completed = { ...row, latestTaskStatus: 'completed', latestTaskRevision: 3 }
    vi.mocked(ChatService.ListConversationPage).mockResolvedValue({ items: [completed], nextCursor: '', hasMore: false })
    const store = useConversationStore()
    store.conversations = [row]
    store.conversationGroups.dialogues = { loaded: true, loading: false, error: '', hasMore: false, cursor: '' }
    store.startListening()

    emit(event('conversation_task_changed', 1, { taskId: 'task-1', revision: 2 }))
    emit(event('conversation_task_changed', 2, { taskId: 'task-1', revision: 3 }))
    expect(ChatService.ListConversationPage).not.toHaveBeenCalled()

    await vi.advanceTimersByTimeAsync(250)
    expect(ChatService.ListConversationPage).toHaveBeenCalledOnce()
    expect(store.conversations[0]).toMatchObject({ latestTaskStatus: 'completed', latestTaskRevision: 3 })
  })

  it('keeps background sidebar refresh failures silent', async () => {
    vi.useFakeTimers()
    vi.stubGlobal('window', { setTimeout, clearTimeout })
    vi.mocked(ChatService.ListConversationPage).mockRejectedValue(new Error('sql: database is locked'))
    const store = useConversationStore()
    store.conversations = [{
      id: 'c', title: '任务', modelRef: 'p::m', projectId: '', workspacePath: '', workspaceMode: 'unbound',
      effectiveWorkspace: '', presetId: 'standard', pinned: false, updatedAt: '2026-12-05T10:00:00Z',
      latestTaskId: 'task-1', latestTaskStatus: 'running', latestTaskRevision: 2,
    } as ConversationSummaryDTO]
    store.conversationGroups.dialogues = { loaded: true, loading: false, error: '', hasMore: false, cursor: '' }
    store.startListening()

    emit(event('conversation_task_changed', 1, { taskId: 'task-1', revision: 3 }))
    await vi.advanceTimersByTimeAsync(250)
    expect(store.conversationGroups.dialogues.error).toBe('')
    expect(store.error).toBe('')
  })

  it('keeps the newest task badge when full conversation details refresh', () => {
    const store = useConversationStore()
    const row = {
      id: 'c', title: '任务', modelRef: 'p::m', projectId: '', workspacePath: '', workspaceMode: 'unbound',
      effectiveWorkspace: '', presetId: 'standard', pinned: false, updatedAt: '2026-12-05T10:00:00Z',
      latestTaskId: 'task-1', latestTaskStatus: 'completed', latestTaskRevision: 4,
    } as ConversationSummaryDTO
    store.conversations = [row]

    store.upsertConversation({
      id: 'c', title: '任务', modelRef: 'p::m', projectId: '', workspacePath: '', workspaceMode: 'unbound',
      effectiveWorkspace: '', presetId: 'standard', pinned: false, updatedAt: row.updatedAt, systemPrompt: '',
    } as ConversationDTO)
    expect(store.conversations[0]).toMatchObject({ latestTaskId: 'task-1', latestTaskStatus: 'completed', latestTaskRevision: 4 })

    store.upsertConversation({ ...row, latestTaskRevision: 5 })
    store.upsertConversation({ ...row, latestTaskStatus: 'running', latestTaskRevision: 4 })
    expect(store.conversations[0]).toMatchObject({ latestTaskStatus: 'completed', latestTaskRevision: 5 })
  })

  it('routes file change events into the message outputs store', () => {
    vi.useFakeTimers()
    vi.stubGlobal('window', { setTimeout, clearTimeout })
    const store = useConversationStore()
    store.activeId = 'c'
    store.streaming.m = { buffer: '', status: 'streaming', lastSeq: 0 }
    store.startListening()

    emit(event('run_file_changed', 1, {
      path: 'src/a.ts', source: 'file_write', state: 'added', added: 1, removed: 0, recorded: true,
      batchId: 'batch-1', callId: 'call-1',
    }))

    const entry = useMessageOutputsStore().entries['c:m']
    expect(entry?.liveFiles['file_write:src/a.ts']).toMatchObject({ added: 1, removed: 0, recorded: true })
  })

  it('routes shell results through the shared stream entry to refresh Git context', async () => {
    vi.useFakeTimers()
    vi.stubGlobal('window', { setTimeout, clearTimeout, addEventListener: vi.fn(), removeEventListener: vi.fn() })
    vi.mocked(FileService.GitContext).mockResolvedValue({ available: true, branch: 'main', head: 'aaaaaaaabbbbbbbb', detached: false } as GitContextDTO)
    const git = useGitContextStore()
    git.setScope('c', '/repo', '')
    git.startListening()
    await Promise.resolve()
    await Promise.resolve()
    vi.mocked(FileService.GitContext).mockClear()
    const store = useConversationStore()
    store.activeId = 'c'
    store.streaming.m = { buffer: '', status: 'streaming', lastSeq: 0 }
    store.startListening()

    emit(event('tool_result', 1, { name: 'shell_exec' }))
    vi.advanceTimersByTime(120)
    await Promise.resolve()
    expect(FileService.GitContext).toHaveBeenCalledWith('c')
    git.stopListening()
  })

  it('reuses the active full-access session for task continuation', async () => {
    useFullAccessStore().sessions = [{
      id: 'session-1', conversationId: 'c', firstRunId: 'run-1', state: 'active', confirmedAt: '2026-12-22T10:00:00Z', revision: 1,
    }]
    vi.mocked(ChatService.SendWithFullAccessSession).mockResolvedValue({ runId: 'r-full', userMessageId: 'u-full', assistantMessageId: 'm-full' })
    const store = useConversationStore()
    store.activeId = 'c'

    const result = await store.continueTask(
      { kind: 'task', conversationId: 'c', taskId: 'task-1', title: '任务', revision: 7, action: 'continue' },
      { requestId: 'request-1', content: '继续', modelRef: 'p::m', presetId: 'standard', reasoningEffort: '', approvalMode: 'balanced', action: 'continue' },
    )

    expect(ChatService.SendWithFullAccessSession).toHaveBeenCalledWith(expect.objectContaining({
      conversationId: 'c', sessionId: 'session-1', requestId: 'request-1', taskId: 'task-1', expectedRevision: 7, action: 'continue',
    }))
    expect(ChatService.ContinueTask).not.toHaveBeenCalled()
    expect(result).toEqual({ runId: 'r-full', userMessageId: 'u-full', assistantMessageId: 'm-full', existing: false })
  })

  it('reuses the active full-access session for legacy continuation', async () => {
    useFullAccessStore().sessions = [{
      id: 'session-1', conversationId: 'c', firstRunId: 'run-1', state: 'active', confirmedAt: '2026-12-22T10:00:00Z', revision: 1,
    }]
    vi.mocked(ChatService.SendWithFullAccessSession).mockResolvedValue({ runId: 'r-full', userMessageId: 'u-full', assistantMessageId: 'm-full' })
    const store = useConversationStore()
    store.activeId = 'c'

    await store.continueTask(
      { kind: 'legacy', conversationId: 'c', runId: 'run-old', title: '历史执行', action: 'continue' },
      { requestId: 'request-2', content: '继续', modelRef: 'p::m', presetId: 'standard', reasoningEffort: '', approvalMode: 'balanced', action: 'continue' },
    )

    expect(ChatService.SendWithFullAccessSession).toHaveBeenCalledWith(expect.objectContaining({
      conversationId: 'c', sessionId: 'session-1', requestId: 'request-2', legacyRunId: 'run-old', expectedRevision: 0, action: 'continue',
    }))
    expect(ChatService.ContinueLegacyTask).not.toHaveBeenCalled()
  })

  it('keeps ordinary continuation when no full-access session is active', async () => {
    vi.mocked(ChatService.ContinueTask).mockResolvedValue({ runId: 'r-normal', userMessageId: 'u-normal', assistantMessageId: 'm-normal', existing: false })
    const store = useConversationStore()
    store.activeId = 'c'

    const result = await store.continueTask(
      { kind: 'task', conversationId: 'c', taskId: 'task-1', title: '任务', revision: 7, action: 'continue' },
      { requestId: 'request-3', content: '继续', modelRef: 'p::m', presetId: 'standard', reasoningEffort: '', approvalMode: 'balanced', action: 'continue' },
    )

    expect(ChatService.SendWithFullAccessSession).not.toHaveBeenCalled()
    expect(ChatService.ContinueTask).toHaveBeenCalledOnce()
    expect(result?.runId).toBe('r-normal')
  })
})

describe('噪音与错误展示治理', () => {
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
    vi.mocked(ChatService.IsGenerating).mockResolvedValue(true)
  })

  afterEach(() => {
    vi.clearAllTimers()
    vi.useRealTimers()
    vi.unstubAllGlobals()
    disposePinia(pinia)
  })

  it('subagent_end 按后端 status 标记失败并透传 failureCode，不再一律视为已完成', () => {
    const store = useConversationStore()
    store.activeId = 'c'
    store.startListening()

    emit(event('subagent_start', 1, { childRunId: 'child-1', childConversationId: 'cc-1', brief: '检索' }))
    expect(store.subagents.m[0].status).toBe('running')

    emit(event('subagent_end', 2, { childRunId: 'child-1', status: 'failed', failureCode: 'provider_timeout', summary: '子任务未完成：等待模型回复超时，请重试。' }))
    expect(store.subagents.m[0].status).toBe('failed')
    expect(store.subagents.m[0].failureCode).toBe('provider_timeout')
    expect(store.subagents.m[0].summary).toContain('子任务未完成')
  })

  it('对比槽流式错误优先按 failureCode 给中文，未知英文原文回退固定中文', async () => {
    const store = useConversationStore()
    store.activeId = 'c'
    store.startListening()
    const slots = [
      { modelRef: 'p::a', modelName: 'A', conversationId: 'cmp-a', assistantMessageId: 'ma', runId: 'ra', status: 'pending', answer: '', error: '', durationMs: 0, inputTokens: 0, outputTokens: 0 },
      { modelRef: 'p::b', modelName: 'B', conversationId: 'cmp-b', assistantMessageId: 'mb', runId: 'rb', status: 'pending', answer: '', error: '', durationMs: 0, inputTokens: 0, outputTokens: 0 },
    ]
    const { CompareService } = await import('@/api')
    vi.mocked(CompareService.StartComparison).mockResolvedValue({ groupId: 'g1', slots } as any)
    vi.mocked(CompareService.RunComparison).mockReturnValue(
      Object.assign(new Promise(() => {}), { cancel: () => {}, cancelOn: () => {} }) as unknown as ReturnType<typeof CompareService.RunComparison>,
    )

    void store.sendCompare('对比测试', ['p::a', 'p::b'], 'standard')
    await Promise.resolve()
    await Promise.resolve()
    await Promise.resolve()

    emit({ ...event('error', 1, { failureCode: 'provider_tls', message: 'x509: certificate signed by unknown authority' }), conversationId: 'cmp-a' })
    emit({ ...event('error', 1, { message: 'dial tcp 10.0.0.1:443: connectex: An attempt failed' }), conversationId: 'cmp-b' })

    expect(store.compareSlots[0].error).toBe('模型接口证书校验失败，请检查证书配置或系统时间。')
    expect(store.compareSlots[1].error).toBe('该模型调用未能完成，请检查模型配置或网络后重试。')
    expect(store.error).toBe('')
  })

  it('终态后的后台消息重载失败不写入常驻错误横幅', async () => {
    vi.mocked(ChatService.ListMessages).mockRejectedValue(new Error('sql: database is locked'))
    const store = useConversationStore()
    store.activeId = 'c'
    store.messages.c = [{ id: 'm', role: 'assistant', runId: 'r', createdAt: '', status: 'streaming', parts: [] }] as any
    store.streaming.m = { buffer: '', status: 'streaming', lastSeq: 0 }
    store.startListening()

    emit(event('done', 1, { status: 'done' }))
    await Promise.resolve()
    await Promise.resolve()

    expect(store.error).toBe('')
  })

  it('切换会话先进入历史加载态，消息返回后清除', async () => {
    vi.mocked(ChatService.GetConversation).mockResolvedValue({
      id: 'c', title: 'c', modelRef: 'p::m', projectId: '', workspacePath: '', workspaceMode: 'unbound',
      effectiveWorkspace: '', presetId: 'standard', pinned: false, updatedAt: '2026-12-05T10:00:00Z', systemPrompt: '',
    } as ConversationDTO)
    let resolveMessages!: (value: unknown[]) => void
    vi.mocked(ChatService.ListMessages).mockReturnValue(new Promise((resolve) => { resolveMessages = resolve }) as unknown as ReturnType<typeof ChatService.ListMessages>)
    const store = useConversationStore()
    store.activeId = 'other'

    const selecting = store.selectConversation('c')
    expect(store.messagesLoading.c).toBeTruthy()

    for (let index = 0; index < 4; index++) await Promise.resolve()
    expect(store.messagesLoading.c).toBeTruthy()

    resolveMessages([{ id: 'm', role: 'user', createdAt: '', parts: [] }])
    await selecting
    expect(store.messagesLoading.c).toBeUndefined()
  })

  it('切走会话时释放历史加载态', async () => {
    vi.mocked(ChatService.GetConversation).mockResolvedValue({
      id: 'other', title: 'other', modelRef: 'p::m', projectId: '', workspacePath: '', workspaceMode: 'unbound',
      effectiveWorkspace: '', presetId: 'standard', pinned: false, updatedAt: '2026-12-05T10:00:00Z', systemPrompt: '',
    } as ConversationDTO)
    const store = useConversationStore()
    store.activeId = 'c'
    store.messages.c = []
    store.messagesLoading.c = 1

    await store.selectConversation('other')

    expect(store.messagesLoading.c).toBeUndefined()
  })

  it('已加载过的空会话重载不进入历史加载态', async () => {
    vi.mocked(ChatService.ListMessages).mockResolvedValue([])
    const store = useConversationStore()
    store.messages.c = []

    const reloading = store.reloadMessages('c')

    expect(store.messagesLoading.c).toBeUndefined()
    await reloading
    expect(store.messages.c).toEqual([])
  })
})
