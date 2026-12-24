import { createSSRApp, defineComponent, h } from 'vue'
import { renderToString } from 'vue/server-renderer'
import { describe, expect, it, vi } from 'vitest'
import FullAccessRunsDialog from './FullAccessRunsDialog.vue'

const mocks = vi.hoisted(() => ({
  revokeSession: vi.fn(),
}))

vi.mock('naive-ui', () => ({ useMessage: () => ({ error: vi.fn() }) }))
vi.mock('@/stores/conversation', () => ({
  useConversationStore: () => ({ conversations: [{ id: 'c1', title: '对话', projectId: 'p1' }] }),
}))
vi.mock('@/stores/project', () => ({
  useProjectStore: () => ({ projects: [{ id: 'p1', name: '项目' }] }),
}))
vi.mock('@/stores/fullAccess', () => ({
  useFullAccessStore: () => ({
    sessions: [{ id: 's1', conversationId: 'c1', projectId: 'p1', firstRunId: 'r1', state: 'active', confirmedAt: '2026-12-19T10:00:00Z', revision: 1 }],
    revokingSessions: [], revokeSession: mocks.revokeSession,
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
  it('只展示会话授权和撤回入口', async () => {
    const html = await renderDialog()
    expect(html).toContain('完全访问 · 已授权')
    expect(html).toContain('撤回')
    expect(html).toContain('项目 › 对话')
    expect(html).not.toContain('运行回执')
  })
})
