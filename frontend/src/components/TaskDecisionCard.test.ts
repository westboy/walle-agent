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
      evidenceStale, reviewRequired: false, awaitingVerification: false,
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
  it('只显示后端允许的冲突处置，不将拒绝误报为未知结果', async () => {
    const task = taskWithOperation(false)
    Object.assign(task.recovery, { kind: 'review_operations', primaryAction: 'review',
      reasonCode: 'write_conflict', allowedActions: ['review', 'end'] })
    Object.assign(task.operations[0], { status: 'failed', conflictVersion: 'a'.repeat(64),
      reviewActions: ['accepted_failure', 'retry_authorized'] })
    const html = await render(task)
    expect(html).toContain('允许按此版本重试一次')
    expect(html).toContain('接受本次失败')
    expect(html).toContain('结束任务')
    expect(html).not.toContain('已生效')
    expect(html).not.toContain('继续执行')
    task.operations[0].reviewActions = ['accepted_failure']
    expect(await render(task)).not.toContain('重试一次')
  })
  it('明确标记相关文件已有变化', async () => {
    const html = await render(taskWithOperation(true))
    expect(html).toContain('相关文件已有变化')
    expect(html).toContain('receipt.txt')
  })

  it('不过期时不显示历史回执标签', async () => {
    const html = await render(taskWithOperation(false))
    expect(html).not.toContain('历史回执已过期')
  })
})


describe('任务决策信息边界', () => {
  it('只显示用户向结果摘要，不显示原始 Evidence', async () => {
    const task = taskWithOperation(false)
    Object.assign(task.recovery, { kind: 'review_operations', primaryAction: 'review', allowedActions: ['review', 'end'] })
    Object.assign(task.operations[0], {
      status: 'unknown', evidence: '{"summary":"部署结果无法确认","private":"raw"}',
      resultSummary: '部署结果无法确认', reviewRequired: true,
      reviewActions: ['verified_applied', 'verified_not_applied', 'retry_authorized'],
    })
    const html = await render(task)
    expect(html).toContain('部署结果无法确认')
    expect(html).not.toContain('private')
    expect(html).not.toContain('{"summary"')
  })

  it('历史变化使用用户向说明', async () => {
    const html = await render(taskWithOperation(true))
    expect(html).toContain('相关文件已有变化')
    expect(html).not.toContain('历史回执已过期')
  })
})

describe('任务恢复动作', () => {
  it('普通写前拒绝显示核对并继续、补充、查看和结束入口', async () => {
    const task = taskWithOperation(false)
    Object.assign(task.recovery, {
      kind: 'verify_write', reasonCode: 'write_rejected', primaryAction: 'continue',
      allowedActions: ['continue', 'supplement', 'view_run', 'end'],
    })
    Object.assign(task.operations[0], { status: 'failed', awaitingVerification: true })
    const html = await render(task)
    expect(html).toContain('核对并继续')
    expect(html).toContain('待核对写入')
    expect(html).toContain('receipt.txt')
    expect(html).toContain('补充信息')
    expect(html).toContain('查看执行')
    expect(html).toContain('结束任务')
    expect(html).not.toContain('接受本次失败')
  })

  it('已核实未生效显示无需重做，不伪装成成功', async () => {
    const task = taskWithOperation(false)
    Object.assign(task.recovery, { kind: 'review_operations', primaryAction: 'review', allowedActions: ['review', 'end'] })
    Object.assign(task.operations[0], {
      status: 'verified_not_applied', reviewRequired: true,
      reviewActions: ['retry_authorized', 'no_retry_required'],
    })
    const html = await render(task)
    expect(html).toContain('无需重做')
    expect(html).not.toContain('已生效')
  })
})
