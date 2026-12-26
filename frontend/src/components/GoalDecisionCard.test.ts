import { createSSRApp, h } from 'vue'
import { renderToString } from 'vue/server-renderer'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import GoalDecisionCard from './GoalDecisionCard.vue'

const state = vi.hoisted(() => ({
  goal: null as null | Record<string, unknown>,
}))

vi.mock('naive-ui', () => ({ useMessage: () => ({ error: vi.fn() }) }))
vi.mock('@/stores/goal', () => ({
  useGoalStore: () => ({
    progress: {},
    activeGoal: () => state.goal,
  }),
}))

function goalFixture() {
  return {
    id: 'goal-1', schemaVersion: 2, revision: 7, criterionRevision: 3, criterionSource: 'user',
    status: 'awaiting_review', allowedActions: ['confirm', 'resume'], objective: '完成季度报告',
    turn: 2, maxTurns: 10, inputTokens: 100, outputTokens: 40, maxTokens: 10000,
    judgeReason: '', activeDurationMs: 5000,
    criteria: [{
      id: 'c1', text: '报告排版清晰', verification: 'manual', required: true, status: 'unknown',
      reason: '', allowedActions: [],
      evidence: [
        { id: 'e1', kind: 'run_verification', summary: '' },
        { id: 'e2', kind: 'user_confirmation', summary: '' },
        { id: 'e3', kind: 'artifact', summary: '季度报告 v3.pdf' },
        { id: 'e4', kind: 'mystery_kind', summary: '' },
      ],
    }],
  }
}

async function renderCard(): Promise<string> {
  const app = createSSRApp(GoalDecisionCard, { docked: true, defaultExpanded: true })
  const passthrough = (_, { slots }) => h('span', slots.default?.())
  for (const name of ['NTag', 'NButton', 'NSelect', 'NInput', 'NInputNumber', 'NCheckbox']) {
    app.component(name, passthrough)
  }
  return renderToString(app)
}

describe('GoalDecisionCard 文案与标识展示', () => {
  beforeEach(() => {
    state.goal = goalFixture()
  })

  it('头部只保留标准版本，目标修订放到高级详情内，不重复常显', async () => {
    const html = await renderCard()
    const reviewHead = html.split('class="goal-review-head"')[1]?.split('</header>')[0] ?? ''
    expect(reviewHead).toContain('标准第 3 版')
    expect(reviewHead).not.toContain('目标修订')
    expect(reviewHead).toContain('用户')

    const advanced = html.split('class="goal-advanced"')[1] ?? ''
    expect(advanced).toContain('目标修订 7')
  })

  it('验收方式与验收状态使用不同标签样式类', async () => {
    const html = await renderCard()
    expect(html).toContain('class="goal-criterion-method"')
    expect(html).toContain('方式：人工验收')
    expect(html).toMatch(/class="[^"]*goal-criterion-status[^"]*unknown[^"]*"|class="[^"]*unknown[^"]*goal-criterion-status[^"]*"/)
    expect(html).not.toContain('class="goal-criterion-status">人工验收')
  })

  it('无摘要的证据显示中文类型标签而不裸显英文 kind', async () => {
    const html = await renderCard()
    expect(html).toContain('运行验证')
    expect(html).toContain('人工确认')
    expect(html).toContain('查看证据')
    expect(html).toContain('季度报告 v3.pdf')
    expect(html).not.toContain('run_verification')
    expect(html).not.toContain('user_confirmation')
    expect(html).not.toContain('mystery_kind')
  })
})
