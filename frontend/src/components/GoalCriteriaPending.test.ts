import { createSSRApp, h } from 'vue'
import { renderToString } from 'vue/server-renderer'
import { describe, expect, it } from 'vitest'
import GoalCriteriaPending from './GoalCriteriaPending.vue'

async function renderPending() {
  return renderToString(createSSRApp({ render: () => h(GoalCriteriaPending) }))
}

describe('目标完成标准推导状态', () => {
  it('显示明确的推导中反馈且不泄露内部协议内容', async () => {
    const html = await renderPending()
    expect(html).toContain('class="goal-criteria-pending"')
    expect(html).toContain('role="status"')
    expect(html).toContain('aria-live="polite"')
    expect(html).toContain('正在推导完成标准…')
    expect(html).toContain('可客观验收的完成条件')
    expect(html).not.toContain('criterion-1')
    expect(html).not.toContain('{"items"')
  })
})
