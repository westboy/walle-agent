import { computed } from 'vue'
import { useConversationTasksStore } from '@/stores/conversationTasks'

export interface ReselectTargetResult {
  clearedReason?: 'task_missing' | 'action_unavailable'
}

export function useTaskContinuation(
  conversationId: () => string | null,
  ordinary: () => boolean,
) {
  const tasks = useConversationTasksStore()
  const target = computed(() => {
    const selection = tasks.resumeTarget
    return ordinary() && selection?.conversationId === conversationId() ? selection : null
  })
  const targetTask = computed(() => {
    const selection = target.value
    return selection?.kind === 'task'
      ? tasks.lists[conversationId() ?? '']?.find((task) => task.id === selection.taskId)
      : undefined
  })
  const stale = computed(() => {
    const selection = target.value
    if (selection?.kind !== 'task') return false
    const task = targetTask.value
    return !task || task.revision !== selection.revision || !tasks.currentRevision(task) ||
      !task.recovery.allowedActions.includes(selection.action)
  })

  function clearTarget(): void {
    const id = conversationId()
    if (id) tasks.clearResume(id)
  }

  function reloadTasks(): void {
    const id = conversationId()
    if (id && !tasks.loading[id]) void tasks.refresh(id)
  }

  async function reselectTarget(): Promise<ReselectTargetResult> {
    const selection = target.value
    if (selection?.kind !== 'task') return {}
    await tasks.refresh(selection.conversationId)
    if (target.value !== selection) return {}
    const task = targetTask.value
    if (!task) {
      tasks.clearResume(selection.conversationId)
      return { clearedReason: 'task_missing' }
    }
    if (task.recovery.allowedActions.includes(selection.action)) {
      tasks.requestResume(task, selection.action)
      return {}
    }
    // 原动作（如补充信息）已不可用时解除旧关联，绝不静默改成 continue 去执行。
    tasks.clearResume(selection.conversationId)
    return { clearedReason: 'action_unavailable' }
  }

  return { target, targetTask, stale, clearTarget, reloadTasks, reselectTarget }
}
