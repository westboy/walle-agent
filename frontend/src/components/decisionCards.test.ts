import { createSSRApp, defineComponent, h, type Component } from 'vue'
import { renderToString } from 'vue/server-renderer'
import { describe, expect, it, vi } from 'vitest'
import GoalDecisionCard from './GoalDecisionCard.vue'
import PlanCard from './PlanCard.vue'

const state = vi.hoisted(() => ({ actions: ['confirm', 'resume'], status: 'awaiting_review', maxTurns: 10, maxTokens: 1000, maxActiveDurationMin: 30 }))
vi.mock('naive-ui', () => ({ useMessage: () => ({}) }))
vi.mock('@/api', () => ({ RunResultService: { GetRunDetail: vi.fn() } }))
vi.mock('@/stores/goal', () => ({
  useGoalStore: () => ({
    progress: {},
    activeGoal: () => ({
      id: 'g', schemaVersion: 2, revision: 1, status: state.status, allowedActions: state.actions,
      criterionRevision: 1, objective: '报告', turn: 2, inputTokens: 300, outputTokens: 40,
      maxTurns: state.maxTurns, maxTokens: state.maxTokens, maxActiveDurationMin: state.maxActiveDurationMin,
      criteria: [{id:'a', allowedActions: state.actions[0] === 'review' ? ['confirm'] : [], verification:'manual', required:true, text:'排版满意', status: state.actions[0] === 'review' ? 'unknown' : 'satisfied', reason:'请核对印刷效果', evidence:[]}],
    }),
  }),
}))

async function render(component: Component, props = {}) {
  const app = createSSRApp(component, props)
  const wrapper = defineComponent({ setup(_, {slots}) { return () => h('span', slots.default?.()) } })
  for (const name of ['NTag','NButton','NSelect','NInput','NInputNumber','NCheckbox','Icon']) app.component(name,wrapper)
  return renderToString(app)
}

describe('目标与计划决策卡片', () => {
  it('已满足时确认与继续均可用，展示逐项依据并仅编辑活动时长', async () => {
    const html = await render(GoalDecisionCard)
    expect(html).toContain('确认完成')
    expect(html).toContain('继续完善')
    expect(html).toContain('请核对印刷效果')
    expect(html).not.toContain('最长时长')
    expect(html).toContain('活动时长（分钟）')
    expect(html).toContain('第 2 / 10 轮 · 340 / 1000 Token')
  })
  it('停靠时默认收起为紧凑状态栏并保留主操作', async () => {
    const html = await render(GoalDecisionCard, { docked: true })
    expect(html).toContain('goal-decision-card is-docked is-collapsed')
    expect(html).toContain('aria-expanded="false"')
    expect(html).toContain('展开')
    expect(html).toContain('确认完成')
    expect(html).not.toContain('排版满意')
    expect(html).not.toContain('终止目标')
  })
  it('停靠展开后显示完整标准、证据和终止入口', async () => {
    const html = await render(GoalDecisionCard, { docked: true, defaultExpanded: true })
    expect(html).toContain('goal-decision-card is-docked')
    expect(html).not.toContain('is-collapsed')
    expect(html).toContain('aria-expanded="true"')
    expect(html).toContain('aria-controls="goal-details-g"')
    expect(html).toContain('role="region"')
    expect(html).toContain('排版满意')
    expect(html).toContain('终止目标')
  })
  it('待验收停靠栏优先提供查看验收与继续完善', async () => {
    Object.assign(state, { status: 'awaiting_review', actions: ['review', 'resume'] })
    try {
      const html = await render(GoalDecisionCard, { docked: true })
      expect(html).toContain('查看验收')
      expect(html).toContain('继续完善')
      expect(html).not.toContain('确认完成')
      expect(html).not.toContain('排版满意')
    } finally {
      Object.assign(state, { status: 'awaiting_review', actions: ['confirm', 'resume'] })
    }
  })
  it('不限预算时仅展示实际用量，单独设限时只显示对应上限', async () => {
    Object.assign(state, { maxTurns: 0, maxTokens: 0, maxActiveDurationMin: 0 })
    try {
      const html = await render(GoalDecisionCard)
      expect(html).toContain('第 2 轮 · 340 Token')
      expect(html).not.toContain('/ 0')
      expect(html).not.toContain('活动预算')
      expect(html).toContain('执行限制（可选）')
      state.maxTokens = 5000
      expect(await render(GoalDecisionCard)).toContain('第 2 轮 · 340 / 5000 Token')
    } finally {
      Object.assign(state, { maxTurns: 10, maxTokens: 1000, maxActiveDurationMin: 30 })
    }
  })
  it('人工核验和澄清期间不提供整体确认', async () => {
    state.actions = ['review', 'resume']
    const html = await render(GoalDecisionCard)
    expect(html).toContain('确认此项')
    expect(html).not.toContain('>确认达成<')
    state.status = 'blocked'
    state.actions = ['clarify']
    const blocked = await render(GoalDecisionCard)
    expect(blocked).toContain('补充目标')
    expect(blocked).not.toContain('确认当前标准')
    expect(blocked).not.toContain('继续执行')
  })
  it('必答问题阻断确认，可选建议允许确认', async () => {
    const card = (questions:string[]) => render(PlanCard, {plan: {id:'p',status:'awaiting',currentVersion:2,runs:[], versions:[
      {version:1, structured:{writePaths:['a']}},
      {version:2, structured:{questions,writePaths:['b'], suggestions:['默认保存到本地']}},
    ]}})
    const blocked = await card(['采用什么格式？'])
    expect(blocked).toContain('采用什么格式？')
    expect(blocked).toContain('与 v1 对比')
    expect(blocked).not.toContain('确认并实施')
    const ready = await card([])
    expect(ready).toContain('默认保存到本地')
    expect(ready).toContain('确认并实施')
  })
})
