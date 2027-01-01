import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, disposePinia, setActivePinia, type Pinia } from 'pinia'
import { ChatService, FileService, ProjectService, RunResultService, type ConversationDTO, type ConversationSummaryDTO, type GitContextDTO, type RunSubagentDTO, type SendResult, type StreamEvent } from '@/api'
import { useConversationStore } from './conversation'
import { useConversationTasksStore } from './conversationTasks'
import { useFullAccessStore } from './fullAccess'
import { useGitContextStore } from './gitContext'
import { useMessageOutputsStore } from './messageOutputs'
import { useMessageProgressStore } from './messageProgress'
import { useProjectStore } from './project'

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
    GetRunMessageStatus: vi.fn(),
    GetChatQueue: vi.fn(),
    GetConversation: vi.fn(),
    ListConversationPage: vi.fn(),
    IsGenerating: vi.fn(),
    CreateConversation: vi.fn(),
    DeleteConversation: vi.fn(),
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
  ProjectService: { CreateProjectConversation: vi.fn() },
  RunResultService: { GetRunEvents: vi.fn(), GetRunSubagents: vi.fn() },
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
    vi.mocked(ChatService.GetRunMessageStatus).mockResolvedValue('streaming')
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
    store.conversationGroups.dialogues = { loaded: true, loading: false, refreshing: false, error: '', hasMore: false, cursor: '' }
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
    store.conversationGroups.dialogues = { loaded: true, loading: false, refreshing: false, error: '', hasMore: false, cursor: '' }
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

  it('takes the server task summary when the latest task identity changes with a smaller revision', () => {
    const store = useConversationStore()
    const row = {
      id: 'c', title: '任务', modelRef: 'p::m', projectId: '', workspacePath: '', workspaceMode: 'unbound',
      effectiveWorkspace: '', presetId: 'standard', pinned: false, updatedAt: '2026-12-05T10:00:00Z',
      latestTaskId: 'task-old', latestTaskStatus: 'completed', latestTaskRevision: 229,
    } as ConversationSummaryDTO
    store.conversations = [row]

    store.upsertConversation({
      ...row, latestTaskId: 'task-new', latestTaskStatus: 'waiting_approval', latestTaskRevision: 7,
    })

    expect(store.conversations[0]).toMatchObject({
      latestTaskId: 'task-new', latestTaskStatus: 'waiting_approval', latestTaskRevision: 7,
    })
  })

  it('marks the completion badge read when the conversation is selected from any entry', async () => {
    vi.mocked(ChatService.GetConversation).mockResolvedValue({
      id: 'c', title: '任务', modelRef: 'p::m', projectId: '', workspacePath: '', workspaceMode: 'unbound',
      effectiveWorkspace: '', presetId: 'standard', pinned: false, updatedAt: '2026-12-05T10:00:00Z', systemPrompt: '',
    } as ConversationDTO)
    const store = useConversationStore()
    store.conversations = [{
      id: 'c', title: '任务', modelRef: 'p::m', projectId: '', workspacePath: '', workspaceMode: 'unbound',
      effectiveWorkspace: '', presetId: 'standard', pinned: false, updatedAt: '2026-12-05T10:00:00Z',
      latestTaskId: 'task-2', latestTaskStatus: 'completed', latestTaskRevision: 7,
    } as ConversationSummaryDTO]

    await store.selectConversation('c')

    expect(store.acknowledgedCompletions.c).toBe('task-2:7')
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

  it('忽略非当前会话的实时文件事件，避免后台 Run 累积输出缓存', () => {
    vi.useFakeTimers()
    vi.stubGlobal('window', { setTimeout, clearTimeout })
    const store = useConversationStore()
    store.activeId = 'other'
    store.startListening()

    emit(event('run_file_changed', 1, {
      path: 'a.ts', source: 'file_write', state: 'added', added: 1, removed: 0, recorded: true,
    }))

    expect(useMessageOutputsStore().entries['c:m']).toBeUndefined()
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

  it('任务绑定事件早于续作返回时仍保留前台请求并返回续作结果', async () => {
    let resolveContinue!: (value: { runId: string; userMessageId: string; assistantMessageId: string; existing: boolean }) => void
    vi.mocked(ChatService.ContinueTask).mockReturnValue(new Promise((resolve) => {
      resolveContinue = resolve
    }) as unknown as ReturnType<typeof ChatService.ContinueTask>)
    const store = useConversationStore()
    store.activeId = 'c'
    store.startListening()

    const pending = store.continueTask(
      { kind: 'task', conversationId: 'c', taskId: 'task-1', title: '任务', revision: 7, action: 'continue' },
      { requestId: 'request-race', content: '验收通过', modelRef: 'p::m', presetId: 'standard', reasoningEffort: '', approvalMode: 'balanced', action: 'continue' },
    )
    for (let index = 0; index < 3; index++) await Promise.resolve()
    expect(ChatService.ContinueTask).toHaveBeenCalledOnce()
    const inFlight = store.foreground.c
    expect(inFlight).toBeTruthy()

    // 后端在 RPC 返回前就发布任务绑定事件：activeRunId/activeMessageId 指向本轮新 Run。
    emit(event('conversation_task_changed', 1, { taskId: 'task-1', revision: 8, activeRunId: 'r-new', activeMessageId: 'm-new' }))
    expect(store.foreground.c).toBe(inFlight)

    resolveContinue({ runId: 'r-new', userMessageId: 'u-new', assistantMessageId: 'm-new', existing: false })
    const result = await pending

    expect(result?.runId).toBe('r-new')
    expect(store.foreground.c?.messageId).toBe('m-new')
  })

  it('任务绑定事件之后、续作返回之前的流式正文不被结果回填重置', async () => {
    let resolveContinue!: (value: { runId: string; userMessageId: string; assistantMessageId: string; existing: boolean }) => void
    vi.mocked(ChatService.ContinueTask).mockReturnValue(new Promise((resolve) => {
      resolveContinue = resolve
    }) as unknown as ReturnType<typeof ChatService.ContinueTask>)
    const store = useConversationStore()
    store.activeId = 'c'
    store.startListening()

    const pending = store.continueTask(
      { kind: 'task', conversationId: 'c', taskId: 'task-1', title: '任务', revision: 7, action: 'continue' },
      { requestId: 'request-race-stream', content: '验收通过', modelRef: 'p::m', presetId: 'standard', reasoningEffort: '', approvalMode: 'balanced', action: 'continue' },
    )
    for (let index = 0; index < 3; index++) await Promise.resolve()

    emit(event('conversation_task_changed', 1, { taskId: 'task-1', revision: 8, activeRunId: 'r-new', activeMessageId: 'm-new' }))
    emit({ ...event('delta', 2, { text: '正在验收' }), messageId: 'm-new' })

    resolveContinue({ runId: 'r-new', userMessageId: 'u-new', assistantMessageId: 'm-new', existing: false })
    await pending

    expect(store.streaming['m-new']?.buffer).toBe('正在验收')
    expect(store.streaming['m-new']?.lastSeq).toBe(2)
  })

  it('终态释放实时正文、工具和思考缓冲，保留轻量子任务摘要', async () => {
    const store = useConversationStore()
    store.activeId = 'c'
    store.messages.c = [{ id: 'm', role: 'assistant', runId: 'r', createdAt: '', status: 'streaming', parts: [] }]
    store.streaming.m = { buffer: '', status: 'streaming', lastSeq: 1 }
    store.thinking.m = { buffer: '临时思考' }
    store.toolCalls.m = [{ toolCallId: 'tc', name: 'file_read', input: { path: 'a' }, status: 'running', output: '临时输出' }]
    store.subagents.m = [{ childRunId: 'child', childConversationId: 'cc', brief: '临时任务', status: 'running' }]
    store.modelRetries.m = [{ id: 'retry', attempt: 1, error: '临时重试', code: 'provider_timeout' }]
    store.startListening()

    emit(event('done', 2, { status: 'done' }))
    expect(store.messages.c?.[0].status).toBe('done')
    await Promise.resolve()
    await Promise.resolve()

    expect(store.streaming.m).toBeUndefined()
    expect(store.thinking.m).toBeUndefined()
    expect(store.toolCalls.m).toBeUndefined()
    expect(store.subagents.m).toHaveLength(1)
    expect(store.modelRetries.m).toBeUndefined()
  })

  it('消息重载后有序进度只保留一份，历史详情按需回查', async () => {
    const progress = {
      conversationId: 'c', runId: 'r', messageId: 'm', version: 1, revision: 1, finalized: true,
      parts: [{ id: 'text-1', kind: 'text', text: '正文', thinking: '', ordinal: 1, revision: 1,
        committedLength: 2, sealed: true, breakBefore: false, calls: [] }],
    }
    vi.mocked(ChatService.ListMessages).mockResolvedValue([{
      id: 'm', role: 'assistant', runId: 'r', createdAt: '', status: 'done', parts: [], progress,
    }] as any)
    const store = useConversationStore()

    await store.reloadMessages('c')

    expect(store.messages.c?.[0].progress).toBeUndefined()
    expect(useMessageProgressStore().view({ conversationId: 'c', runId: 'r', messageId: 'm' })?.parts[0].text).toBe('正文')
  })

  it('终态后迟到实时事件不会重建工具与文件重状态', async () => {
    const store = useConversationStore()
    store.activeId = 'c'
    store.messages.c = [{ id: 'm', role: 'assistant', runId: 'r', createdAt: '', status: 'streaming', parts: [] }]
    store.streaming.m = { buffer: '', status: 'streaming', lastSeq: 1 }
    store.startListening()

    emit(event('done', 2, { status: 'done' }))
    await Promise.resolve()
    await Promise.resolve()
    const terminalOutputs = useMessageOutputsStore().entries['c:m']

    emit(event('tool_call', 3, { toolCallId: 'late-call', name: 'file_read', input: { path: 'a.ts' } }))
    emit(event('tool_result', 4, { toolCallId: 'late-call', name: 'file_read', output: 'late output', status: 'done' }))
    emit(event('run_file_changed', 5, {
      path: 'a.ts', source: 'file_write', state: 'modified', added: 1, removed: 0, recorded: true,
    }))

    expect(store.toolCalls.m).toBeUndefined()
    expect(useMessageOutputsStore().entries['c:m']).toBe(terminalOutputs)
    expect(terminalOutputs?.running).toBe(false)
    expect(terminalOutputs?.liveFiles).toEqual({})
  })

  it('切换会话释放旧会话重状态，活跃 Run 会话保留', async () => {
    const detail = (id: string) => ({ id, title: id, modelRef: 'p::m', projectId: '', workspacePath: '', workspaceMode: 'unbound',
      effectiveWorkspace: '', presetId: 'standard', pinned: false, updatedAt: '2026-12-05T10:00:00Z', systemPrompt: '' }) as ConversationDTO
    vi.mocked(ChatService.GetConversation).mockImplementation(id => Object.assign(Promise.resolve(detail(id)), {
      cancel: () => {}, cancelOn: () => {},
    }) as any)
    vi.mocked(ChatService.ListMessages).mockResolvedValue([])
    const store = useConversationStore()
    store.activeId = 'c'
    store.conversationDetails.c = detail('c')
    store.messages.c = [{ id: 'm', role: 'assistant', runId: 'r', createdAt: '', status: 'done', parts: [] }]
    store.thinking.m = { buffer: '历史思考' }

    await store.selectConversation('other')
    expect(store.messages.c).toBeUndefined()
    expect(store.conversationDetails.c).toBeUndefined()
    expect(store.thinking.m).toBeUndefined()

    store.activeId = 'c'
    store.messages.c = [{ id: 'active', role: 'assistant', runId: 'active-run', createdAt: '', status: 'streaming', parts: [] }]
    store.foreground.c = { runId: 'active-run', messageId: 'active', awaitingAuthorization: false, stopping: false,
      earlyEvents: [], earlyEventsBytes: 0, reconcileToken: {} }
    await store.selectConversation('other')
    expect(store.messages.c).toBeUndefined()
    expect(store.foreground.c?.runId).toBe('active-run')
  })

  it('后台任务修订事件不误释放仍在运行的消息缓存', async () => {
    const store = useConversationStore()
    store.activeId = 'other'
    store.messages.c = [{ id: 'm', role: 'assistant', runId: 'r', createdAt: '', status: 'streaming', parts: [] }]
    store.foreground.c = { runId: 'r', messageId: 'm', awaitingAuthorization: false, stopping: false,
      earlyEvents: [], earlyEventsBytes: 0, reconcileToken: {} }
    useConversationTasksStore().lists.c = [{
      id: 'task', conversationId: 'c', status: 'running', activeRunId: 'r', revision: 1,
    }] as any
    store.startListening()

    emit(event('conversation_task_changed', 1, { taskId: 'task', revision: 2 }))
    for (let index = 0; index < 4; index++) await Promise.resolve()

    expect(store.messages.c).toHaveLength(1)
    expect(store.foreground.c?.runId).toBe('r')
  })

  it('后台 Run 终态后释放非活跃会话重缓存', async () => {
    vi.mocked(ChatService.ListMessages).mockReturnValue(new Promise(() => {}) as unknown as ReturnType<typeof ChatService.ListMessages>)
    const store = useConversationStore()
    store.activeId = 'other'
    store.messages.c = [{ id: 'm', role: 'assistant', runId: 'r', createdAt: '', status: 'streaming', parts: [] }]
    store.foreground.c = { runId: 'r', messageId: 'm', awaitingAuthorization: false, stopping: false,
      earlyEvents: [], earlyEventsBytes: 0, reconcileToken: {} }
    store.subagents.m = [{ childRunId: 'child', childConversationId: 'cc', brief: '子任务', status: 'running' }]
    useConversationTasksStore().lists.c = [{
      id: 'task', conversationId: 'c', status: 'running', activeRunId: 'r', revision: 1,
    }] as any
    store.startListening()

    emit(event('done', 2, { status: 'done' }))
    for (let index = 0; index < 6; index++) await Promise.resolve()

    expect(store.messages.c).toBeUndefined()
    expect(store.subagents.m).toBeUndefined()
  })

  it('后台会话保留 Run 对账，不依赖切回当前会话', async () => {
    vi.useFakeTimers()
    vi.stubGlobal('window', { setTimeout, clearTimeout })
    const store = useConversationStore()
    store.activeId = 'other'
    store.foreground.c = { runId: 'r', messageId: 'm', awaitingAuthorization: false, stopping: false,
      earlyEvents: [], earlyEventsBytes: 0, reconcileToken: {} }

    store.retryRunReconcile('c')
    await vi.advanceTimersByTimeAsync(2_000)

    expect(ChatService.IsGenerating).toHaveBeenCalledWith('c')
    expect(store.foreground.c?.runId).toBe('r')
  })

  it('后台对账只查询指定 Run 的消息终态', async () => {
    vi.useFakeTimers()
    vi.stubGlobal('window', { setTimeout, clearTimeout })
    vi.mocked(ChatService.IsGenerating).mockResolvedValue(false)
    vi.mocked(ChatService.GetRunMessageStatus).mockResolvedValue('done')
    const store = useConversationStore()
    store.activeId = 'other'
    store.foreground.c = { runId: 'r', messageId: 'm', awaitingAuthorization: false, stopping: false,
      earlyEvents: [], earlyEventsBytes: 0, reconcileToken: {} }

    store.retryRunReconcile('c')
    await vi.advanceTimersByTimeAsync(2_000)

    expect(ChatService.GetRunMessageStatus).toHaveBeenCalledWith('c', 'r')
    expect(ChatService.ListMessages).not.toHaveBeenCalled()
    expect(store.foreground.c).toBeUndefined()
  })

  it('旧后台对账回包不清理同会话的新 Run', async () => {
    vi.useFakeTimers()
    vi.stubGlobal('window', { setTimeout, clearTimeout })
    let resolveGenerating!: (value: boolean) => void
    vi.mocked(ChatService.IsGenerating).mockReturnValue(new Promise<boolean>((resolve) => { resolveGenerating = resolve }) as unknown as ReturnType<typeof ChatService.IsGenerating>)
    vi.mocked(ChatService.GetRunMessageStatus).mockResolvedValue('done')
    const store = useConversationStore()
    store.activeId = 'other'
    store.foreground.c = { runId: 'r', messageId: 'm', awaitingAuthorization: false, stopping: false,
      earlyEvents: [], earlyEventsBytes: 0, reconcileToken: { old: true } }

    store.retryRunReconcile('c')
    await vi.advanceTimersByTimeAsync(2_000)
    store.foreground.c = { runId: 'new-run', messageId: 'new-message', awaitingAuthorization: false, stopping: false,
      earlyEvents: [], earlyEventsBytes: 0, reconcileToken: { current: true } }
    resolveGenerating(false)
    for (let index = 0; index < 6; index++) await Promise.resolve()

    expect(store.foreground.c?.runId).toBe('new-run')
    expect(store.foreground.c?.messageId).toBe('new-message')
  })

  it('未认领事件按 TTL 和全局字节预算回收，终态清理计数', async () => {
    vi.useFakeTimers()
    vi.stubGlobal('window', { setTimeout, clearTimeout, setInterval, clearInterval })
    const store = useConversationStore()
    store.activeId = 'other'
    store.startListening()

    emit(event('delta', 1, { text: 'early' }))
    let stats = store.getUnclaimedQueueEventStats()
    expect(stats.buckets).toBe(1)
    expect(stats.bytes).toBeGreaterThan(0)

    vi.advanceTimersByTime(60_000)
    stats = store.getUnclaimedQueueEventStats()
    expect(stats.buckets).toBe(0)
    expect(stats.bytes).toBe(0)

    emit(event('delta', 2, { text: 'x'.repeat(600_000) }))
    stats = store.getUnclaimedQueueEventStats()
    expect(stats.buckets).toBe(0)

    for (let index = 0; index < 10; index++) {
      emit({ ...event('delta', index + 3, { text: 'x'.repeat(200_000) }), messageId: `m-${index}` })
    }
    stats = store.getUnclaimedQueueEventStats()
    expect(stats.buckets).toBeLessThanOrEqual(3)
    expect(stats.bytes).toBeLessThanOrEqual(1024 * 1024)

    const bucketsBeforeTerminal = stats.buckets
    emit({ ...event('done', 20, { status: 'done' }), messageId: 'm-9' })
    stats = store.getUnclaimedQueueEventStats()
    expect(stats.buckets).toBe(Math.max(0, bucketsBeforeTerminal - 1))
    expect(stats.bytes).toBeLessThanOrEqual(1024 * 1024)
  })

  it('读取未认领事件时再次执行 TTL 检查', async () => {
    vi.useFakeTimers()
    vi.stubGlobal('window', { setTimeout, clearTimeout, setInterval, clearInterval })
    vi.mocked(ChatService.GetChatQueue).mockResolvedValue({
      conversationId: 'c', revision: 1, paused: false, items: [], activeRunId: 'r', activeMessageId: 'm',
      canSubmit: true, canSteer: true, canQueueAttachments: true,
    })
    const store = useConversationStore()
    store.activeId = 'other'
    store.startListening()

    const startedAt = Date.now()
    emit(event('delta', 1, { text: 'expired' }))
    vi.advanceTimersByTime(59_000)
    vi.clearAllTimers()
    vi.setSystemTime(startedAt + 61_000)
    expect(Date.now()).toBeGreaterThanOrEqual(startedAt + 60_000)
    emit(event('chat_queue_changed', 2, { revision: 1, activeRunId: 'r', activeMessageId: 'm' }))
    for (let index = 0; index < 4; index++) await Promise.resolve()

    expect(store.streaming.m?.buffer).toBe('')
    expect(store.getUnclaimedQueueEventStats().buckets).toBe(0)
  })

  it('切回会话后按持久终态释放遗留 foreground', async () => {
    const detail = (id: string) => ({ id, title: id, modelRef: 'p::m', projectId: '', workspacePath: '', workspaceMode: 'unbound',
      effectiveWorkspace: '', presetId: 'standard', pinned: false, updatedAt: '2026-12-05T10:00:00Z', systemPrompt: '' }) as ConversationDTO
    vi.mocked(ChatService.GetConversation).mockImplementation(id => Object.assign(Promise.resolve(detail(id)), {
      cancel: () => {}, cancelOn: () => {},
    }) as any)
    vi.mocked(ChatService.ListMessages).mockResolvedValue([{
      id: 'm', role: 'assistant', runId: 'r', createdAt: '', status: 'done', parts: [],
    }] as any)
    const store = useConversationStore()
    store.activeId = 'other'
    store.foreground.c = { runId: 'r', messageId: 'm', awaitingAuthorization: false, stopping: false,
      earlyEvents: [], earlyEventsBytes: 0, reconcileToken: {} }

    await store.selectConversation('c')

    expect(store.foreground.c).toBeUndefined()
    expect(store.messages.c?.[0].status).toBe('done')
  })

  it('切回会话先恢复对账，不被缓慢消息重载阻塞', async () => {
    vi.useFakeTimers()
    vi.stubGlobal('window', { setTimeout, clearTimeout })
    const detail = (id: string) => ({ id, title: id, modelRef: 'p::m', projectId: '', workspacePath: '', workspaceMode: 'unbound',
      effectiveWorkspace: '', presetId: 'standard', pinned: false, updatedAt: '2026-12-05T10:00:00Z', systemPrompt: '' }) as ConversationDTO
    vi.mocked(ChatService.GetConversation).mockImplementation(id => Object.assign(Promise.resolve(detail(id)), {
      cancel: () => {}, cancelOn: () => {},
    }) as any)
    let resolveMessages!: (value: unknown[]) => void
    vi.mocked(ChatService.ListMessages).mockReturnValue(new Promise((resolve) => { resolveMessages = resolve }) as unknown as ReturnType<typeof ChatService.ListMessages>)
    const store = useConversationStore()
    store.activeId = 'other'
    store.messages.c = [{ id: 'm', role: 'assistant', runId: 'r', createdAt: '', status: 'streaming', parts: [] }]
    store.foreground.c = { runId: 'r', messageId: 'm', awaitingAuthorization: false, stopping: false,
      earlyEvents: [], earlyEventsBytes: 0, reconcileToken: {} }

    const selecting = store.selectConversation('c')
    await Promise.resolve()
    await vi.advanceTimersByTimeAsync(2_000)
    expect(ChatService.IsGenerating).toHaveBeenCalledWith('c')

    resolveMessages([])
    await selecting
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

  it('会话重载只清理本次消息的思考，不误删其他活跃会话', async () => {
    vi.mocked(ChatService.ListMessages).mockResolvedValue([{
      id: 'm', role: 'assistant', runId: 'r', createdAt: '', status: 'done', parts: [],
    }] as any)
    const store = useConversationStore()
    store.thinking.m = { buffer: '本次历史思考' }
    store.thinking.other = { buffer: '其他会话实时思考' }

    await store.reloadMessages('c')

    expect(store.thinking.m).toBeUndefined()
    expect(store.thinking.other).toEqual({ buffer: '其他会话实时思考' })
  })

  it('Run 对账达到 8 次后停止并保留手动重试状态', async () => {
    vi.useFakeTimers()
    vi.stubGlobal('window', { setTimeout, clearTimeout })
    const store = useConversationStore()
    store.activeId = 'c'
    store.foreground.c = { runId: 'r', messageId: 'm', awaitingAuthorization: false, stopping: false,
      earlyEvents: [], earlyEventsBytes: 0, reconcileToken: {} }
    store.retryRunReconcile('c')
    await vi.advanceTimersByTimeAsync(149_000)
    expect(ChatService.IsGenerating).toHaveBeenCalledTimes(8)
    expect(store.reconcileExhausted.m).toBe(true)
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
    vi.mocked(ChatService.GetRunMessageStatus).mockResolvedValue('streaming')
    vi.mocked(ChatService.IsGenerating).mockResolvedValue(true)
    vi.mocked(RunResultService.GetRunSubagents).mockResolvedValue([])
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

  it('批量子任务实时事件保留锚点与 batchIndex，并按输入顺序排列', () => {
    const store = useConversationStore()
    store.activeId = 'c'
    store.startListening()

    emit(event('subagent_start', 1, {
      childRunId: 'child-b', childConversationId: 'cc-b', brief: '任务B',
      progressBatchId: 'batch-1', progressCallId: 'call-batch', batchIndex: 1,
    }))
    emit(event('subagent_start', 2, {
      childRunId: 'child-a', childConversationId: 'cc-a', brief: '任务A',
      progressBatchId: 'batch-1', progressCallId: 'call-batch', batchIndex: 0,
    }))

    expect(store.subagents.m.map((subagent) => subagent.childRunId)).toEqual(['child-a', 'child-b'])
    expect(store.subagents.m[0]).toMatchObject({
      progressBatchId: 'batch-1', progressCallId: 'call-batch', batchIndex: 0,
    })
  })

  it('重进会话从批量摘要恢复锚点与顺序，不依赖实时缓存', async () => {
    vi.mocked(ChatService.ListMessages).mockResolvedValue([{
      id: 'm', role: 'assistant', runId: 'r', status: 'done', createdAt: '', parts: [],
      progress: {
        conversationId: 'c', runId: 'r', messageId: 'm', version: 1, revision: 4, finalized: true,
        parts: [{
          id: 'batch-1', kind: 'tools', text: '', thinking: '', ordinal: 1, revision: 1,
          committedLength: 0, sealed: true, breakBefore: false,
          calls: [{ id: 'call-batch', tool: 'task_batch', label: 'task_batch', status: 'succeeded', reason: '', ordinal: 1, revision: 1, started: true }],
        }],
      },
    }] as any)
    vi.mocked(RunResultService.GetRunSubagents).mockResolvedValue([
      {
        parentRunId: 'r', childRunId: 'child-b', childConversationId: 'cc-b', brief: '任务B', status: 'done', summary: '完成B',
        progressBatchId: 'batch-1', progressCallId: 'call-batch', batchIndex: 1,
      },
      {
        parentRunId: 'r', childRunId: 'child-a', childConversationId: 'cc-a', brief: '任务A', status: 'done', summary: '完成A',
        progressBatchId: 'batch-1', progressCallId: 'call-batch', batchIndex: 0,
      },
    ] as RunSubagentDTO[])
    const store = useConversationStore()

    await store.reloadMessages('c')

    await vi.waitFor(() => {
      expect(store.subagents.m?.map((subagent) => subagent.childRunId)).toEqual(['child-a', 'child-b'])
    })
    expect(store.subagents.m[0]).toMatchObject({
      status: 'done', summary: '完成A', progressBatchId: 'batch-1', progressCallId: 'call-batch', batchIndex: 0,
    })
    expect(RunResultService.GetRunSubagents).toHaveBeenCalledOnce()
    expect(RunResultService.GetRunSubagents).toHaveBeenCalledWith('c', ['r'])
    expect(RunResultService.GetRunEvents).not.toHaveBeenCalled()
  })

  it('多条历史消息共用一次批量摘要请求，并按父 Run 分组', async () => {
    vi.mocked(ChatService.ListMessages).mockResolvedValue([
      {
        id: 'm1', role: 'assistant', runId: 'r1', status: 'done', createdAt: '', parts: [],
        progress: {
          conversationId: 'c', runId: 'r1', messageId: 'm1', version: 1, revision: 1, finalized: true,
          parts: [{
            id: 'batch-1', kind: 'tools', text: '', thinking: '', ordinal: 1, revision: 1,
            committedLength: 0, sealed: true, breakBefore: false,
            calls: [{ id: 'call-1', tool: 'task', label: 'task', status: 'succeeded', reason: '', ordinal: 1, revision: 1, started: true }],
          }],
        },
      },
      {
        id: 'm2', role: 'assistant', runId: 'r2', status: 'done', createdAt: '', parts: [],
        progress: {
          conversationId: 'c', runId: 'r2', messageId: 'm2', version: 1, revision: 1, finalized: true,
          parts: [{
            id: 'batch-2', kind: 'tools', text: '', thinking: '', ordinal: 1, revision: 1,
            committedLength: 0, sealed: true, breakBefore: false,
            calls: [{ id: 'call-2', tool: 'task_batch', label: 'task_batch', status: 'succeeded', reason: '', ordinal: 1, revision: 1, started: true }],
          }],
        },
      },
    ] as any)
    vi.mocked(RunResultService.GetRunSubagents).mockResolvedValue([
      { parentRunId: 'r1', childRunId: 'child-1', childConversationId: 'cc-1', brief: '任务一', status: 'done' },
      { parentRunId: 'r2', childRunId: 'child-2', childConversationId: 'cc-2', brief: '任务二', status: 'running' },
    ] as RunSubagentDTO[])
    const store = useConversationStore()

    await store.reloadMessages('c')

    await vi.waitFor(() => {
      expect(store.subagents.m1?.[0].childRunId).toBe('child-1')
      expect(store.subagents.m2?.[0].status).toBe('unknown')
    })
    expect(RunResultService.GetRunSubagents).toHaveBeenCalledOnce()
    expect(RunResultService.GetRunSubagents).toHaveBeenCalledWith('c', ['r1', 'r2'])
  })

  it('父 Run 终态将未收敛子任务置为结果未知，迟到结束事件可覆盖', async () => {
    vi.mocked(ChatService.ListMessages).mockResolvedValue([])
    const store = useConversationStore()
    store.activeId = 'c'
    store.messages.c = [{ id: 'm', role: 'assistant', runId: 'r', status: 'streaming', createdAt: '', parts: [] }] as any
    store.streaming.m = { buffer: '', status: 'streaming', lastSeq: 0 }
    store.startListening()

    emit(event('subagent_start', 1, { childRunId: 'child-1', childConversationId: 'cc-1', brief: '检索' }))
    store.openSubagentDetail('c', store.subagents.m[0])
    emit(event('done', 2, { status: 'done' }))
    expect(store.subagents.m[0].status).toBe('unknown')
    expect(store.subagentDetail?.subagent.status).toBe('unknown')

    emit(event('subagent_end', 3, { childRunId: 'child-1', status: 'done', summary: '真实结束结果' }))
    expect(store.subagents.m[0]).toMatchObject({ status: 'done', summary: '真实结束结果' })
  })

  it('父 Run 终态后仍可恢复仅携带结束事件的子任务', () => {
    const store = useConversationStore()
    store.activeId = 'c'
    store.streaming.m = { buffer: '', status: 'streaming', lastSeq: 0 }
    store.startListening()
    emit(event('done', 1, { status: 'done' }))

    emit(event('subagent_end', 2, {
      childRunId: 'child-end-only', childConversationId: 'cc-end', brief: '仅结束事件',
      status: 'failed', failureCode: 'provider_timeout', summary: '子任务未完成：模型超时',
    }))
    expect(store.subagents.m?.[0]).toMatchObject({
      childRunId: 'child-end-only', status: 'failed', failureCode: 'provider_timeout', summary: '子任务未完成：模型超时',
    })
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
})

describe('新建对话作用域', () => {
  let pinia: Pinia

  const detail = (id: string, projectId = '') => ({
    id, title: '新对话', modelRef: 'p::m', projectId, workspacePath: '', workspaceMode: projectId ? 'bound' : 'unbound',
    effectiveWorkspace: '', presetId: 'standard', pinned: false, createdAt: '2026-12-05T10:00:00Z', updatedAt: '2026-12-05T10:00:00Z', systemPrompt: '',
  }) as ConversationDTO
  const project = (id: string, closed = false) => ({ id, name: id, path: `C:/${id}`, closed, createdAt: '', updatedAt: '' })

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
    vi.mocked(ChatService.GetConversation).mockImplementation(id => Object.assign(Promise.resolve(detail(id)), {
      cancel: () => {}, cancelOn: () => {},
    }) as any)
  })

  afterEach(() => {
    vi.clearAllTimers()
    vi.useRealTimers()
    vi.unstubAllGlobals()
    disposePinia(pinia)
  })

  it('全局新建在激活对话属于打开的项目时进入该项目', async () => {
    useProjectStore().projects = [project('p1')]
    const store = useConversationStore()
    store.activeId = 'c1'
    store.conversationDetails.c1 = detail('c1', 'p1')
    vi.mocked(ProjectService.CreateProjectConversation).mockResolvedValue(detail('p1-new', 'p1'))

    const conversation = await store.createConversation('p::m')

    expect(ProjectService.CreateProjectConversation).toHaveBeenCalledWith('p1', 'p::m', '')
    expect(ChatService.CreateConversation).not.toHaveBeenCalled()
    expect(conversation?.id).toBe('p1-new')
    expect(store.activeId).toBe('p1-new')
  })

  it('激活对话不属于打开的项目时全局新建回到独立对话区', async () => {
    useProjectStore().projects = [project('p1', true)]
    const store = useConversationStore()
    store.activeId = 'c1'
    store.conversationDetails.c1 = detail('c1', 'p1')
    vi.mocked(ChatService.CreateConversation).mockResolvedValue(detail('d-new'))

    const conversation = await store.createConversation('p::m')

    expect(ChatService.CreateConversation).toHaveBeenCalledWith('p::m', '')
    expect(ProjectService.CreateProjectConversation).not.toHaveBeenCalled()
    expect(conversation?.id).toBe('d-new')
  })

  it('「对话」分区新建固定落在独立对话区，不跟随当前项目', async () => {
    useProjectStore().projects = [project('p1')]
    const store = useConversationStore()
    store.activeId = 'c1'
    store.conversationDetails.c1 = detail('c1', 'p1')
    vi.mocked(ChatService.CreateConversation).mockResolvedValue(detail('d-new'))

    await store.createDialogueConversation('p::m')

    expect(ChatService.CreateConversation).toHaveBeenCalledWith('p::m', '')
    expect(ProjectService.CreateProjectConversation).not.toHaveBeenCalled()
  })

  it('项目内新建固定使用指定项目', async () => {
    const store = useConversationStore()
    vi.mocked(ProjectService.CreateProjectConversation).mockResolvedValue(detail('p2-new', 'p2'))

    const conversation = await store.createProjectConversation('p2', 'p::m', 'standard')

    expect(ProjectService.CreateProjectConversation).toHaveBeenCalledWith('p2', 'p::m', 'standard')
    expect(conversation?.id).toBe('p2-new')
  })
})

describe('composer reasoning effort choices', () => {
  let pinia: Pinia

  beforeEach(() => {
    pinia = createPinia()
    setActivePinia(pinia)
  })

  afterEach(() => {
    disposePinia(pinia)
  })

  it('按会话与模型保留推理等级，并支持恢复模型默认', () => {
    const store = useConversationStore()

    store.setReasoningEffort('c1', 'p::m', 'high')

    expect(store.reasoningEffortFor('c1', 'p::m')).toBe('high')
    expect(store.reasoningEffortFor('c1', 'p::other')).toBe('')
    expect(store.reasoningEffortFor('c2', 'p::m')).toBe('')

    store.setReasoningEffort('c1', 'p::m', '')
    expect(store.reasoningEffortFor('c1', 'p::m')).toBe('')
  })

  it('切换会话或模型后重新读取对应选择，不串用其他组合', () => {
    const store = useConversationStore()
    store.setReasoningEffort('c1', 'p::m', 'high')
    store.setReasoningEffort('c1', 'p::other', 'low')
    store.setReasoningEffort('c2', 'p::m', 'medium')

    store.activeId = 'c1'
    expect(store.reasoningEffortFor(store.activeId, 'p::m')).toBe('high')
    expect(store.reasoningEffortFor(store.activeId, 'p::other')).toBe('low')

    store.activeId = 'c2'
    expect(store.reasoningEffortFor(store.activeId, 'p::m')).toBe('medium')
    expect(store.reasoningEffortFor(store.activeId, 'p::other')).toBe('')
  })

  it('删除会话时清理其推理等级，不影响其他会话', async () => {
    vi.mocked(ChatService.DeleteConversation).mockResolvedValue(undefined)
    const store = useConversationStore()
    store.activeId = 'c2'
    store.setReasoningEffort('c1', 'p::m', 'high')
    store.setReasoningEffort('c2', 'p::m', 'medium')

    await store.deleteConversation('c1')

    expect(store.reasoningEffortFor('c1', 'p::m')).toBe('')
    expect(store.reasoningEffortFor('c2', 'p::m')).toBe('medium')
  })
})
