import { createSSRApp, defineComponent, h } from 'vue'
import { renderToString } from 'vue/server-renderer'
import { describe, expect, it, vi } from 'vitest'
import FullAccessRunsDialog from './FullAccessRunsDialog.vue'

const mocks = vi.hoisted(() => ({
  revokeSession: vi.fn(),
  revoke: vi.fn(),
  dismissResult: vi.fn(),
  selectConversation: vi.fn(),
  openTaskSource: vi.fn(),
  push: vi.fn(),
}))

vi.mock('naive-ui', () => ({ useMessage: () => ({ error: vi.fn() }) }))
vi.mock('vue-router', () => ({ useRouter: () => ({ push: mocks.push }) }))
vi.mock('@/composables/useTaskSource', () => ({ useTaskSource: () => ({ openTaskSource: mocks.openTaskSource }) }))
vi.mock('@/stores/conversation', () => ({
  useConversationStore: () => ({ conversations: [{ id: 'c1', title: '对话', projectId: 'p1' }], selectConversation: mocks.selectConversation }),
}))
vi.mock('@/stores/project', () => ({
  useProjectStore: () => ({ projects: [{ id: 'p1', name: '项目' }] }),
}))
vi.mock('@/stores/fullAccess', () => ({
  fullAccessStatus: (run: { state: string }) => run.state === 'active' ? '完全访问权限' : '结果待确认',
  useFullAccessStore: () => ({
    sessions: [{ id: 's1', conversationId: 'c1', projectId: 'p1', firstRunId: 'r1', state: 'active', confirmedAt: '2026-12-19T10:00:00Z', revision: 1 }],
    runs: [{ runId: 'r0', conversationId: 'c1', projectId: 'p1', state: 'ended' }],
    revoking: [], revokingSessions: [], revokeSession: mocks.revokeSession, revoke: mocks.revoke, dismissResult: mocks.dismissResult,
  }),
}))

async function renderDialog(): Promise<string> {
  const app = createSSRApp(FullAccessRunsDialog, { show: true })
  const slot = defineComponent({ setup(_, { slots }) { return () => h('section', slots.default?.()) } })
  app.component('NModal', slot)
  app.component('NButton', (_, { slots }) => h('button', slots.default?.()))
  return renderToString(app)
}

describe('完全访问授权列表', () => {
  it('同时展示空闲会话授权和历史运行回执', async () => {
    const html = await renderDialog()
    expect(html).toContain('会话授权')
    expect(html).toContain('无固定时限')
    expect(html).toContain('运行回执')
    expect(html).toContain('撤回')
    expect(html).toContain('项目 › 对话')
  })
})
