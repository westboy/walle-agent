import { createSSRApp, defineComponent, h } from 'vue'
import { renderToString } from 'vue/server-renderer'
import { describe, expect, it, vi } from 'vitest'
import SubagentDetailDialog from './SubagentDetailDialog.vue'

const state = vi.hoisted(() => ({
  detail: {
    parentConversationId: 'parent',
    subagent: {
      childRunId: 'child-run', childConversationId: 'child', brief: '核对子任务执行', status: 'done',
    },
  },
  close: vi.fn(),
}))

vi.mock('@/stores/conversation', () => ({
  useConversationStore: () => ({ subagentDetail: state.detail, closeSubagentDetail: state.close }),
}))
vi.mock('@/api', () => ({
  ChatService: { ListMessages: vi.fn().mockResolvedValue([]) },
}))
vi.mock('@/composables/useMarkdown', () => ({ renderMarkdown: (text: string) => text }))
vi.mock('./ExecutionTimeline.vue', () => ({ default: () => h('section', '执行时间线') }))

describe('子任务执行详情', () => {
  it('在父会话弹窗中展示子任务身份与执行过程', async () => {
    const app = createSSRApp(SubagentDetailDialog)
    const modal = defineComponent({ setup(_, { slots }) { return () => h('section', slots.default?.()) } })
    app.component('NModal', modal)
    app.component('NButton', (_, { slots }) => h('button', slots.default?.()))
    const html = await renderToString(app)
    expect(html).toContain('核对子任务执行')
    expect(html).toContain('child-run')
    expect(html).toContain('执行过程')
    expect(html).toContain('执行时间线')
  })
})
