/* useGoalCreate：把打开目标弹窗时的目标描述与执行配置一并传递。 */
import { shallowRef } from 'vue'

export interface GoalSelection {
  conversationId: string
  objective: string
  presetId: string
  presetLabel: string
  modelRef: string
  modelLabel: string
  approvalMode: string
  effectiveApprovalMode: string
}

const openRequest = shallowRef<GoalSelection | null>(null)

function requestOpen(selection: GoalSelection) {
  openRequest.value = selection
}

export function useGoalCreate() {
  return { openRequest, requestOpen }
}
