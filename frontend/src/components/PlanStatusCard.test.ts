import { createSSRApp, h } from 'vue'
import { renderToString } from 'vue/server-renderer'
import { describe, expect, it } from 'vitest'
import PlanStatusCard from './PlanStatusCard.vue'
import type { PlanStatusPresentation } from '@/composables/planPresentation'

const status: PlanStatusPresentation = {
  phase: 'waiting', label: '计划 v2 · 待启动', detail: '正在完成启动复核…',
  tone: 'info', active: true, canView: true, startedAt: Date.parse('2026-01-01T00:00:00Z'),
}

describe('PlanStatusCard', () => {
  it('renders a compact read-only status with a single plan link', async () => {
    const app = createSSRApp({ render: () => h(PlanStatusCard, { status }) })
    const html = await renderToString(app)
    expect(html).toContain('aria-label="计划执行状态"')
    expect(html).toContain('role="status"')
    expect(html).toContain('计划 v2 · 待启动')
    expect(html).toContain('正在完成启动复核…')
    expect(html).toContain('查看计划')
    expect(html).not.toContain('确认并实施')
    expect(html).not.toContain('取消实施')
  })

  it('omits the detail row when the status is already self-explanatory', async () => {
    const app = createSSRApp({ render: () => h(PlanStatusCard, { status: { ...status, phase: 'generating', label: '计划 v1 · 细化中', detail: '', canView: false, startedAt: undefined } }) })
    const html = await renderToString(app)
    expect(html).toContain('计划 v1 · 细化中')
    expect(html).not.toMatch(/<p(?:\s|>)/)
    expect(html).not.toContain('查看计划')
  })

  it('does not offer a plan link before a plan version exists', async () => {
    const app = createSSRApp({ render: () => h(PlanStatusCard, { status: { ...status, phase: 'generating', canView: false } }) })
    const html = await renderToString(app)
    expect(html).toContain('计划 v2 · 待启动')
    expect(html).not.toContain('查看计划')
  })
})
