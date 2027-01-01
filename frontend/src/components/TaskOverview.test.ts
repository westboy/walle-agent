import { createSSRApp } from 'vue'
import { renderToString } from 'vue/server-renderer'
import { describe, expect, it, vi } from 'vitest'
import TaskOverview from './TaskOverview.vue'

const state = vi.hoisted(() => ({ status: 'running', kind: 'active', elapsedMs: 29000 as number | undefined, openSubagentDetail: vi.fn(), subagentStatus: 'done' }))

vi.mock('@/api', () => ({
  RunResultService: { GetRunEvents: vi.fn().mockResolvedValue([]) },
}))

vi.mock('@/stores/conversationTasks', () => ({
  useConversationTasksStore: () => ({
    lists: { c: [{ id: 't', status: state.status, recovery: { kind: state.kind }, progress: { total: 3 },
      activeRunId: state.kind === 'active' ? 'run' : '', lastRunId: 'run' }] },
    loading: {}, errors: {}, selectedByConversation: { c: 't' },
  }),
}))
vi.mock('@/stores/conversation', () => ({
  useConversationStore: () => ({
    messages: { c: [{ id: 'm', role: 'assistant', runId: 'run' }] },
    subagents: { m: [{ childRunId: 'child-1', childConversationId: 'child-conversation', brief: '核对子任务', get status() { return state.subagentStatus } }] },
    openSubagentDetail: state.openSubagentDetail,
    ensureSubagentsForRun: vi.fn(),
    getRunMetrics: () => ({ running: state.kind === 'active', elapsedMs: state.elapsedMs }),
  }),
}))
vi.mock('./TaskOverviewResults.vue', () => ({ default: () => null }))

async function heading(status: string, kind: string, elapsedMs?: number) {
  Object.assign(state, { status, kind, elapsedMs })
  const app = createSSRApp(TaskOverview, { conversationId: 'c' })
  app.component('NButton', () => null)
  const html = await renderToString(app)
  return html.split('</header>')[0]
}

describe('任务概览标题栏', () => {
  it('为子任务提供只读详情入口', async () => {
    const app = createSSRApp(TaskOverview, { conversationId: 'c' })
    app.component('NButton', () => null)
    const html = await renderToString(app)
    expect(html).toContain('核对子任务')
    expect(html).toContain('查看子任务详情：核对子任务')
    expect(html).toContain('详情')
  })

  it('失败的子智能体显示「未完成」和 failed 类而非绿色已完成', async () => {
    state.subagentStatus = 'failed'
    try {
      const app = createSSRApp(TaskOverview, { conversationId: 'c' })
      app.component('NButton', () => null)
      const html = await renderToString(app)
      expect(html).toContain('未完成')
      expect(html).toMatch(/class="[^"]*subagent-state[^"]*failed[^"]*"|class="[^"]*failed[^"]*subagent-state[^"]*"/)
      expect(html).not.toMatch(/class="[^"]*subagent-state[^"]*done/)
    } finally {
      state.subagentStatus = 'done'
    }
  })

  it('运行状态与计时分开朗读，计时变化不触发状态播报', async () => {
    const html = await heading('running', 'active', 29000)
    expect(html).toContain('role="status"')
    expect(html).toContain('is-active')
    expect(html).toContain('运行中')
    expect(html).toContain('role="timer"')
    expect(html).toContain('aria-live="off"')
    expect(html).toContain('已用时 29 秒')
  })
  it('完成后保留长耗时，停用运行中的动画', async () => {
    const html = await heading('completed', 'none', 3661000)
    expect(html).toContain('已完成')
    expect(html).toContain('is-success')
    expect(html).not.toContain('is-active')
    expect(html).toContain('用时 1 小时 1 分 1 秒')
  })
  it('未取得耗时的待处理任务只有状态', async () => {
    const html = await heading('needs_review', 'review_operations')
    expect(html).toContain('待处理')
    expect(html).toContain('is-warning')
    expect(html).not.toContain('role="timer"')
    expect(html).not.toContain('is-active')
  })
})
