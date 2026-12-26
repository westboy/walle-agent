import { createSSRApp, defineComponent, h } from 'vue'
import { renderToString } from 'vue/server-renderer'
import { describe, expect, it, vi } from 'vitest'
import type { ConversationTaskDTO, MessageDTO } from '@/api'
import { taskDescription } from '@/composables/taskPresentation'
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

async function render(task: ConversationTaskDTO, source?: MessageDTO): Promise<string> {
  const app = createSSRApp(TaskDecisionCard, { task, source })
  const wrapper = defineComponent({ setup(_, { slots }) { return () => h('span', slots.default?.()) } })
  app.component('NButton', wrapper)
  return renderToString(app)
}

function errorSource(failureCode = 'internal'): MessageDTO {
  return { id: 'm-1', role: 'assistant', runId: 'run-1', createdAt: '', status: 'error', failureCode, parts: [] } as MessageDTO
}

describe('任务决策卡历史回执', () => {
  it('只显示后端允许的冲突处置，不将拒绝误报为未知结果', async () => {
    const task = taskWithOperation(false)
    Object.assign(task.recovery, { kind: 'review_operations', primaryAction: 'review',
      reasonCode: 'write_conflict', allowedActions: ['review', 'end'] })
    Object.assign(task.operations[0], { status: 'failed', conflictVersion: 'a'.repeat(64),
      reviewActions: ['accepted_failure', 'retry_authorized'] })
    const html = await render(task)
    expect(html).toContain('允许智能体重试一次')
    expect(html).toContain('接受本次失败')
    expect(html).toContain('结束任务')
    expect(html).not.toContain('已生效')
    expect(html).not.toContain('继续执行')
    expect(html).not.toContain('允许按此版本重试一次')
    task.operations[0].reviewActions = ['accepted_failure']
    expect(await render(task)).not.toContain('重试一次')
  })

  it('写冲突版本指纹不直接展示 64 位哈希，missing 与 unverified 文案保持专门说明', async () => {
    const task = taskWithOperation(false)
    Object.assign(task.recovery, { kind: 'review_operations', primaryAction: 'review',
      reasonCode: 'write_conflict', allowedActions: ['review', 'end'] })
    Object.assign(task.operations[0], { status: 'failed', conflictVersion: 'b'.repeat(64),
      reviewActions: ['retry_authorized'] })

    const hashHtml = await render(task)
    expect(hashHtml).not.toContain('b'.repeat(64))
    expect(hashHtml).not.toContain('SHA-256')
    expect(hashHtml).not.toContain('仅允许显式继续后重试原操作')
    expect(hashHtml).toContain('文件当前版本已变化，写入未执行；重试前会再次核对文件版本。')
    expect(hashHtml).toContain('允许智能体重试一次')

    task.operations[0].conflictVersion = 'missing'
    expect(await render(task)).toContain('冲突时文件不存在，重试前将再次检查。')
    task.operations[0].conflictVersion = 'unverified'
    task.operations[0].reviewActions = ['accepted_failure']
    const unverifiedHtml = await render(task)
    expect(unverifiedHtml).toContain('无法核验冲突时的版本，请先检查目标文件。')
    expect(unverifiedHtml).toContain('接受本次失败')
    expect(unverifiedHtml).not.toContain('重试一次')
  })
  it('历史过期回执不在决策卡中逐条展示', async () => {
    const html = await render(taskWithOperation(true))
    expect(html).not.toContain('相关文件已有变化')
    expect(html).not.toContain('receipt.txt')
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

  it('历史文件变化与工作区对账信息不在决策卡展示', async () => {
    const task = taskWithOperation(true)
    task.workspaceNotice = {
      summary: '检测到文件变化', reconciledAt: '2026-12-25T00:00:00Z',
      changes: [{ kind: 'file_modified', path: 'receipt.txt' }],
    }
    const html = await render(task)
    expect(html).not.toContain('工作区已同步')
    expect(html).not.toContain('工作区同步通知')
    expect(html).not.toContain('receipt.txt')
    expect(html).not.toContain('相关文件已有变化')
  })
})

describe('任务恢复动作', () => {
  it('不在恢复卡中展示逐条待核对写入审计流水，保留恢复动作', async () => {
    const task = taskWithOperation(false)
    Object.assign(task.recovery, {
      kind: 'continue_work', reasonCode: '', primaryAction: 'continue',
      allowedActions: ['continue', 'supplement', 'view_run', 'end'],
    })
    Object.assign(task.operations[0], { status: 'failed', awaitingVerification: true })
    const html = await render(task)
    expect(html).not.toContain('待核对写入')
    expect(html).not.toContain('stale-operations')
    expect(html).not.toContain('receipt.txt')
    expect(html).toContain('继续执行')
    expect(html).toContain('补充信息')
    expect(html).toContain('查看执行')
    expect(html).toContain('结束任务')
    expect(html).not.toContain('接受本次失败')
  })

  it('已核实未生效显示固定中文引导与明确确认动作，不回显历史回执短语', async () => {
    const task = taskWithOperation(false)
    Object.assign(task.recovery, { kind: 'review_operations', primaryAction: 'review', allowedActions: ['review', 'view_run', 'end'] })
    Object.assign(task.operations[0], {
      status: 'verified_not_applied', reviewRequired: true, resultSummary: '历史回执短语不应出现',
      reviewActions: ['verified_applied', 'verified_not_applied'],
    })
    const html = await render(task)
    expect(html).toContain('已确认未生效，可授权智能体重试或标记无需重做。')
    expect(html).not.toContain('历史回执短语不应出现')
    expect(html).toContain('>确认已生效<')
    expect(html).toContain('>确认未生效<')
    expect(html).toContain('>查看执行<')
    expect(html).toContain('>结束任务<')
  })

  it('review_operations 仅展示 file_write 的目标路径，不把 shell 工作区目录当作核对目标', async () => {
    const task = taskWithOperation(false)
    Object.assign(task.recovery, { kind: 'review_operations', primaryAction: 'review', allowedActions: ['review', 'view_run', 'end'] })
    Object.assign(task.operations[0], {
      tool: 'shell_exec', scope: 'F:\\secret-workspace', status: 'unknown', reviewRequired: true,
      reviewActions: ['verified_applied', 'verified_not_applied'],
      resultSummary: '命令结果无法确认',
    })
    const html = await render(task)
    expect(html).not.toContain('F:\\secret-workspace')
    expect(html).toContain('命令结果无法确认')
    expect(html).toContain('>查看执行<')
  })

  it('诊断类恢复默认收起为轻量状态条，展开后仍保留允许动作', async () => {
    const task = taskWithOperation(false)
    Object.assign(task.recovery, {
      kind: 'inspect_failure', reasonCode: 'operation_failed_repeated', primaryAction: 'view_run',
      secondaryActions: ['supplement'], allowedActions: ['view_run', 'supplement', 'end'],
    })
    const html = await render(task)
    expect(html).toContain('is-inspect-failure')
    expect(html).toContain('aria-expanded="false"')
    expect(html).toContain('display:none')
    expect(html).toContain('同一操作连续三次失败，已暂停自动推进。')
    expect(html).toContain('查看详情')
    expect(html).not.toContain('执行中断')
    expect(html).toContain('查看执行')
    expect(html).toContain('补充信息')
    expect(html).toContain('结束任务')
  })

  it('两类同键熔断都使用收起轻量提示', async () => {
    const task = taskWithOperation(false)
    Object.assign(task.recovery, {
      kind: 'inspect_failure', reasonCode: 'write_rejected_repeated', primaryAction: 'view_run',
      secondaryActions: ['supplement'], allowedActions: ['view_run', 'supplement', 'end'],
    })
    const html = await render(task)
    expect(html).toContain('is-inspect-failure')
    expect(html).toContain('aria-expanded="false"')
    expect(html).toContain('同一写入连续三次未执行，已暂停自动推进。')
  })

  it('非熔断的 inspect_failure 系统错误保持完整展开卡而不隐藏诊断，内嵌错误消息时说明不丢', async () => {
    for (const reasonCode of ['usage_persistence', 'internal', 'operation_evidence', 'tool_batch_failed', 'operation_evidence_not_started', 'operation_evidence_unconfirmed']) {
      const task = taskWithOperation(false)
      Object.assign(task.recovery, {
        kind: 'inspect_failure', reasonCode, primaryAction: 'view_run',
        secondaryActions: ['supplement'], allowedActions: ['view_run', 'supplement', 'end'],
      })
      const html = await render(task, errorSource(reasonCode))
      expect(html).not.toContain('is-inspect-failure')
      expect(html).not.toContain('display:none')
      expect(html).not.toContain('查看详情')
      expect(html).toContain(taskDescription(task))
      expect(html).toContain('查看执行')
      expect(html).toContain('补充信息')
      expect(html).toContain('结束任务')
      expect(html).not.toContain('stale-operations')
      expect(html).not.toContain('核对现场')
    }
  })
})
