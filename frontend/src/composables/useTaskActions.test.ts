import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { ConversationTaskDTO } from '@/api'

const mocks = vi.hoisted(() => ({
  continueTask: vi.fn(),
  upsertConversation: vi.fn(),
  chooseAndBind: vi.fn(),
  markStarting: vi.fn(),
  finishRequest: vi.fn(),
  clearResume: vi.fn(),
  refresh: vi.fn(),
  clearStarting: vi.fn(),
  requestId: vi.fn(),
  requestResume: vi.fn(),
  end: vi.fn(),
  fullAccessSessionFor: vi.fn(),
  openRun: vi.fn(),
}))

vi.mock('@/stores/conversation', () => ({
  useConversationStore: () => ({
    continueTask: mocks.continueTask,
    upsertConversation: mocks.upsertConversation,
  }),
}))
vi.mock('@/stores/conversationTasks', () => ({
  useConversationTasksStore: () => ({
    markStarting: mocks.markStarting,
    finishRequest: mocks.finishRequest,
    clearResume: mocks.clearResume,
    refresh: mocks.refresh,
    clearStarting: mocks.clearStarting,
    requestId: mocks.requestId,
    requestResume: mocks.requestResume,
    end: mocks.end,
  }),
}))
vi.mock('@/stores/project', () => ({
  useProjectStore: () => ({ chooseAndBind: mocks.chooseAndBind }),
}))
vi.mock('@/stores/fullAccess', () => ({
  useFullAccessStore: () => ({ sessionFor: mocks.fullAccessSessionFor }),
}))
vi.mock('@/stores/workspace', () => ({
  useWorkspaceStore: () => ({ openRun: mocks.openRun }),
}))

import { useTaskActions } from './useTaskActions'

function task(): ConversationTaskDTO {
  return {
    id: 'task-1', conversationId: 'conversation-1', title: '测试任务', objective: '执行命令',
    completionCriteria: '', source: 'chat', status: 'ready', stopReason: '', revision: 1,
    activeRunId: '', lastRunId: 'run-1', planId: '', goalId: '', checkpointSummary: '',
    progress: { total: 1, completed: 0, inProgress: 1, pending: 0, needsReview: 0 },
    recovery: {
      kind: 'bind_workspace', reasonCode: 'workspace_unbound', primaryAction: 'bind_workspace',
      secondaryActions: ['supplement'], allowedActions: ['bind_workspace', 'supplement', 'view_run', 'end'],
    },
    workItems: [], operations: [],
  } as ConversationTaskDTO
}

function actions() {
  return useTaskActions({
    conversationId: () => 'conversation-1',
    modelRef: () => 'p::m',
    presetId: () => 'standard',
    approvalMode: () => 'balanced',
    focusComposer: vi.fn(),
    locateSource: vi.fn(),
    openSettings: vi.fn(),
  })
}

describe('task workspace binding action', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mocks.requestId.mockReturnValue('request-1')
    mocks.refresh.mockResolvedValue(undefined)
    mocks.continueTask.mockResolvedValue({ runId: 'run-2' })
    mocks.fullAccessSessionFor.mockReturnValue(undefined)
  })

  it('binds a workspace and immediately continues the task', async () => {
    const bound = { id: 'conversation-1', workspaceMode: 'bound', workspacePath: 'F:/work' }
    mocks.chooseAndBind.mockResolvedValue(bound)
    await actions().execute('bind_workspace', task())
    expect(mocks.chooseAndBind).toHaveBeenCalledWith('conversation-1')
    expect(mocks.upsertConversation).toHaveBeenCalledWith(bound)
    expect(mocks.continueTask).toHaveBeenCalledWith(expect.objectContaining({ taskId: 'task-1' }), expect.objectContaining({
      requestId: 'request-1', content: '继续', modelRef: 'p::m', presetId: 'standard',
    }))
  })

  it('does not start a Run when directory selection is cancelled', async () => {
    mocks.chooseAndBind.mockResolvedValue(null)
    await actions().execute('bind_workspace', task())
    expect(mocks.continueTask).not.toHaveBeenCalled()
  })
})

describe('task end action', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mocks.end.mockResolvedValue(undefined)
  })
  afterEach(() => vi.unstubAllGlobals())

  it('confirms once and submits the current revision', async () => {
    const confirm = vi.fn(() => true)
    vi.stubGlobal('window', { confirm })
    const current = task()
    await actions().execute('end', current)
    expect(confirm).toHaveBeenCalledTimes(1)
    expect(mocks.end).toHaveBeenCalledTimes(1)
    expect(mocks.end).toHaveBeenCalledWith(current)
  })

  it('does not submit when confirmation is cancelled', async () => {
    vi.stubGlobal('window', { confirm: vi.fn(() => false) })
    await actions().execute('end', task())
    expect(mocks.end).not.toHaveBeenCalled()
  })
})

describe('task supplement action', () => {
  it('keeps supplement as the explicit resume action', async () => {
    vi.clearAllMocks()
    const current = task()
    current.recovery.allowedActions = ['view_run', 'supplement', 'end']
    await actions().execute('supplement', current)
    expect(mocks.requestResume).toHaveBeenCalledWith(current, 'supplement')
  })
})

describe('task view_run action', () => {
  beforeEach(() => vi.clearAllMocks())

  it('opens the run detail panel directly when lastRunId exists', async () => {
    const locateSource = vi.fn()
    const handler = useTaskActions({
      conversationId: () => 'conversation-1',
      modelRef: () => 'p::m',
      presetId: () => 'standard',
      approvalMode: () => 'balanced',
      focusComposer: vi.fn(),
      locateSource,
      openSettings: vi.fn(),
    })
    await handler.execute('view_run', task())
    expect(mocks.openRun).toHaveBeenCalledWith('run-1')
    expect(locateSource).not.toHaveBeenCalled()
  })

  it('falls back to locating the source message when lastRunId is empty', async () => {
    const locateSource = vi.fn()
    const handler = useTaskActions({
      conversationId: () => 'conversation-1',
      modelRef: () => 'p::m',
      presetId: () => 'standard',
      approvalMode: () => 'balanced',
      focusComposer: vi.fn(),
      locateSource,
      openSettings: vi.fn(),
    })
    const current = task()
    current.lastRunId = ''
    await handler.execute('view_run', current)
    expect(mocks.openRun).not.toHaveBeenCalled()
    expect(locateSource).toHaveBeenCalledWith(current)
  })
})

describe('task end action concurrency', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    vi.stubGlobal('window', { confirm: vi.fn(() => true) })
  })
  afterEach(() => vi.unstubAllGlobals())

  it('does not submit twice while the first end request is still pending', async () => {
    let finish: (() => void) | undefined
    mocks.end.mockReturnValue(new Promise<void>(resolve => { finish = resolve }))
    const handler = actions()
    const current = task()
    const first = handler.execute('end', current)
    const second = handler.execute('end', current)
    expect(window.confirm).toHaveBeenCalledTimes(1)
    expect(mocks.end).toHaveBeenCalledTimes(1)
    finish?.()
    await Promise.all([first, second])
    expect(mocks.end).toHaveBeenCalledTimes(1)
  })
})
