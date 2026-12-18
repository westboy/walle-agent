import { defineStore } from 'pinia'
import { computed, onScopeDispose, ref, watch } from 'vue'
import { PlanService, type PlanDTO } from '@/api'

/* 计划 Store：当前会话的计划链、不可变版本与实施 Run。
 * plan_changed 事件只触发重新查询，资格与终态始终以服务端持久状态为准。 */
export const usePlanStore = defineStore('plan', () => {
  const plans = ref<Record<string, PlanDTO[]>>({})
  const activeConversationId = ref<string | null>(null)
  const loading = ref(false)
  const error = ref('')
  let loadSequence = 0
  const revisionFloors = new Map<string, number>()

  function floorKey(conversationId: string, planId: string): string {
    return `${conversationId}:${planId}`
  }

  const latestPlan = computed(() => {
    const id = activeConversationId.value
    return id ? plans.value[id]?.[0] ?? null : null
  })
  const activePlan = computed(() => {
    const id = activeConversationId.value
    return id
      ? plans.value[id]?.find((entry) => !['done', 'cancelled'].includes(entry.status)) ?? null
      : null
  })

  let pendingRefreshTimer: ReturnType<typeof setInterval> | undefined
  let pendingRefreshListening = false

  function hasPendingImplementation(): boolean {
    const plan = activePlan.value
    return plan?.status === 'confirmed' && plan.runs.some((run) =>
      run.source === 'plan_implementation' && run.planVersion === plan.currentVersion && run.status === 'pending',
    )
  }

  function pageVisible(): boolean {
    return typeof document === 'undefined' || document.visibilityState !== 'hidden'
  }

  function stopPendingRefreshTimer(): void {
    if (pendingRefreshTimer === undefined) return
    clearInterval(pendingRefreshTimer)
    pendingRefreshTimer = undefined
  }

  function startPendingRefreshTimer(): void {
    if (pendingRefreshTimer !== undefined || !pageVisible()) return
    pendingRefreshTimer = setInterval(() => {
      if (!loading.value && pageVisible()) void refresh().catch(() => undefined)
    }, 1_000)
  }

  function onVisibilityChange(): void {
    if (!hasPendingImplementation()) return
    if (!pageVisible()) {
      stopPendingRefreshTimer()
      return
    }
    startPendingRefreshTimer()
    if (!loading.value) void refresh().catch(() => undefined)
  }

  function syncPendingRefresh(): void {
    if (!hasPendingImplementation() || typeof window === 'undefined') {
      stopPendingRefreshTimer()
      if (pendingRefreshListening) {
        document.removeEventListener('visibilitychange', onVisibilityChange)
        pendingRefreshListening = false
      }
      return
    }
    if (!pendingRefreshListening) {
      document.addEventListener('visibilitychange', onVisibilityChange)
      pendingRefreshListening = true
    }
    if (pageVisible()) startPendingRefreshTimer()
    else stopPendingRefreshTimer()
  }

  watch(activePlan, syncPendingRefresh, { immediate: true, flush: 'sync' })
  onScopeDispose(() => {
    stopPendingRefreshTimer()
    if (pendingRefreshListening) document.removeEventListener('visibilitychange', onVisibilityChange)
  })

  const planSnapshots = new WeakMap<PlanDTO, string>()

  function planSnapshot(plan: PlanDTO): string {
    const cached = planSnapshots.get(plan)
    if (cached !== undefined) return cached
    const snapshot = JSON.stringify(plan)
    planSnapshots.set(plan, snapshot)
    return snapshot
  }

  function upsert(plan: PlanDTO): void {
    const key = floorKey(plan.conversationId, plan.id)
    const floor = Math.max(revisionFloors.get(key) ?? 0, plan.revision)
    revisionFloors.set(key, floor)
    const list = plans.value[plan.conversationId] ?? []
    const index = list.findIndex((entry) => entry.id === plan.id)
    if (index >= 0 && (list[index].revision > plan.revision || plan.revision < floor)) return
    // 轮询回来的同一份计划不替换对象，避免无变化时重复渲染。
    if (index >= 0 && planSnapshot(list[index]) === planSnapshot(plan)) return
    if (index < 0) list.unshift(plan)
    else list[index] = plan
    list.sort((a, b) => b.updatedAt.localeCompare(a.updatedAt) || b.revision - a.revision)
    plans.value[plan.conversationId] = list
  }

  async function load(conversationId: string): Promise<void> {
    const request = ++loadSequence
    loading.value = true
    error.value = ''
    try {
      const rows = await PlanService.ListPlans(conversationId)
      if (request === loadSequence && conversationId === activeConversationId.value) {
        for (const row of rows) upsert(row)
      }
    } catch (cause: unknown) {
      if (request === loadSequence && conversationId === activeConversationId.value) {
        error.value = cause instanceof Error ? cause.message : String(cause)
      }
    } finally {
      if (request === loadSequence) loading.value = false
    }
  }

  async function selectConversation(conversationId: string | null): Promise<void> {
    activeConversationId.value = conversationId
    if (conversationId) await load(conversationId)
  }

  async function refresh(conversationId = activeConversationId.value): Promise<void> {
    if (conversationId) await load(conversationId)
  }

  async function generate(conversationId: string, content: string, modelRef: string, presetId: string, approvalMode = ''): Promise<PlanDTO | null> {
    const plan = await PlanService.GeneratePlanWithApproval(conversationId, content, modelRef, presetId, approvalMode)
    if (plan) upsert(plan)
    return plan
  }

  async function refine(planId: string, version: number, content: string, modelRef: string, presetId: string, approvalMode = ''): Promise<PlanDTO | null> {
    const plan = await PlanService.RefinePlanWithApproval(planId, version, content, modelRef, presetId, approvalMode)
    if (plan) upsert(plan)
    return plan
  }

  async function confirm(planId: string, version: number): Promise<PlanDTO | null> {
    const plan = await PlanService.ConfirmPlan(planId, version)
    if (plan) upsert(plan)
    return plan
  }

  async function cancel(planId: string, version: number): Promise<PlanDTO | null> {
    const plan = await PlanService.CancelPlan(planId, version)
    if (plan) upsert(plan)
    return plan
  }

  async function cancelRun(runId: string): Promise<PlanDTO | null> {
    const plan = await PlanService.CancelRun(runId)
    if (plan) upsert(plan)
    return plan
  }

  function applyChanged(event: { conversationId?: string; payload?: any }): void {
    const payload = event.payload
    if (!payload?.planId || !payload?.conversationId || !Number.isSafeInteger(payload.revision)) return
    const key = floorKey(payload.conversationId, payload.planId)
    if (payload.revision <= (revisionFloors.get(key) ?? 0)) return
    revisionFloors.set(key, payload.revision)
    if (payload.conversationId === activeConversationId.value) {
      void refresh(payload.conversationId).catch(() => undefined)
    }
  }

  return {
    plans, activeConversationId, loading, error, latestPlan, activePlan,
    load, selectConversation, refresh, generate, refine, confirm, cancel, cancelRun, upsert, applyChanged,
  }
})
