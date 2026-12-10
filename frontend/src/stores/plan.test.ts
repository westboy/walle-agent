import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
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
  beforeEach(() => {
    setActivePinia(createPinia())
    vi.clearAllMocks()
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
})
