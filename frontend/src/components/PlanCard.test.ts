import { createSSRApp, h } from 'vue'
import { renderToString } from 'vue/server-renderer'
import { describe, expect, it, vi } from 'vitest'
import type { PlanDTO } from '@/api'
import PlanCard from './PlanCard.vue'

vi.mock('@/api', () => ({ RunResultService: { GetRunDetail: vi.fn() } }))

function makePlan(status: string, failureReason: string, failurePhase = 'implementation_not_started'): PlanDTO {
  return {
    id: 'plan-1', conversationId: 'c1', projectId: '', currentVersion: 1, status,
    generationRunId: '', revision: 1, createdAt: '', updatedAt: '',
    versions: [{ version: 1, structured: { goal: '整理目录' }, config: { permissionMode: 'balanced' } }],
    runs: [{ id: 'run-1', source: 'plan_implementation', status: 'failed', planVersion: 1, failurePhase, failureReason }],
  } as unknown as PlanDTO
}

async function renderPlan(plan: PlanDTO): Promise<string> {
  const app = createSSRApp({ render: () => h(PlanCard, { plan }) })
  app.component('NTag', (_, { slots }) => h('span', slots.default?.()))
  app.component('NButton', (_, { slots }) => h('button', slots.default?.()))
  app.component('NSelect', () => h('select'))
  return renderToString(app)
}

describe('计划卡失败原因展示', () => {
  it('实施未启动状态把历史英文原因映射为中文短语，不裸显英文原文', async () => {
    const html = await renderPlan(makePlan('needs_update', 'plan workspace changed'))
    expect(html).toContain('计划基线工作区已变化，请更新计划并重新确认。')
    expect(html).not.toContain('plan workspace changed')
  })

  it('原始英文 err.Error() 风格原因回退为固定中文，中文安全说明保留', async () => {
    const raw = await renderPlan(makePlan('confirmed', 'dial tcp 10.0.0.1:443: connectex: An attempt was made to access a socket in a way forbidden by its access permissions', ''))
    expect(raw).toContain('启动复核失败，请更新计划后重新确认。')
    expect(raw).not.toContain('dial tcp')

    const chinese = await renderPlan(makePlan('needs_update', '工作区基线已变化，请重新核对。', ''))
    expect(chinese).toContain('工作区基线已变化，请重新核对。')
  })

  it('后端已带「实施未启动」说明的完整中文句原样展示，不重复拼接前缀', async () => {
    const html = await renderPlan(makePlan('needs_update', '工具授权已变化，实施未启动，请核对权限后重试。'))
    expect(html).toContain('工具授权已变化，实施未启动，请核对权限后重试。')
    expect(html).not.toContain('实施未启动：')
    expect(html.split('实施未启动')).toHaveLength(2)
  })
})

describe('计划生成失败卡片', () => {
  it('首次生成失败时要求重试原请求，不提供空计划更新或实施确认', async () => {
    const plan = {
      id: 'plan-failed', conversationId: 'c1', projectId: '', currentVersion: 0,
      status: 'needs_update', generationRunId: 'generation-1', revision: 2,
      createdAt: '', updatedAt: '', versions: [],
      runs: [{
        id: 'generation-1', source: 'plan_generation', status: 'done', planVersion: 0,
        userMessageId: 'user-1', failurePhase: 'plan.capture', failureReason: '', createdAt: '',
      }],
    } as unknown as PlanDTO
    const html = await renderPlan(plan)
    expect(html).toContain('生成失败')
    expect(html).toContain('计划生成失败，请重试，无需补充信息。')
    expect(html).toContain('重新生成')
    expect(html).not.toContain('更新计划')
    expect(html).not.toContain('确认并实施')
    expect(html).not.toContain('工作区基线或实施配置已变化')
  })

  it('细化失败保留旧版查看，但主操作是重试细化而不是重新确认', async () => {
    const plan = {
      id: 'plan-failed', conversationId: 'c1', projectId: '', currentVersion: 1,
      status: 'needs_update', generationRunId: 'generation-2', revision: 3,
      createdAt: '', updatedAt: '',
      versions: [{ version: 1, structured: { goal: '保留旧版' }, config: {} }],
      runs: [{
        id: 'generation-2', source: 'plan_generation', status: 'failed', planVersion: 1,
        userMessageId: 'user-2', failurePhase: 'model.stream.recv', failureReason: '请求过于频繁，请稍后重试。', createdAt: '',
      }],
    } as unknown as PlanDTO
    const html = await renderPlan(plan)
    expect(html).toContain('细化失败')
    expect(html).toContain('请求过于频繁，请稍后重试。')
    expect(html).toContain('重试细化')
    expect(html).not.toContain('确认并实施')
  })
})
