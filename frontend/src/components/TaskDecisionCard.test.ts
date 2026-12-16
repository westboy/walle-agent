import { createSSRApp, defineComponent, h } from 'vue'
import { renderToString } from 'vue/server-renderer'
import { describe, expect, it, vi } from 'vitest'
import type { ConversationTaskDTO } from '@/api'
import TaskDecisionCard from './TaskDecisionCard.vue'

vi.mock('naive-ui', () => ({ useMessage: () => ({ error: vi.fn() }) }))
vi.mock('@/stores/conversation', () => ({ useConversationStore: () => ({ busy: false }) }))
vi.mock('@/stores/conversationTasks', () => ({
  useConversationTasksStore: () => ({ currentRevision: () => true, refresh: vi.fn(), resolveOperation: vi.fn() }),
}))

function taskWithOperation(evidenceStale: boolean): ConversationTaskDTO {
  return {
    id: 'task-1',
    conversationId: 'conversation-1',
    title: '文件任务',
    objective: '完成文件',
    completionCriteria: '完成',
    source: 'chat',
    status: 'ready',
    stopReason: '',
    revision: 1,
    activeRunId: '',
    lastRunId: 'run-1',
    planId: '',
    goalId: '',
    checkpointSummary: '',
    progress: { total: 1, completed: 1, inProgress: 0, pending: 0, needsReview: 0 },
    recovery: {
      kind: 'continue_work', reasonCode: '', primaryAction: 'continue',
      secondaryActions: [], allowedActions: ['continue'],
    },
    workItems: [],
    operations: [{
      id: 'operation-1', runId: 'run-1', tool: 'file_write', status: 'succeeded', scope: 'receipt.txt',
      evidence: '文件写入完成', retryOf: '', acceptedFailure: false, superseded: false,
      evidenceStale, reviewRequired: false,
    }],
  } as ConversationTaskDTO
}

async function render(task: ConversationTaskDTO): Promise<string> {
  const app = createSSRApp(TaskDecisionCard, { task })
  const wrapper = defineComponent({ setup(_, { slots }) { return () => h('span', slots.default?.()) } })
  app.component('NButton', wrapper)
  return renderToString(app)
}

describe('任务决策卡历史回执', () => {
  it('明确标记历史回执已过期', async () => {
    const html = await render(taskWithOperation(true))
    expect(html).toContain('历史回执已过期')
    expect(html).toContain('receipt.txt')
  })

  it('不过期时不显示历史回执标签', async () => {
    const html = await render(taskWithOperation(false))
    expect(html).not.toContain('历史回执已过期')
  })
})
