import { createPinia } from 'pinia'
import { createSSRApp, h } from 'vue'
import { renderToString } from 'vue/server-renderer'
import { describe, expect, it, vi } from 'vitest'
import Composer from './Composer.vue'

vi.mock('@/api', () => ({ ConfigService: { ListPresets: async () => [] } }))
vi.mock('@/stores/conversation', () => ({ useConversationStore: () => ({}) }))
vi.mock('@/stores/workspace', () => ({ useWorkspaceStore: () => ({ state: { composerDraft: '' } }) }))

async function renderComposer(status?: string, showStatus = false) {
  const activePlan = status ? {
    id: 'p', status, currentVersion: 1, versions: [], runs: [], generationRunId: '',
    revision: 1, createdAt: '', updatedAt: '', conversationId: 'c', projectId: '',
  } : null
  const app = createSSRApp({
    render: () => h(Composer, {
      activePlan, showStatus, sending: false, stopping: false, conversationId: 'c', canSend: true,
    }, { status: () => h('span', '任务进度') }),
  })
  app.use(createPinia())
  app.component('NPopover', (_, { slots }) => slots.trigger?.())
  app.component('NInput', () => h('textarea'))
  app.component('NButton', () => h('button'))
  app.component('NSelect', () => h('select'))
  return renderToString(app)
}

describe('计划输入提示', () => {
  it.each(['draft', 'refining', 'confirmed'])('在 %s 时只在输入卡上方显示一次暂停提示', async status => {
    const html = await renderComposer(status)
    const [above, card] = html.split('class="composer-card"')
    expect(above).toContain('role="status"')
    expect(above).toContain('计划处理中，普通发送已暂停')
    expect(card).not.toContain('普通发送已暂停')
  })
  it('左侧任务入口与计划提示共用输入卡上方的状态行', async () => {
    const [above] = (await renderComposer('refining', true)).split('class="composer-card"')
    expect(above).toContain('任务进度')
    expect(above).toContain('普通发送已暂停')
  })
  it('补充计划时使用同一提示位置，普通对话不留空行', async () => {
    const html = await renderComposer('awaiting')
    expect(html.split('class="composer-card"')[0]).toContain('实施请从计划卡确认')
    expect(await renderComposer()).not.toContain('class="composer-status"')
  })
})
