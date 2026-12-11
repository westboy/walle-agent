import { defineStore } from 'pinia'
import { computed, ref } from 'vue'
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

  function upsert(plan: PlanDTO): void {
    const key = floorKey(plan.conversationId, plan.id)
    const floor = Math.max(revisionFloors.get(key) ?? 0, plan.revision)
    revisionFloors.set(key, floor)
    const list = plans.value[plan.conversationId] ?? []
    const index = list.findIndex((entry) => entry.id === plan.id)
    if (index >= 0 && (list[index].revision > plan.revision || plan.revision < floor)) return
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
