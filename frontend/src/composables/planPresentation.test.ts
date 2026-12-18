import { describe, expect, it } from 'vitest'
import type { PlanDTO, PlanRunDTO } from '@/api'
import { formatPlanElapsed, planStatusPresentation, type PlanConfirmationState } from './planPresentation'

function run(overrides: Partial<PlanRunDTO> = {}): PlanRunDTO {
  return {
    id: 'run-1', source: 'plan_implementation', status: 'pending', planVersion: 2,
    failurePhase: '', failureReason: '', createdAt: '2026-01-01T00:00:00Z', ...overrides,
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
})
