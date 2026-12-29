import { describe, expect, it } from 'vitest'
import type { MessageDTO, PlanDTO, PlanRunDTO } from '@/api'
import { formatPlanElapsed, planFailureReasonLabel, planGenerationFailed, planGenerationFailure, planGenerationFailureLabel, planGenerationRequest, planGenerationRetryable, planStatusPresentation, type PlanConfirmationState } from './planPresentation'

function run(overrides: Partial<PlanRunDTO> = {}): PlanRunDTO {
  return {
    id: 'run-1', source: 'plan_implementation', status: 'pending', planVersion: 2,
    failurePhase: '', failureReason: '', createdAt: '2026-01-01T00:00:00Z', userMessageId: '', ...overrides,
  }
}

function plan(overrides: Partial<PlanDTO> = {}): PlanDTO {
  return {
    id: 'plan-1', conversationId: 'conversation-1', projectId: '', currentVersion: 2,
    status: 'confirmed', generationRunId: '', revision: 4, createdAt: '', updatedAt: '',
    versions: [], runs: [run()], ...overrides,
  }
}

const confirmation: PlanConfirmationState = {
  conversationId: 'conversation-1', planId: 'plan-1', version: 2, requestId: 1, startedAt: 1000,
}

describe('plan status presentation', () => {
  it('shows local confirmation feedback before the server state changes', () => {
    const status = planStatusPresentation(plan({ status: 'awaiting' }), confirmation)
    expect(status).toMatchObject({ phase: 'confirming', label: '计划 v2 · 确认中', active: true, canView: true, startedAt: 1000 })
  })

  it('does not leak confirmation feedback across plans or conversations', () => {
    expect(planStatusPresentation(plan({ status: 'awaiting', id: 'other' }), confirmation)).toBeNull()
    expect(planStatusPresentation(plan({ status: 'awaiting', conversationId: 'other' }), confirmation)).toBeNull()
    expect(planStatusPresentation(plan({ status: 'awaiting', currentVersion: 3 }), confirmation)).toBeNull()
  })

  it('distinguishes pending startup from a running implementation', () => {
    expect(planStatusPresentation(plan())).toMatchObject({ phase: 'waiting', label: '计划 v2 · 待启动' })
    expect(planStatusPresentation(plan({ runs: [run({ status: 'running', claimedAt: '2026-01-01T00:00:10Z' })] }), null, '正在写入文件'))
      .toMatchObject({ phase: 'running', label: '计划 v2 · 实施中', detail: '当前：正在写入文件' })
  })

  it('keeps generation and refinement to one compact status line', () => {
    expect(planStatusPresentation(plan({ status: 'draft', currentVersion: 0, versions: [], runs: [] })))
      .toMatchObject({ phase: 'generating', label: '计划 v1 · 生成中', detail: '' })
    expect(planStatusPresentation(plan({ status: 'refining', currentVersion: 1, runs: [] })))
      .toMatchObject({ phase: 'generating', label: '计划 v2 · 细化中', detail: '' })
  })

  it('uses real activity only and otherwise keeps a neutral implementation message', () => {
    expect(planStatusPresentation(plan({ runs: [run({ status: 'running' })] }))?.detail).toBe('正在按已确认的计划实施')
  })

  it('keeps startup failures visible but hides completed and cancelled plans', () => {
    expect(planStatusPresentation(plan({
      status: 'needs_update',
      runs: [run({ status: 'failed', failurePhase: 'implementation_not_started', failureReason: '基线已变化' })],
    }))).toMatchObject({ phase: 'failed', tone: 'error', detail: '基线已变化' })
    expect(planStatusPresentation(plan({ status: 'needs_update' }))).toBeNull()
    expect(planStatusPresentation(plan({ status: 'done' }))).toBeNull()
    expect(planStatusPresentation(plan({ status: 'cancelled' }))).toBeNull()
  })

  it('formats elapsed time without inventing a start time', () => {
    expect(formatPlanElapsed(undefined, 10_000)).toBe('')
    expect(formatPlanElapsed(1000, 72_000)).toBe('01:11')
    expect(formatPlanElapsed(2000, 1000)).toBe('00:00')
  })

  it('maps known English plan failure strings to Chinese reason phrases without prefix', () => {
    expect(planFailureReasonLabel('plan workspace changed')).toBe('计划基线工作区已变化，请更新计划并重新确认。')
    expect(planFailureReasonLabel('plan configuration changed: model changed')).toBe('模型或执行配置已变化，请更新计划并重新确认。')
    expect(planFailureReasonLabel('plan baseline changed: objective drifted')).toBe('对话或计划基线已变化，请更新计划并重新确认。')
    expect(planFailureReasonLabel('tool authorization changed before implementation')).toBe('工具授权已变化，请核对权限后重试。')
    expect(planFailureReasonLabel('conversation workspace changed before implementation')).toBe('会话工作区已变化，请核对工作区后重试。')
    expect(planFailureReasonLabel('application stopped during implementation')).toBe('应用停止，执行未能完成。')
    expect(planFailureReasonLabel('application stopped before implementation start')).toBe('应用停止，执行未能完成。')
  })

  it('falls back to controlled Chinese for raw English errors and keeps safe Chinese notices', () => {
    expect(planFailureReasonLabel('sql: database is locked')).toBe('启动复核失败，请更新计划后重新确认。')
    expect(planFailureReasonLabel('open /workspace/a: permission denied')).toBe('启动复核失败，请更新计划后重新确认。')
    expect(planFailureReasonLabel('')).toBe('启动复核失败，请更新计划后重新确认。')
    expect(planFailureReasonLabel(undefined, '自定义兜底')).toBe('自定义兜底')
    expect(planFailureReasonLabel('工作区权限已变化，请重新核对。')).toBe('工作区权限已变化，请重新核对。')

    const status = planStatusPresentation(plan({
      status: 'needs_update',
      runs: [run({ status: 'failed', failurePhase: 'implementation_not_started', failureReason: 'plan workspace changed' })],
    }))
    expect(status?.detail).toBe('计划基线工作区已变化，请更新计划并重新确认。')
    expect(status?.detail).not.toContain('plan workspace changed')
  })
})

describe('plan generation failure recovery', () => {
  it('distinguishes a failed first generation from a stale confirmed plan', () => {
    const generation = run({
      id: 'generation-1', source: 'plan_generation', status: 'done', planVersion: 0,
      failurePhase: 'plan.capture', failureReason: '', userMessageId: 'user-1',
    })
    const failed = plan({
      status: 'needs_update', currentVersion: 0, generationRunId: generation.id,
      versions: [], runs: [generation],
    })
    expect(planGenerationFailure(failed)).toBe(generation)
    expect(planGenerationFailed(failed)).toBe(true)
    expect(planGenerationRetryable(failed)).toBe(true)
    expect(planGenerationFailureLabel(failed)).toBe('计划生成失败，请重试，无需补充信息。')

    const beforeRun = plan({ status: 'needs_update', currentVersion: 0, generationRunId: '', versions: [], runs: [] })
    expect(planGenerationFailed(beforeRun)).toBe(true)
    expect(planGenerationRetryable(beforeRun)).toBe(false)
    expect(planGenerationFailure(beforeRun)).toBeNull()

    const stale = plan({
      status: 'needs_update', currentVersion: 1, generationRunId: 'generation-0',
      runs: [run({ id: 'generation-0', source: 'plan_generation', status: 'done', planVersion: 0 })],
    })
    expect(planGenerationFailure(stale)).toBeNull()
  })

  it('recognizes a failed refinement without treating the previous version as failed', () => {
    const generation = run({
      id: 'generation-2', source: 'plan_generation', status: 'failed', planVersion: 1,
      failureReason: '模型接口证书校验失败，请检查证书配置或系统时间。', userMessageId: 'user-2',
    })
    const failed = plan({
      status: 'needs_update', currentVersion: 1, generationRunId: generation.id,
      runs: [generation],
    })
    expect(planGenerationFailure(failed)).toBe(generation)
    expect(planGenerationFailureLabel(failed)).toBe('模型接口证书校验失败，请检查证书配置或系统时间。')
  })

  it('recovers the original request only from the generation run user message', () => {
    const messages = [
      { id: 'other', role: 'user', parts: [{ type: 'text', content: '其他请求' }] },
      { id: 'user-1', role: 'user', parts: [{ type: 'text', content: '修复' }, { type: 'text', content: '计划生成' }] },
    ] as MessageDTO[]
    expect(planGenerationRequest(messages, run({ userMessageId: 'user-1' }))).toBe('修复\n计划生成')
    expect(planGenerationRequest(messages, run({ userMessageId: 'missing' }))).toBe('')
    expect(planGenerationRequest(messages, null)).toBe('')
  })
})
