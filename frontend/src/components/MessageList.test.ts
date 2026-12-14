import { createPinia } from 'pinia'
import { createSSRApp, h } from 'vue'
import { renderToString } from 'vue/server-renderer'
import { describe, expect, it, vi } from 'vitest'
import type { MessageDTO, PlanDTO } from '@/api'
import MessageList from './MessageList.vue'
import PlanCard from './PlanCard.vue'

vi.mock('naive-ui', () => ({ useMessage: () => ({}) }))
vi.mock('@/api', () => ({ RunResultService: { GetRunDetail: vi.fn() } }))
vi.mock('@/composables/useMarkdown', () => ({ renderMarkdown: (text: string) => text }))
vi.mock('@/stores/workspace', () => ({ useWorkspaceStore: () => ({}) }))
vi.mock('@/stores/conversation', () => ({ useConversationStore: () => ({
  streaming: {}, thinking: {}, modelRetries: {}, subagents: {}, toolCalls: {}, pendingApprovals: [], getRunMetrics: () => null,
}) }))
vi.mock('@/stores/messageOutputs', () => ({ useMessageOutputsStore: () => ({ entries: {}, load: vi.fn() }) }))
vi.mock('./ExecutionTimeline.vue', () => ({ default: () => h('span', '执行记录') }))

function message(id: string, role: string, content: string, extra: Partial<MessageDTO> = {}): MessageDTO {
  return { id, role, runId: role === 'assistant' ? id : '', createdAt: '', status: 'done',
    parts: [{ seq: 1, type: 'text', content }], ...extra }
}

const draft = message('gen', 'assistant', '{"goal":"内部计划"}', { planGenerationId: 'p' })
const prompt = '请按已确认的计划实施：\n\n## 目标'
const plan: PlanDTO = {
  id: 'p', conversationId: 'c', status: 'awaiting', currentVersion: 1, generationRunId: 'gen',
  projectId: '', revision: 1, createdAt: '', updatedAt: '', runs: [],
  versions: [{ version: 1, planningRunId: 'gen', createdAt: '', workspacePath: '', workspaceMode: '',
    body: '## 目标\n\n整理项目', config: {}, baseline: {}, structured: {
    goal: '整理项目', dependencies: ['main.go'], steps: [{ title: '梳理入口' }],
  } }],
}

async function render(messages: MessageDTO[], plans: PlanDTO[] = []) {
  const root = createSSRApp({ render: () => h(MessageList, { messages, plans, conversationId: 'c', sending: false }, {
    plan: ({ plan }: { plan: PlanDTO }) => h(PlanCard, { plan }),
  }) })
  root.use(createPinia())
  root.component('NButton', (_, { attrs, slots }) => h('button', attrs, slots.default?.()))
  for (const name of ['NTag', 'NPopover', 'NSelect', 'NTooltip']) {
    root.component(name, (_, { slots }) => h('span', slots.default?.()))
  }
  return renderToString(root)
}

describe('会话中的计划', () => {
  it('在生成回复处显示结构化计划，确认只显示版本，保留实施结果', async () => {
    const html = await render([
      message('q', 'user', '梳理项目'), draft,
      message('confirm', 'user', prompt, { planImplementationVersion: 1 }),
      message('impl', 'assistant', '实施结果'),
    ], [{ ...plan, status: 'cancelled', generationRunId: 'impl' }])
    expect(html).toContain('执行记录')
    expect(html).toContain('梳理入口')
    expect(html).toContain('main.go')
    expect(html).toContain('确认并实施计划 v1')
    expect(html).toContain('实施结果')
    expect(html.indexOf('梳理入口')).toBeLessThan(html.indexOf('data-message-id="confirm"'))
    expect(html.indexOf('复制本轮计划 v1')).toBeGreaterThan(html.indexOf('梳理入口'))
    expect(html).not.toContain('内部计划')
    expect(html).not.toContain('## 目标')
  })
  it('计划详情晚到时不闪现协议正文，普通 Markdown 和 JSON 原样保留', async () => {
    const html = await render([draft, message('user', 'user', prompt), message('answer', 'assistant', '{"goal":"普通回答"}')])
    expect(html).not.toContain('内部计划')
    expect(html).toContain('## 目标')
    expect(html).toContain('普通回答')
  })
  it('重开包含多条计划的会话时各自保留卡片和版本归属', async () => {
    const second = message('gen2', 'assistant', '另一条计划原文', { planGenerationId: 'p2' })
    const html = await render([draft, message('request', 'user', '第二件事'), second], [
      { ...plan, id: 'p2', generationRunId: 'gen2', versions: [{ ...plan.versions[0], planningRunId: 'gen2' }] },
      { ...plan, status: 'cancelled' },
    ])
    const [before, after] = html.split('data-message-id="request"')
    expect(before).toContain('data-plan-id="p"')
    expect(after).toContain('data-plan-id="p2"')
    expect(html.match(/确认并实施</g)).toHaveLength(1)
  })
  it('细化后每条计划只展示一张卡，未收到生成消息时仍可审阅', async () => {
    const next = message('next', 'assistant', '细化原文', { planGenerationId: 'p' })
    const refined = { ...plan, generationRunId: 'next', currentVersion: 2, versions: [
      ...plan.versions, { ...plan.versions[0], version: 2, planningRunId: 'next' },
    ] }
    const html = await render([draft, message('q', 'user', '补充测试'), next], [refined])
    expect(html.match(/data-plan-id="p"/g)).toHaveLength(1)
    expect(html).toContain('已生成计划 v1')
    expect(html.indexOf('data-message-id="q"')).toBeLessThan(html.indexOf('梳理入口'))
    expect(html).not.toContain('细化原文')
    expect(await render([message('q', 'user', '开始')], [plan])).toContain('确认并实施')
  })
})
