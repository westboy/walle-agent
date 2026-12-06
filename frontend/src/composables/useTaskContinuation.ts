import { computed, ref, watch, type Ref } from 'vue'
import { conversationTaskContinuable, useConversationTasksStore } from '@/stores/conversationTasks'

export function useTaskContinuation(
  conversationId: () => string | null,
  draft: Ref<string>,
  ordinary: () => boolean,
) {
  const tasks = useConversationTasksStore()
  const sendPlain = ref(false)
  const exactContinue = computed(() => draft.value.trim() === '继续')
  const conversationTasks = computed(() => tasks.lists[conversationId() ?? ''])
  const target = computed(() => {
    const selection = tasks.resumeTarget
    return ordinary() && selection?.conversationId === conversationId() ? selection : null
  })
  const targetTask = computed(() => {
    const selection = target.value
    return selection?.kind === 'task' ? conversationTasks.value?.find((task) => task.id === selection.taskId) : undefined
  })
  const stale = computed(() => {
    const selection = target.value
    if (selection?.kind !== 'task') return false
    const task = targetTask.value
    return !task || task.revision !== selection.revision || !tasks.currentRevision(task)
  })
  const lookupError = computed(() => tasks.errors[conversationId() ?? ''])
  const awaitingLookup = computed(() =>
    ordinary() && exactContinue.value && !sendPlain.value && !target.value &&
    (!conversationTasks.value || !!lookupError.value),
  )
  const candidates = computed(() =>
    (conversationTasks.value ?? []).filter((task) => conversationTaskContinuable(task) && tasks.currentRevision(task)),
  )
  const chooseTarget = computed(() =>
    ordinary() && exactContinue.value && !target.value && !sendPlain.value && !awaitingLookup.value && candidates.value.length > 1,
  )

  watch([conversationId, exactContinue], ([id, exact], [previousId]) => {
    sendPlain.value = false
    if (previousId && id !== previousId) tasks.clearResume(previousId)
    if (id && !exact && target.value?.kind === 'task' && target.value.implicit) tasks.clearResume(id)
  })

  watch([exactContinue, ordinary, candidates, sendPlain, awaitingLookup, target], () => {
    if (!ordinary() || !exactContinue.value || sendPlain.value || awaitingLookup.value || target.value) return
    if (candidates.value.length === 1) tasks.requestResume(candidates.value[0], true)
  }, { immediate: true })

  function clearTarget(): void {
    const id = conversationId()
    if (!id) return
    sendPlain.value = true
    tasks.clearResume(id)
  }

  function selectTarget(taskId: string): void {
    const task = candidates.value.find((item) => item.id === taskId)
    if (task) tasks.requestResume(task)
  }

  function reloadTasks(): void {
    const id = conversationId()
    if (id && !tasks.loading[id]) void tasks.refresh(id)
  }

  async function reselectTarget(): Promise<void> {
    const selection = target.value
    if (selection?.kind !== 'task') return
    await tasks.refresh(selection.conversationId)
    if (target.value !== selection || lookupError.value) return
    if (targetTask.value && conversationTaskContinuable(targetTask.value) && tasks.currentRevision(targetTask.value)) {
      tasks.requestResume(targetTask.value)
    }
  }

  return { target, targetTask, stale, lookupError, awaitingLookup, chooseTarget, candidates, clearTarget, selectTarget, reloadTasks, reselectTarget }
}
