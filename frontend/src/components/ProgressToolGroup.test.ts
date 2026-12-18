import { createSSRApp, h } from 'vue'
import { renderToString } from 'vue/server-renderer'
import { describe, expect, it, vi } from 'vitest'
import type { ProgressCallRow } from '@/composables/progressTools'
import ProgressToolGroup from './ProgressToolGroup.vue'

vi.mock('@/stores/conversation', () => ({
  useConversationStore: () => ({ pendingApprovals: [], showRunApproval: () => {} }),
}))
vi.mock('@/api', () => ({
  RunResultService: { GetProgressToolDetails: async () => [] },
}))

function row(id: string, tool: string, status = 'succeeded'): ProgressCallRow {
  return {
    key: `batch:${id}`, batchId: 'batch', revision: 1,
    call: { id, tool, label: tool, status, reason: '', ordinal: Number(id), revision: 1, started: true },
  }
}

async function render(rows: ProgressCallRow[], expanded = true): Promise<string> {
  const app = createSSRApp({
    render: () => h(ProgressToolGroup, {
      rows, conversationId: 'conversation', runId: 'run', messageId: 'message', needsReview: false, expanded,
    }),
  })
  return renderToString(app)
}

describe('同类调用计数行', () => {
  it('两条以上同名调用收成一行计数，默认不铺开单条调用', async () => {
    const html = await render([row('1', 'file_read'), row('2', 'file_read'), row('3', 'file_read')])
    expect(html).toContain('读取文件')
    expect(html).toContain('×3')
    expect(html).toContain('aria-expanded="false"')
    expect(html).not.toContain('batch-calls')
  })

  it('单条调用保持原调用行，不出现计数行', async () => {
    const html = await render([row('1', 'file_read')])
    expect(html).not.toContain('×1')
    expect(html).toContain('batch-calls')
  })

  it('计数行带出需要处理的状态', async () => {
    const html = await render([row('1', 'shell_exec', 'failed'), row('2', 'shell_exec')])
    expect(html).toContain('×2')
    expect(html).toContain('1 项失败')
  })

  it('执行块折叠时不渲染计数行与调用行', async () => {
    const html = await render([row('1', 'file_read'), row('2', 'file_read')], false)
    expect(html).not.toContain('×2')
    expect(html).not.toContain('batch-calls')
  })
})
