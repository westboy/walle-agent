import { defineStore } from 'pinia'
import { computed, ref, shallowReactive, shallowRef } from 'vue'
import { ChatService, type StreamEvent } from '@/api'
import { registerMemoryDiagnostics } from '../composables/memoryDiagnostics'

export type ConversationObservability = NonNullable<Awaited<ReturnType<typeof ChatService.GetConversationObservability>>>
export type ObservabilityRun = NonNullable<ConversationObservability['run']>
export type ObservabilityContext = NonNullable<ConversationObservability['context']>
export type ConversationContextPage = NonNullable<Awaited<ReturnType<typeof ChatService.ListConversationContextEntries>>>

interface Scope {
  conversationId: string
  runId: string
  modelRef: string
}

export const useConversationObservabilityStore = defineStore('conversationObservability', () => {
  const active = shallowRef<Scope | null>(null)
  const saved = shallowReactive(new Map<string, { scope: Scope; snapshot: ConversationObservability }>())
  const loading = ref(false)
  const error = ref('')
  const expectedRevisions = new Map<string, number>()
  let request = 0
  let refreshTimer: number | undefined
  let retryCount = 0
  const maxSavedConversations = 20

  function pruneSaved(): void {
    while (saved.size > maxSavedConversations) {
      let oldest: string | undefined
      for (const [id, record] of saved) {
        if (active.value?.conversationId === id || record.snapshot.run?.running === true) continue
        oldest = id
        break
      }
      if (!oldest) return
      saved.delete(oldest)
      expectedRevisions.delete(oldest)
    }
  }

  const currentRecord = computed(() => active.value ? saved.get(active.value.conversationId) : undefined)
  const data = computed(() => currentRecord.value?.snapshot)
  const conversationId = computed(() => active.value?.conversationId)
  const selectedModelRef = computed(() => active.value?.modelRef ?? '')
  const run = computed(() => {
    const scope = active.value
    const record = currentRecord.value
    const value = record?.snapshot.run
    if (!scope || !value) return undefined
    if (scope.runId) return value.runId === scope.runId ? value : undefined
    return record.scope === scope ? value : undefined
  })

  function setScope(conversationId: string | null, runId = '', modelRef = ''): void {
    const scope = active.value
    if (scope?.conversationId === conversationId && scope.runId === runId && scope.modelRef === modelRef) return
    clearTimer()
    request++
    retryCount = 0
    loading.value = false
    error.value = ''
    active.value = conversationId ? { conversationId, runId, modelRef } : null
    if (active.value) void refresh()
  }

  function clearTimer(): void {
    if (refreshTimer === undefined) return
    window.clearTimeout(refreshTimer)
    refreshTimer = undefined
  }

  function scheduleRefresh(delay = 120): void {
    if (!active.value || refreshTimer !== undefined) return
    refreshTimer = window.setTimeout(() => {
      refreshTimer = undefined
      void refresh()
    }, delay)
  }

  async function refresh(manual = false): Promise<void> {
    const scope = active.value
    if (!scope) return
    clearTimer()
    if (manual) retryCount = 0
    const attempt = ++request
    loading.value = true
    error.value = ''
    try {
      const snapshot = await ChatService.GetConversationObservability(scope.conversationId, scope.runId, scope.modelRef)
      if (attempt !== request || active.value !== scope) return
      if (!snapshot || snapshot.conversationId !== scope.conversationId) throw new Error('未能读取当前对话的指标。')
      const floor = Math.max(saved.get(scope.conversationId)?.snapshot.revision ?? 0, expectedRevisions.get(scope.conversationId) ?? 0)
      if (snapshot.revision < floor) {
        if (++retryCount <= 3) scheduleRefresh(200)
        else error.value = '对话指标正在同步，请刷新后重试。'
        return
      }
      retryCount = 0
      saved.set(scope.conversationId, { scope, snapshot })
      pruneSaved()
    } catch (cause: unknown) {
      if (attempt === request && active.value === scope) {
        error.value = cause instanceof Error ? cause.message : String(cause)
      }
    } finally {
      if (attempt === request && active.value === scope) loading.value = false
    }
  }

  function applyChanged(event: StreamEvent): void {
    const { conversationId, payload } = event
    const revision = payload?.revision
    if (!conversationId || !Number.isSafeInteger(revision) || revision <= 0) return
    const floor = Math.max(saved.get(conversationId)?.snapshot.revision ?? 0, expectedRevisions.get(conversationId) ?? 0)
    if (revision <= floor) return
    expectedRevisions.set(conversationId, revision)
    if (active.value?.conversationId === conversationId) {
      retryCount = 0
      scheduleRefresh()
    }
  }

  function recheck(conversationId: string): void {
    if (active.value?.conversationId === conversationId) scheduleRefresh()
  }

  function forget(conversationId: string): void {
    if (active.value?.conversationId === conversationId) setScope(null)
    saved.delete(conversationId)
    expectedRevisions.delete(conversationId)
  }

  registerMemoryDiagnostics('conversationObservability', () => ({
    saved: saved.size,
    expectedRevisions: expectedRevisions.size,
    refreshTimer: refreshTimer !== undefined,
    maxSaved: maxSavedConversations,
  }))

  return { data, run, conversationId, selectedModelRef, loading, error, setScope, refresh, applyChanged, recheck, forget }
})
