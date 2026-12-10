import { ref } from 'vue'
import type { SettingsCategory } from './useSettingsDialog'
import type { ConversationTaskDTO } from '@/api'
import { useConversationStore } from '@/stores/conversation'
import { useConversationTasksStore, type TaskResumeTarget } from '@/stores/conversationTasks'
import { useWorkspaceStore } from '@/stores/workspace'
import { taskCanContinue, type TaskAction } from './taskPresentation'

interface TaskActionsOptions {
  conversationId: () => string | null
  modelRef: () => string
  presetId: () => string
  approvalMode: () => string
  focusComposer: () => Promise<void>
  locateSource: (task: ConversationTaskDTO) => Promise<void>
  openSettings: (section: SettingsCategory) => void
}

export function useTaskActions(options: TaskActionsOptions) {
  const conversationStore = useConversationStore()
  const taskStore = useConversationTasksStore()
  const workspaceStore = useWorkspaceStore()
  const submitting = ref('')
  const error = ref('')

  function isSubmitting(key: string): boolean {
    return submitting.value === key
  }

  function targetForTask(task: ConversationTaskDTO): TaskResumeTarget {
    return {
      kind: 'task', conversationId: task.conversationId, taskId: task.id,
      title: task.title, revision: task.revision,
    }
  }

  async function continueTask(task: ConversationTaskDTO): Promise<void> {
    const conversationId = options.conversationId()
    if (!conversationId || task.conversationId !== conversationId || !taskCanContinue(task)) {
      throw new Error('任务状态已更新，请刷新后重试。')
    }
    const key = task.id
    if (submitting.value) return
    submitting.value = key
    taskStore.markStarting(task)
    error.value = ''
    const content = '继续'
    const modelRef = options.modelRef()
    const presetId = options.presetId()
    const approvalMode = options.approvalMode()
    const intent = JSON.stringify({ taskId: task.id, expectedRevision: task.revision, content, modelRef, presetId, approvalMode })
    const requestId = taskStore.requestId(conversationId, intent)
    try {
      const result = await conversationStore.continueTask(targetForTask(task), {
        requestId, content, modelRef, presetId, reasoningEffort: '', approvalMode,
      })
      if (!result) return
      taskStore.finishRequest(conversationId, requestId)
      taskStore.clearResume(conversationId)
      await taskStore.refresh(conversationId)
    } catch (cause: unknown) {
      await taskStore.refresh(conversationId)
      throw cause
    } finally {
      taskStore.clearStarting(task)
      if (submitting.value === key) submitting.value = ''
    }
  }

  async function continueLegacy(conversationId: string, runId: string): Promise<void> {
    if (!conversationId || conversationId !== options.conversationId() || submitting.value) return
    const key = `legacy:${runId}`
    submitting.value = key
    error.value = ''
    const content = '继续'
    const modelRef = options.modelRef()
    const presetId = options.presetId()
    const approvalMode = options.approvalMode()
    const intent = JSON.stringify({ legacyRunId: runId, content, modelRef, presetId, approvalMode })
    const requestId = taskStore.requestId(conversationId, intent)
    const target: TaskResumeTarget = { kind: 'legacy', conversationId, runId, title: `执行 ${runId.slice(0, 6)}` }
    try {
      const result = await conversationStore.continueTask(target, {
        requestId, content, modelRef, presetId, reasoningEffort: '', approvalMode,
      })
      if (!result) return
      taskStore.finishRequest(conversationId, requestId)
      taskStore.clearResume(conversationId)
      void taskStore.refresh(conversationId)
    } catch (cause: unknown) {
      void taskStore.refresh(conversationId)
      throw cause
    } finally {
      if (submitting.value === key) submitting.value = ''
    }
  }

  async function execute(action: TaskAction, task: ConversationTaskDTO): Promise<void> {
    error.value = ''
    if (task.conversationId !== options.conversationId()) return
    if (!task.recovery.allowedActions.includes(action)) throw new Error('当前任务状态不允许此操作。')
    switch (action) {
      case 'continue':
        await continueTask(task)
        return
      case 'supplement':
        taskStore.requestResume(task)
        await options.focusComposer()
        return
      case 'view_run':
        if (task.activeRunId || task.lastRunId) workspaceStore.openRun(task.activeRunId || task.lastRunId)
        return
      case 'view_plan':
      case 'view_goal':
        await options.locateSource(task)
        return
      case 'review':
        taskStore.openOverview(task)
        return
      case 'recheck':
        if (submitting.value) return
        submitting.value = task.id
        try {
          await taskStore.recheckWorkspace(task)
        } finally {
          if (submitting.value === task.id) submitting.value = ''
        }
        return
      case 'open_settings':
        options.openSettings('provider')
        return
      case 'end':
        taskStore.openOverview(task)
        return
    }
  }

  return { submitting, error, isSubmitting, execute, continueLegacy }
}
