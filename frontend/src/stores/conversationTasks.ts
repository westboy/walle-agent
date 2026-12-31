import { defineStore } from 'pinia'
import { reactive, ref } from 'vue'
import { ChatService, type ConversationTaskDTO, type StreamEvent } from '@/api'
import { registerMemoryDiagnostics } from '../composables/memoryDiagnostics'

export type TaskResumeAction = 'continue' | 'supplement'

export type TaskResumeTarget =
  | { kind: 'task'; conversationId: string; taskId: string; title: string; revision: number; action: TaskResumeAction }
  | { kind: 'legacy'; conversationId: string; runId: string; title: string; action: TaskResumeAction }

export type OperationResolution =
  | 'verified_applied'
  | 'verified_not_applied'
  | 'retry_authorized'
  | 'no_retry_required'
  | 'accepted_failure'
  | 'superseded'

const activeStates = new Set(['pending', 'running', 'waiting_approval'])
export function conversationTaskActive(task: ConversationTaskDTO): boolean {
  return !!task.activeRunId && activeStates.has(task.status)
}

export const useConversationTasksStore = defineStore('conversationTasks', () => {
  const lists = ref<Record<string, ConversationTaskDTO[]>>({})
  const selectedByConversation = ref<Record<string, string>>({})
  const loading = ref<Record<string, boolean>>({})
  const errors = ref<Record<string, string>>({})
  const resumeTarget = ref<TaskResumeTarget | null>(null)
  const lastChanged = ref<StreamEvent | null>(null)
  const overviewRequest = ref<{ conversationId: string; taskId: string } | null>(null)
  const starting = ref<Record<string, boolean>>({})
  const requests = new Map<string, number>()
  const submissions = new Map<string, { intent: string; requestId: string }>()
  const updates = reactive(new Map<string, Map<string, number>>())
  const maxCachedConversations = 20

  function pruneLists(): void {
    while (Object.keys(lists.value).length > maxCachedConversations) {
      const oldest = Object.keys(lists.value).find(id => !(lists.value[id] ?? []).some(conversationTaskActive))
      if (!oldest) return
      requests.set(oldest, (requests.get(oldest) ?? 0) + 1)
      delete lists.value[oldest]
      delete loading.value[oldest]
      delete errors.value[oldest]
      delete selectedByConversation.value[oldest]
      updates.delete(oldest)
    }
  }

  function forget(conversationId: string): void {
    requests.set(conversationId, (requests.get(conversationId) ?? 0) + 1)
    delete lists.value[conversationId]
    delete selectedByConversation.value[conversationId]
    delete loading.value[conversationId]
    delete errors.value[conversationId]
    delete starting.value[conversationId]
    updates.delete(conversationId)
    submissions.delete(conversationId)
    clearResume(conversationId)
    if (overviewRequest.value?.conversationId === conversationId) overviewRequest.value = null
  }

  function select(conversationId: string, taskId: string): void {
    if (lists.value[conversationId]?.some((task) => task.id === taskId)) {
      selectedByConversation.value[conversationId] = taskId
    }
  }

  async function refresh(conversationId: string): Promise<void> {
    const request = (requests.get(conversationId) ?? 0) + 1
    requests.set(conversationId, request)
    loading.value[conversationId] = true
    errors.value[conversationId] = ''
    try {
      const rows = await ChatService.ListConversationTasks(conversationId)
      if (requests.get(conversationId) !== request) return
      const previous = new Map((lists.value[conversationId] ?? []).map((task) => [task.id, task]))
      const revisions = updates.get(conversationId)
      const next = (rows ?? []).filter((task) => task.conversationId === conversationId).flatMap((task) => {
        const saved = previous.get(task.id)
        previous.delete(task.id)
        const expected = Math.max(saved?.revision ?? 0, revisions?.get(task.id) ?? 0)
        if (task.revision >= expected) return [task]
        return saved ? [saved] : []
      })
      const list = [
        ...next,
        ...[...previous.values()].filter((task) => revisions?.has(task.id)),
      ]
      lists.value[conversationId] = list
      pruneLists()
      if (revisions && [...revisions].some(([id, revision]) =>
        !list.some((task) => task.id === id && task.revision >= revision),
      )) {
        errors.value[conversationId] = '任务列表正在更新，请重试。'
      }
    } catch (cause: unknown) {
      if (requests.get(conversationId) === request) {
        errors.value[conversationId] = cause instanceof Error ? cause.message : String(cause)
      }
    } finally {
      if (requests.get(conversationId) === request) loading.value[conversationId] = false
    }
  }

  // 返回是否接受这条通知，避免调用方用已被任务修订过滤掉的旧标识重新接管前台。
  function applyChanged(event: StreamEvent): boolean {
    const { conversationId, payload } = event
    const taskId = payload?.taskId
    const revision = payload?.revision
    if (!conversationId || typeof taskId !== 'string' || !taskId || !Number.isSafeInteger(revision) || revision < 1) return false
    if (payload?.finalizationPending) {
      lastChanged.value = event
      if (Object.hasOwn(lists.value, conversationId) || loading.value[conversationId]) void refresh(conversationId)
      return true
    }
    let revisions = updates.get(conversationId)
    if (!revisions) updates.set(conversationId, revisions = new Map())
    const storedRevision = lists.value[conversationId]?.find((task) => task.id === taskId)?.revision ?? 0
    if (revision <= Math.max(storedRevision, revisions.get(taskId) ?? 0)) return false
    revisions.set(taskId, revision)
    lastChanged.value = event
    if (Object.hasOwn(lists.value, conversationId) || loading.value[conversationId]) void refresh(conversationId)
    return true
  }

  function requestResume(task: ConversationTaskDTO, action: TaskResumeAction = 'continue'): void {
    select(task.conversationId, task.id)
    resumeTarget.value = {
      kind: 'task', conversationId: task.conversationId, taskId: task.id,
      title: task.title, revision: task.revision, action,
    }
  }

  function openOverview(task: ConversationTaskDTO): void {
    select(task.conversationId, task.id)
    overviewRequest.value = { conversationId: task.conversationId, taskId: task.id }
  }

  function markStarting(task: ConversationTaskDTO): void {
    starting.value[task.id] = true
  }

  function clearStarting(task: ConversationTaskDTO): void {
    delete starting.value[task.id]
  }

  function clearResume(conversationId: string): void {
    if (resumeTarget.value?.conversationId === conversationId) resumeTarget.value = null
  }

  function requestId(conversationId: string, intent: string): string {
    const existing = submissions.get(conversationId)
    if (existing?.intent === intent) return existing.requestId
    const id = crypto.randomUUID()
    submissions.set(conversationId, { intent, requestId: id })
    return id
  }

  function finishRequest(conversationId: string, requestId: string): void {
    if (submissions.get(conversationId)?.requestId === requestId) submissions.delete(conversationId)
  }

  function currentRevision(task: ConversationTaskDTO): boolean {
    return (updates.get(task.conversationId)?.get(task.id) ?? 0) <= task.revision
  }

  function applyTask(task: ConversationTaskDTO | null): void {
    if (!task || !currentRevision(task)) return
    const rows = lists.value[task.conversationId] ?? []
    const old = rows.find((entry) => entry.id === task.id)
    if (old && old.revision > task.revision) return
    lists.value[task.conversationId] = [task, ...rows.filter((entry) => entry.id !== task.id)]
  }

  async function resolveOperation(
    task: ConversationTaskDTO, operationId: string, resolution: OperationResolution, evidence: string,
  ): Promise<void> {
    try {
      applyTask(await ChatService.ResolveTaskOperation(task.conversationId, task.id, operationId, task.revision, resolution, evidence))
    } finally {
      void refresh(task.conversationId)
    }
  }

  async function end(task: ConversationTaskDTO): Promise<void> {
    try {
      applyTask(await ChatService.EndTask(task.conversationId, task.id, task.revision))
    } finally {
      void refresh(task.conversationId)
    }
  }

  async function recheckWorkspace(task: ConversationTaskDTO): Promise<void> {
    try {
      applyTask(await ChatService.RecheckTaskWorkspace(task.conversationId, task.id, task.revision))
    } finally {
      void refresh(task.conversationId)
    }
  }

  async function retryFinalization(task: ConversationTaskDTO): Promise<void> {
    try {
      applyTask(await ChatService.RetryTaskFinalization(task.conversationId, task.id, task.revision))
    } finally {
      void refresh(task.conversationId)
    }
  }

  registerMemoryDiagnostics('conversationTasks', () => ({
    conversations: Object.keys(lists.value).length,
    tasks: Object.values(lists.value).reduce((total, rows) => total + rows.length, 0),
    updates: updates.size,
    requests: requests.size,
    maxConversations: maxCachedConversations,
  }))

  return {
    lists, selectedByConversation, loading, errors, resumeTarget, lastChanged, overviewRequest, starting,
    select, refresh, applyChanged, currentRevision, requestResume, clearResume, markStarting, clearStarting,
    requestId, finishRequest, openOverview, resolveOperation, end, recheckWorkspace, retryFinalization, forget,
  }
})
