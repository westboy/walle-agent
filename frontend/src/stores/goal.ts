import { defineStore } from 'pinia'
import { ref } from 'vue'
import { GoalService, type GoalBudgetInput, type GoalCriterionDTO, type GoalDTO, type StartGoalInput } from '@/api'
import { registerMemoryDiagnostics } from '../composables/memoryDiagnostics'

/* Goal Store：当前会话的目标列表与运行态。
 * goal_progress 事件由 conversation store 转发到 applyProgress。 */
export const useGoalStore = defineStore('goal', () => {
  const goals = ref<GoalDTO[]>([])
  const activeConversationId = ref<string | null>(null)
  let listRequest = 0

  // goalId → 最新进度（事件驱动实时更新）
  const progress = ref<Record<string, {
    turn: number
    status: string
    detail: string
    inputTokens: number
    outputTokens: number
    revision: number
    stopReason: string
    activeDurationMs: number
  }>>({})

  async function load(conversationId: string) {
    if (conversationId !== activeConversationId.value) return
    const request = ++listRequest
    const data = await GoalService.List(conversationId)
    if (request === listRequest && conversationId === activeConversationId.value) {
      goals.value = data
    }
  }

  async function selectConversation(conversationId: string | null) {
    activeConversationId.value = conversationId
    goals.value = []
    progress.value = {}
    if (conversationId) await load(conversationId)
  }

  function forgetProgress(): void {
    progress.value = {}
  }

  async function start(input: Omit<StartGoalInput, 'requestId'> & { requestId?: string }) {
    const requestId = input.requestId ?? globalThis.crypto.randomUUID()
    await GoalService.Start({ ...input, requestId })
    await load(input.conversationId)
  }

  async function pause(goalId: string) {
    if (!activeConversationId.value) throw new Error('请先选择对话')
    await GoalService.Pause(activeConversationId.value, goalId)
    await refreshActive()
  }

  async function resume(goalId: string) {
    if (!activeConversationId.value) throw new Error('请先选择对话')
    await GoalService.Resume(activeConversationId.value, goalId)
    await refreshActive()
  }

  async function cancel(goalId: string) {
    if (!activeConversationId.value) throw new Error('请先选择对话')
    await GoalService.Cancel(activeConversationId.value, goalId)
    await refreshActive()
  }

  async function confirm(goalId: string) {
    if (!activeConversationId.value) throw new Error('请先选择对话')
    const goal = goals.value.find((entry) => entry.id === goalId)
    if (!goal) throw new Error('目标不存在')
    try {
      await GoalService.Confirm(activeConversationId.value, goalId, goal.revision)
    } finally {
      await refreshActive()
    }
  }

  async function confirmCriteria(goalId: string) {
    if (!activeConversationId.value) throw new Error('请先选择对话')
    const goal = goals.value.find((entry) => entry.id === goalId)
    if (!goal) throw new Error('目标不存在')
    try {
      await GoalService.ConfirmCriteria(activeConversationId.value, goalId, goal.revision)
    } finally {
      await refreshActive()
    }
  }

  async function confirmCriterion(goalId: string, itemId: string) {
    if (!activeConversationId.value) throw new Error('请先选择对话')
    const goal = goals.value.find((entry) => entry.id === goalId)
    if (!goal) throw new Error('目标不存在')
    try {
      await GoalService.ConfirmCriterion(activeConversationId.value, goalId, itemId, goal.revision)
    } finally {
      await refreshActive()
    }
  }

  async function updateObjective(goalId: string, objective: string) {
    if (!activeConversationId.value) throw new Error('请先选择对话')
    const goal = goals.value.find((entry) => entry.id === goalId)
    if (!goal) throw new Error('目标不存在')
    try {
      await GoalService.UpdateObjective(activeConversationId.value, goalId, goal.revision, objective)
    } finally {
      await refreshActive()
    }
  }

  async function updateCriteria(goalId: string, items: GoalCriterionDTO[]) {
    if (!activeConversationId.value) throw new Error('请先选择对话')
    const goal = goals.value.find((entry) => entry.id === goalId)
    if (!goal) throw new Error('目标不存在')
    try {
      await GoalService.UpdateCriteria(activeConversationId.value, goalId, goal.revision, items)
    } finally {
      await refreshActive()
    }
  }

  async function updateBudget(goalId: string, budget: GoalBudgetInput) {
    if (!activeConversationId.value) throw new Error('请先选择对话')
    const goal = goals.value.find((entry) => entry.id === goalId)
    if (!goal) throw new Error('目标不存在')
    try {
      await GoalService.UpdateBudget(activeConversationId.value, goalId, goal.revision, budget)
    } finally {
      await refreshActive()
    }
  }

  async function refreshActive() {
    if (activeConversationId.value) await load(activeConversationId.value)
  }

  // goal_progress 事件只用于触发回查，不直接改写目标事实。
  function applyProgress(ev: { conversationId: string; payload: any }) {
    const p = ev.payload
    if (!p?.goalId || ev.conversationId !== activeConversationId.value) return
    const goal = goals.value.find((entry) => entry.id === p.goalId)
    if (goal && typeof p.revision === 'number' && p.revision < goal.revision) return
    progress.value[p.goalId] = {
      turn: p.turn ?? 0,
      status: p.status ?? '',
      detail: p.detail ?? '',
      inputTokens: p.inputTokens ?? 0,
      outputTokens: p.outputTokens ?? 0,
      revision: p.revision ?? goal?.revision ?? 0,
      stopReason: p.stopReason ?? '',
      activeDurationMs: p.activeDurationMs ?? 0,
    }
    void refreshActive().catch(() => undefined)
  }

  const activeGoal = () =>
    goals.value.find((g) => ['active', 'paused', 'blocked', 'awaiting_review'].includes(g.status))

  registerMemoryDiagnostics('goal', () => ({
    goals: goals.value.length,
    progress: Object.keys(progress.value).length,
  }))

  return {
    goals,
    progress,
    selectConversation,
    forgetProgress,
    start,
    pause,
    resume,
    cancel,
    confirm,
    confirmCriteria,
    confirmCriterion,
    updateObjective,
    updateCriteria,
    updateBudget,
    applyProgress,
    activeGoal,
  }
})
