import { ref } from 'vue'
import type { SettingsCategory } from './useSettingsDialog'
import type { ConversationTaskDTO } from '@/api'
import { useConversationStore } from '@/stores/conversation'
import { useConversationTasksStore, type TaskResumeTarget } from '@/stores/conversationTasks'
import { useFullAccessStore } from '@/stores/fullAccess'
import { useProjectStore } from '@/stores/project'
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
  const projectStore = useProjectStore()
  const workspaceStore = useWorkspaceStore()
  const submitting = ref('')
  const error = ref('')

  function isSubmitting(key: string): boolean {
    return submitting.value === key
  }

  function targetForTask(task: ConversationTaskDTO): TaskResumeTarget {
    return {
      kind: 'task', conversationId: task.conversationId, taskId: task.id,
      title: task.title, revision: task.revision, action: 'continue',
    }
  }

  async function startTaskContinuation(task: ConversationTaskDTO): Promise<void> {
    const conversationId = task.conversationId
    taskStore.markStarting(task)
    error.value = ''
    const content = '继续'
    const modelRef = options.modelRef()
    const presetId = options.presetId()
    const approvalMode = options.approvalMode()
    const fullAccessSessionId = useFullAccessStore().sessionFor(conversationId)?.id ?? ''
    const intent = JSON.stringify({ taskId: task.id, expectedRevision: task.revision, content, modelRef, presetId, approvalMode, fullAccessSessionId })
    const requestId = taskStore.requestId(conversationId, intent)
    try {
      const result = await conversationStore.continueTask(targetForTask(task), {
        requestId, content, modelRef, presetId, reasoningEffort: '', approvalMode, action: 'continue',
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
    }
  }

  async function continueTask(task: ConversationTaskDTO): Promise<void> {
    const conversationId = options.conversationId()
    if (!conversationId || task.conversationId !== conversationId || !taskCanContinue(task)) {
      throw new Error('任务状态刚刚更新，请再次点击操作。')
    }
    if (submitting.value) return
    submitting.value = task.id
    try {
      await startTaskContinuation(task)
    } finally {
      if (submitting.value === task.id) submitting.value = ''
    }
  }

  async function bindWorkspaceAndContinue(task: ConversationTaskDTO): Promise<void> {
    const conversationId = options.conversationId()
    if (!conversationId || task.conversationId !== conversationId || submitting.value) return
    submitting.value = task.id
    error.value = ''
    try {
      const bound = await projectStore.chooseAndBind(conversationId)
      if (!bound) return
      conversationStore.upsertConversation(bound)
      await startTaskContinuation(task)
    } finally {
      if (submitting.value === task.id) submitting.value = ''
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
    const fullAccessSessionId = useFullAccessStore().sessionFor(conversationId)?.id ?? ''
    const intent = JSON.stringify({ legacyRunId: runId, content, modelRef, presetId, approvalMode, fullAccessSessionId })
    const requestId = taskStore.requestId(conversationId, intent)
    const target: TaskResumeTarget = { kind: 'legacy', conversationId, runId, title: `执行 ${runId.slice(0, 6)}`, action: 'continue' }
    try {
      const result = await conversationStore.continueTask(target, {
        requestId, content, modelRef, presetId, reasoningEffort: '', approvalMode, action: 'continue',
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
      case 'bind_workspace':
        await bindWorkspaceAndContinue(task)
        return
      case 'supplement':
        taskStore.requestResume(task, 'supplement')
        await options.focusComposer()
        return
      case 'view_run':
        if (task.lastRunId) workspaceStore.openRun(task.lastRunId)
        else await options.locateSource(task)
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
      case 'retry_sync':
        if (submitting.value) return
        submitting.value = task.id
        try {
          await taskStore.retryFinalization(task)
        } finally {
          if (submitting.value === task.id) submitting.value = ''
        }
        return
      case 'open_settings':
        options.openSettings(task.recovery.reasonCode === 'capability_unavailable' ? 'presets' : 'provider')
        return
      case 'end':
        if (submitting.value || typeof window === 'undefined' || !window.confirm('结束任务后保留已有执行记录，是否继续？')) return
        submitting.value = task.id
        try {
          await taskStore.end(task)
        } finally {
          if (submitting.value === task.id) submitting.value = ''
        }
        return
    }
  }

  return { submitting, error, isSubmitting, execute, continueLegacy }
}
