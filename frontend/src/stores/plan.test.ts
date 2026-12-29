import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, disposePinia, setActivePinia, type Pinia } from 'pinia'
import { PlanService, type PlanDTO } from '@/api'
import { usePlanStore } from './plan'

vi.mock('@/api', () => ({
  PlanService: { ListPlans: vi.fn() },
}))

function deferred<T>() {
  let resolve!: (value: T) => void
  const promise = new Promise<T>((done) => { resolve = done })
  return { promise, resolve }
}

function plan(revision: number, status = 'awaiting'): PlanDTO {
  return {
    id: 'p1', conversationId: 'c1', projectId: '', currentVersion: revision,
    status, generationRunId: '', revision,
    createdAt: '2026-01-01T00:00:00Z', updatedAt: `2026-01-0${revision}T00:00:00Z`,
    versions: [], runs: [],
  }
}

describe('plan store revision merging', () => {
  let pinia: Pinia

  beforeEach(() => {
    pinia = createPinia()
    setActivePinia(pinia)
    vi.clearAllMocks()
  })

  afterEach(() => {
    disposePinia(pinia)
    vi.useRealTimers()
    vi.unstubAllGlobals()
  })

  it('does not let an old list response overwrite a newer action result', async () => {
    const pending = deferred<PlanDTO[]>()
    vi.mocked(PlanService.ListPlans).mockReturnValue(pending.promise as ReturnType<typeof PlanService.ListPlans>)
    const store = usePlanStore()
    const loading = store.selectConversation('c1')
    store.upsert(plan(2, 'confirmed'))
    pending.resolve([plan(1)])
    await loading
    expect(store.plans.c1[0].revision).toBe(2)
    expect(store.plans.c1[0].status).toBe('confirmed')
  })

  it('treats change events as refresh signals instead of durable state', async () => {
    const pending = deferred<PlanDTO[]>()
    vi.mocked(PlanService.ListPlans).mockReturnValue(pending.promise as ReturnType<typeof PlanService.ListPlans>)
    const store = usePlanStore()
    store.activeConversationId = 'c1'
    store.upsert(plan(2, 'confirmed'))
    store.applyChanged({ conversationId: 'c1', payload: { planId: 'p1', conversationId: 'c1', revision: 3, version: 3, status: 'done' } })
    await new Promise((resolve) => setTimeout(resolve, 0))
    expect(store.plans.c1[0].revision).toBe(2)
    expect(store.plans.c1[0].status).toBe('confirmed')
    pending.resolve([plan(3, 'done')])
    await new Promise((resolve) => setTimeout(resolve, 0))
    expect(store.plans.c1[0].revision).toBe(3)
    expect(store.plans.c1[0].status).toBe('done')
  })


  it('ignores an older upsert result', () => {
    const store = usePlanStore()
    store.upsert(plan(2, 'confirmed'))
    store.upsert(plan(1, 'awaiting'))
    expect(store.plans.c1[0].revision).toBe(2)
    expect(store.plans.c1[0].status).toBe('confirmed')
  })

  it('keeps the same plan object when a poll returns identical content', () => {
    const store = usePlanStore()
    store.upsert(plan(2, 'confirmed'))
    const first = store.plans.c1[0]
    store.upsert(plan(2, 'confirmed'))
    expect(store.plans.c1[0]).toBe(first)
  })

  it('polls a pending implementation and stops after the persisted run starts', async () => {
    vi.useFakeTimers()
    vi.stubGlobal('window', {})
    vi.stubGlobal('document', { visibilityState: 'visible', addEventListener: vi.fn(), removeEventListener: vi.fn() })
    const pendingPlan: PlanDTO = {
      ...plan(2, 'confirmed'),
      runs: [{ id: 'r1', source: 'plan_implementation', status: 'pending', planVersion: 2, failurePhase: '', failureReason: '', createdAt: '', userMessageId: '' }],
    }
    const runningPlan: PlanDTO = {
      ...pendingPlan,
      runs: [{ ...pendingPlan.runs[0], status: 'running' }],
    }
    vi.mocked(PlanService.ListPlans).mockResolvedValue([runningPlan])
    const store = usePlanStore()
    store.activeConversationId = 'c1'
    store.upsert(pendingPlan)

    await vi.advanceTimersByTimeAsync(1_000)
    expect(PlanService.ListPlans).toHaveBeenCalledTimes(1)
    expect(store.activePlan?.runs[0].status).toBe('running')
    await vi.advanceTimersByTimeAsync(3_000)
    expect(PlanService.ListPlans).toHaveBeenCalledTimes(1)
  })

  it('pauses polling while the page is hidden and refreshes when visible again', async () => {
    vi.useFakeTimers()
    const listeners = new Map<string, () => void>()
    const documentMock = {
      visibilityState: 'hidden',
      addEventListener: vi.fn((type: string, listener: () => void) => listeners.set(type, listener)),
      removeEventListener: vi.fn((type: string) => listeners.delete(type)),
    }
    vi.stubGlobal('window', {})
    vi.stubGlobal('document', documentMock)
    vi.mocked(PlanService.ListPlans).mockResolvedValue([{
      ...plan(2, 'confirmed'),
      runs: [{ id: 'r1', source: 'plan_implementation', status: 'pending', planVersion: 2, failurePhase: '', failureReason: '', createdAt: '', userMessageId: '' }],
    }])
    const store = usePlanStore()
    store.activeConversationId = 'c1'
    store.upsert({
      ...plan(2, 'confirmed'),
      runs: [{ id: 'r1', source: 'plan_implementation', status: 'pending', planVersion: 2, failurePhase: '', failureReason: '', createdAt: '', userMessageId: '' }],
    })

    await vi.advanceTimersByTimeAsync(2_000)
    expect(PlanService.ListPlans).not.toHaveBeenCalled()
    documentMock.visibilityState = 'visible'
    listeners.get('visibilitychange')?.()
    await vi.advanceTimersByTimeAsync(0)
    expect(PlanService.ListPlans).toHaveBeenCalledTimes(1)
  })

})
