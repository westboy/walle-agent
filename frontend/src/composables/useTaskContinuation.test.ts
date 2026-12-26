import { createPinia, disposePinia, setActivePinia, type Pinia } from 'pinia'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { ChatService, type ConversationTaskDTO } from '@/api'
import { useConversationTasksStore } from '@/stores/conversationTasks'
import { useTaskContinuation } from './useTaskContinuation'

vi.mock('@/api', () => ({
  ChatService: {
    ListConversationTasks: vi.fn(),
  },
}))

function task(revision = 1, allowedActions: ConversationTaskDTO['recovery']['allowedActions'] = ['continue', 'supplement']): ConversationTaskDTO {
  return {
    id: 'task-1', conversationId: 'conversation-1', title: '测试任务', objective: '执行',
    completionCriteria: '', source: 'chat', status: 'ready', stopReason: '', revision,
    activeRunId: '', lastRunId: 'run-1', planId: '', goalId: '', checkpointSummary: '',
    progress: { total: 1, completed: 0, inProgress: 0, pending: 1, needsReview: 0 },
    recovery: { kind: 'continue_work', reasonCode: '', primaryAction: 'continue', secondaryActions: [], allowedActions },
    workItems: [], operations: [],
  } as ConversationTaskDTO
}

describe('task continuation stale target', () => {
  let pinia: Pinia

  beforeEach(() => {
    pinia = createPinia()
    setActivePinia(pinia)
    vi.clearAllMocks()
  })

  afterEach(() => disposePinia(pinia))

  it('marks the target stale after a revision change and keeps the explicit action on reselect', async () => {
    const store = useConversationTasksStore()
    const original = task(1)
    store.lists['conversation-1'] = [original]
    store.requestResume(original, 'supplement')
    const continuation = useTaskContinuation(() => 'conversation-1', () => true)
    expect(continuation.stale.value).toBe(false)

    const updated = task(2)
    store.lists['conversation-1'] = [updated]
    expect(continuation.stale.value).toBe(true)
    vi.mocked(ChatService.ListConversationTasks).mockResolvedValue([updated])
    await continuation.reselectTarget()

    expect(store.resumeTarget).toMatchObject({ taskId: 'task-1', revision: 2, action: 'supplement' })
    expect(continuation.stale.value).toBe(false)
  })

  it('never silently falls back to continue when the original action is no longer allowed', async () => {
    const store = useConversationTasksStore()
    const original = task(1)
    store.lists['conversation-1'] = [original]
    store.requestResume(original, 'supplement')
    const continuation = useTaskContinuation(() => 'conversation-1', () => true)
    const updated = task(2, ['continue'])
    vi.mocked(ChatService.ListConversationTasks).mockResolvedValue([updated])
    const result = await continuation.reselectTarget()
    expect(result).toEqual({ clearedReason: 'action_unavailable' })
    expect(store.resumeTarget).toBeNull()
  })

  it('clears the stale target when the task no longer exists after refresh', async () => {
    const store = useConversationTasksStore()
    const original = task(1)
    store.lists['conversation-1'] = [original]
    store.requestResume(original, 'continue')
    const continuation = useTaskContinuation(() => 'conversation-1', () => true)
    vi.mocked(ChatService.ListConversationTasks).mockResolvedValue([])
    const result = await continuation.reselectTarget()
    expect(result).toEqual({ clearedReason: 'task_missing' })
    expect(store.resumeTarget).toBeNull()
    expect(continuation.target.value).toBeNull()
  })
})
