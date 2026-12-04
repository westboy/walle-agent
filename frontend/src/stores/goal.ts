import { defineStore } from 'pinia'
import { ref } from 'vue'
import { GoalService, type GoalDTO, type StartGoalInput } from '@/api'

/* Goal Store：当前会话的目标列表与运行态。
 * goal_progress 事件由 conversation store 转发到 applyProgress。 */
export const useGoalStore = defineStore('goal', () => {
  const goals = ref<GoalDTO[]>([])
  const activeConversationId = ref<string | null>(null)
  let listRequest = 0

  // goalId → 最新进度（事件驱动实时更新）
  const progress = ref<Record<string, { turn: number; status: string; detail: string; inputTokens: number; outputTokens: number }>>({})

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
    if (conversationId) await load(conversationId)
  }

  async function start(input: StartGoalInput) {
    await GoalService.Start(input)
    await load(input.conversationId)
  }

  async function pause(goalId: string) {
    await GoalService.Pause(goalId)
    await refreshActive()
  }

  async function resume(goalId: string) {
    await GoalService.Resume(goalId)
    await refreshActive()
  }

  async function cancel(goalId: string) {
    await GoalService.Cancel(goalId)
    await refreshActive()
  }

  async function confirm(goalId: string) {
    await GoalService.Confirm(goalId)
    await refreshActive()
  }

  async function refreshActive() {
    if (activeConversationId.value) await load(activeConversationId.value)
  }

  // goal_progress 事件入口
  function applyProgress(ev: { conversationId: string; payload: any }) {
    const p = ev.payload
    if (!p?.goalId) return
    progress.value[p.goalId] = {
      turn: p.turn ?? 0,
      status: p.status ?? '',
      detail: p.detail ?? '',
      inputTokens: p.inputTokens ?? 0,
      outputTokens: p.outputTokens ?? 0,
    }
    const goal = goals.value.find((entry) => entry.id === p.goalId)
    if (['awaiting_review', 'completed', 'failed', 'paused', 'blocked', 'cancelled'].includes(p.status)) {
      if (goal) {
        goal.status = p.status
      } else if (ev.conversationId === activeConversationId.value) {
        void refreshActive().catch(() => undefined)
      }
    }
  }

  const activeGoal = () =>
    goals.value.find((g) => ['active', 'paused', 'blocked', 'awaiting_review'].includes(g.status))

  return { goals, progress, selectConversation, start, pause, resume, cancel, confirm, applyProgress, activeGoal }
})
