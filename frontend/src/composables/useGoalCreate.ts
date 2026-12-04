/* useGoalCreate：把用户打开目标弹窗时的模型与模式一并传递。 */
import { shallowRef } from 'vue'

export interface GoalSelection {
  conversationId: string
  presetId: string
  presetLabel: string
  modelRef: string
  modelLabel: string
}

const openRequest = shallowRef<GoalSelection | null>(null)

function requestOpen(selection: GoalSelection) {
  openRequest.value = selection
}

export function useGoalCreate() {
  return { openRequest, requestOpen }
}
