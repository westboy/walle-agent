import { beforeEach, describe, expect, it, vi } from 'vitest'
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
  }),
}))
vi.mock('@/stores/project', () => ({
  useProjectStore: () => ({ chooseAndBind: mocks.chooseAndBind }),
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
