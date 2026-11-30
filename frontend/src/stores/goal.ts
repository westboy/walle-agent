import { defineStore } from 'pinia'
import { ref } from 'vue'
import { GoalService, type GoalDTO } from '@/api'

/* Goal Store：当前会话的目标列表与运行态。
 * goal_progress 事件由 conversation store 转发到 applyProgress。 */
export const useGoalStore = defineStore('goal', () => {
  const goals = ref<GoalDTO[]>([])
  const loaded = ref(false)

  // goalId → 最新进度（事件驱动实时更新）
  const progress = ref<Record<string, { turn: number; status: string; detail: string; inputTokens: number; outputTokens: number }>>({})

  async function load(conversationId: string) {
    goals.value = await GoalService.List(conversationId)
    loaded.value = true
  }

  async function start(conversationId: string, objective: string, criterion: string, maxTurns = 10) {
    await GoalService.Start({
      conversationId,
      objective,
      criterion,
      maxTurns,
      maxTokens: 0,
      maxDurationMin: 0,
    })
    await load(conversationId)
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

  async function refreshActive() {
    if (activeConversationId.value) await load(activeConversationId.value)
  }

  // 当前会话 ID（由 ChatView 设置，供事件处理定位）
  const activeConversationId = ref<string | null>(null)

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
    // 终态时刷新列表
    if (['completed', 'failed', 'blocked', 'cancelled'].includes(p.status)) {
      void refreshActive()
    }
  }

  const activeGoal = () =>
    goals.value.find((g) => ['active', 'paused', 'blocked'].includes(g.status))

  return { goals, progress, loaded, activeConversationId, load, start, pause, resume, cancel, applyProgress, activeGoal }
})
