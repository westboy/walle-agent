/* 会话 Store：会话列表 / 消息树 / 流式状态 / 工具调用 / 思考流 / 审批队列 / 多模型对比。
 * 核心是 onStreamEvent —— StreamEvent 协议的唯一前端入口（工程契约 §6.1）；
 * 对比影子会话在开始运行前登记，按已知 conversationId 路由。 */
import { defineStore } from 'pinia'
import { computed, onScopeDispose, ref, shallowReactive, shallowRef } from 'vue'
import {
  ChatService, CompareService, Events, RunResultService, SkillService,
  type ConversationDTO, type ConversationSummaryDTO, type ConversationPageRequest, type FullAccessInput, type FullAccessSessionInput, type MessageDTO, type SendResult, type StreamEvent,
  type TaskContinueRequest, type TaskContinueResult,
  type ChatInputSubmitInput, type ChatInputSubmitResultDTO,
} from '@/api'
import { useConfigStore } from './config'
import { useChatQueueStore } from './chatQueue'
import { useConversationObservabilityStore } from './conversationObservability'
import { useConversationTasksStore, conversationTaskActive, type TaskResumeTarget } from './conversationTasks'
import { CONVERSATION_PAGE_SIZE, conversationGroupKey, conversationTime, mergeListChanges, orderedVisibleConversations } from './conversationNavigation'
import { dialogueDisplayTitle } from '../composables/dialogueLabels'
import {
  conversationCompletionBadge, isCompletionBaselineSeeded, markCompletionBaselineSeeded,
  readAcknowledgedCompletions, writeAcknowledgedCompletions,
} from '../composables/conversationCompletion'
import { cleanUserFacingError, taskFailureDescription } from '../composables/taskPresentation'
import { mergeSubagentStates, subagentStateFromSummary } from '../composables/taskOverview'
import { orderSubagentsByBatchIndex, subagentBatchIndex } from '../composables/subagentOrder'
import { mergeModelRetryEntries, modelRetryEntriesFromParts, parseModelRetryPayload, type ModelRetryEntry } from '../composables/modelRetry'
import { registerMemoryDiagnostics } from '../composables/memoryDiagnostics'
import { estimateStreamEventBytes, estimateValueBytes, MEMORY_BUDGETS } from '../composables/memoryBudget'
import { RunReconciler, type RunReconcileRequest } from '../composables/runReconciler'
import { useFullAccessStore } from './fullAccess'
import { useGitContextStore } from './gitContext'
import { useMessageOutputsStore } from './messageOutputs'
import { useMessageProgressStore } from './messageProgress'
import { useProjectStore } from './project'
import type { RunMetricsSnapshot } from './runMetrics'

export interface ConversationGroupState {
  loaded: boolean
  // 首屏与分页等用户可见加载；后台摘要刷新不能复用该状态，否则会改变“加载更多”按钮。
  loading: boolean
  refreshing: boolean
  error: string
  hasMore: boolean
  cursor: string
}

interface PendingConversationGroup {
  changes: Map<string, ConversationSummaryDTO | null>
  promise: Promise<void>
  silent: boolean
}

export interface StreamingState {
  buffer: string
  status: 'streaming' | 'done' | 'error' | 'cancelled'
  lastSeq: number
}

export interface ApprovalRequest {
  toolCallId: string
  runId: string
  conversationId: string
  projectId?: string
  messageId?: string
  workspace?: string
  workspaceMode?: string
  toolName: string
  toolIdentity?: string
  toolVersion?: string
  toolRevision?: number
  progressBatchId?: string
  progressCallId?: string
  input: any
  risk: string
  rememberScope?: 'conversation' | 'run'
}

export interface ToolCallState {
  toolCallId: string
  name: string
  input: any
  status: 'pending' | 'running' | 'done' | 'error'
  output?: string
  error?: string
  durationMs?: number
}

export interface ThinkingState {
  buffer: string
}

export interface SubagentState {
  childRunId: string
  childConversationId: string
  brief: string
  status: 'running' | 'done' | 'failed' | 'unknown'
  summary?: string
  failureCode?: string
  progressBatchId?: string
  progressCallId?: string
  batchIndex?: number
}

export interface SubagentDetailState {
  parentConversationId: string
  subagent: SubagentState
}

/** 对比槽位按影子会话关联事件，最终与后端结果对账。 */
export interface CompareSlotState {
  modelRef: string
  modelName: string
  conversationId: string
  assistantMessageId: string
  runId: string
  status: 'pending' | 'streaming' | 'done' | 'error' | 'cancelled'
  answer: string
  error: string
  durationMs: number
  inputTokens: number
  outputTokens: number
  lastSeq: number
}

interface CompareState {
  groupId: string
  running: boolean
  stopping: boolean
  startedAt: number
  slots: CompareSlotState[]
}

interface ForegroundSend {
  runId: string
  messageId: string
  awaitingAuthorization: boolean
  stopping: boolean
  earlyEvents: StreamEvent[]
  earlyEventsBytes: number
  reconcileToken: object
}

interface RunMetricsEntry {
  conversationId: string
  seq: number
  terminal: boolean
  snapshot: RunMetricsSnapshot | null
}

// 摘要请求在后端最长等待 60 秒，前端多留一点余量后清理临时提示。
const contextCompressionTimeoutMs = 65_000
const maxCachedConversationDetails = MEMORY_BUDGETS.conversationDetails.maxEntries
const maxRunMetricsPerConversation = 10
const maxTerminalMessages = 256

function reasoningEffortChoiceKey(conversationId: string, modelRef: string): string {
  return `${conversationId}\u0000${modelRef}`
}

const terminalGuardedEventTypes = new Set([
  'delta', 'thinking', 'tool_call', 'tool_result',
  'model_retry', 'context_compression_status', 'conversation_progress_changed',
  'run_file_changed', 'interrupt',
])

export const useConversationStore = defineStore('conversation', () => {
  const projectStore = useProjectStore()
  const taskStore = useConversationTasksStore()
  const conversations = ref<ConversationSummaryDTO[]>([])
  const conversationOptions = ref<ConversationSummaryDTO[]>([])
  const conversationDetails = ref<Record<string, ConversationDTO>>({})
  const activeId = ref<string | null>(null)
  const activeConversation = computed(() => {
    const id = activeId.value
    if (!id) return null
    return conversationDetails.value[id] ?? conversations.value.find((entry) => entry.id === id) ?? null
  })
  // 当前激活对话所属项目；只有打开的项目能作为新建对话的作用域。
  const activeProjectId = computed(() => {
    const projectId = activeConversation.value?.projectId ?? ''
    return projectId && projectStore.openProjects.some((project) => project.id === projectId) ? projectId : ''
  })
  const approvalChoices = ref<Record<string, string>>({})
  const activeApprovalMode = computed(() => activeId.value ? approvalChoices.value[activeId.value] ?? '' : '')
  // 输入框会随空态/会话态重挂载，推理等级由会话级状态按会话与模型保留。
  const reasoningEffortChoices = ref<Record<string, string>>({})
  const hiddenConversationIds = ref(new Set<string>())
  const visibleConversations = computed(() => orderedVisibleConversations(
    conversations.value.filter((entry) => !hiddenConversationIds.value.has(entry.id)),
    new Set(projectStore.openProjects.map((project) => project.id)),
  ))
  const conversationGroups = ref<Record<string, ConversationGroupState>>({})
  const pendingConversationGroups = new Map<string, PendingConversationGroup>()
  // 分页在途时任务事件仍可能到达；合并为一次分页后的后台刷新，避免静默请求被分页吞掉。
  const deferredConversationGroupRefreshes = new Set<string>()
  const queuedConversationGroupLoads = new Map<string, Promise<void>>()
  const summaryRefreshTimers = new Map<string, number>()
  const recentActivity = new Map<string, string>()
  const acknowledgedCompletions = ref<Record<string, string>>(readAcknowledgedCompletions())
  const messages = ref<Record<string, MessageDTO[]>>({})
  // 历史消息首次加载中的会话 → 加载令牌：界面据此显示加载态，避免把“尚未加载”误显示成欢迎空态。
  const messagesLoading = ref<Record<string, number>>({})
  let messagesLoadingSeq = 0
  const modelRetries = ref<Record<string, ModelRetryEntry[]>>({})
  const streaming = ref<Record<string, StreamingState>>({})
  const contextCompressing = ref<Record<string, boolean>>({})
  const contextCompressionTimers = new Map<string, number>()
  const thinkingCleanupTimers = new Map<string, ReturnType<typeof setTimeout>>()
  const toolCalls = ref<Record<string, ToolCallState[]>>({})
  const thinking = ref<Record<string, ThinkingState>>({})
  const subagents = ref<Record<string, SubagentState[]>>({})
  const subagentDetail = ref<SubagentDetailState | null>(null)
  const pendingApprovals = ref<ApprovalRequest[]>([])
  const deferredApprovalId = ref('')
  const selectedApproval = ref<ApprovalRequest>()
  const currentApproval = computed(() =>
    pendingApprovals.value.find((approval) => approval === selectedApproval.value) ?? pendingApprovals.value[0],
  )
  const notifications = ref<{ id: number; title: string; body: string; taskId?: string; conversationId?: string; runId?: string }[]>([])
  const error = ref('')
  const foreground = ref<Record<string, ForegroundSend>>({})
  // 未选中会话可能只收到任务通知，没有前台请求；必须记下标记属于哪次执行。
  const runningTaskRuns = shallowReactive(new Map<string, string>())
  const runMetrics = shallowReactive(new Map<string, RunMetricsEntry>())
  const terminalRuns = shallowReactive(new Map<string, { conversationId: string; messageId: string }>())
  const workItemsChanged = shallowRef<StreamEvent | null>(null)

  function isTerminalRun(conversationId: string, runId: string, messageId?: string): boolean {
    const terminal = terminalRuns.get(runId)
    return terminal?.conversationId === conversationId && (!messageId || terminal.messageId === messageId)
  }

  // 任务列表可晚于 Run 终态刷新；仅排除这次执行，不改任务状态或恢复资格。
  function runningTask(id: string) {
    return (taskStore.lists[id] ?? []).find(task =>
      conversationTaskActive(task) && !isTerminalRun(id, task.activeRunId ?? ''))
  }

  const activeTask = computed(() => activeId.value ? runningTask(activeId.value) : undefined)
  const foregroundRunId = computed(() => activeId.value ? foreground.value[activeId.value]?.runId || activeTask.value?.activeRunId || null : null)

  const comparisons = ref<Record<string, CompareState>>({})
  const selectedCompare = computed(() => activeId.value ? comparisons.value[activeId.value] : undefined)
  const compareSlots = computed(() => selectedCompare.value?.slots ?? [])
  const comparing = computed(() => selectedCompare.value?.running ?? false)
  const fullAccessConfirming = computed(() => !!(activeId.value && foreground.value[activeId.value]?.awaitingAuthorization))
  const busy = computed(() => comparing.value || !!(activeId.value && foreground.value[activeId.value]) || !!activeTask.value)
  const runningConversationIds = computed(() => {
    const ids = new Set(runningTaskRuns.keys())
    for (const [id, request] of Object.entries(foreground.value)) {
      if (!request.awaitingAuthorization) ids.add(id)
    }
    for (const [id, state] of Object.entries(comparisons.value)) {
      if (state.running) ids.add(id)
    }
    for (const id of Object.keys(taskStore.lists)) {
      if (runningTask(id)) ids.add(id)
    }
    return ids
  })
  const isConversationRunning = (id: string): boolean => runningConversationIds.value.has(id)
  const isProjectRunning = (projectId: string): boolean => conversations.value.some((conversation) =>
    conversation.projectId === projectId && isConversationRunning(conversation.id),
  )
  const sending = computed(() => busy.value && !fullAccessConfirming.value)
  const stopping = computed(() =>
    selectedCompare.value?.running
      ? selectedCompare.value.stopping
      : !!(activeId.value && foreground.value[activeId.value]?.stopping),
  )
  const messageRequests = new Map<string, number>()
  const titleRequests = new Map<string, symbol>()
  const notificationByteSizes = new Map<number, number>()
  let notificationsBytes = 0
  const runMetricsBytes = new Map<string, number>()
  let runMetricsTotalBytes = 0
  const reconcileExhausted = ref<Record<string, boolean>>({})
  const runReconciler = new RunReconciler({
    isActive: request => isRunReconcileActive(request),
    reconcile: request => reconcileRunOnce(request),
    onExhausted: request => { reconcileExhausted.value[request.messageId] = true },
  })

  // 模型展示名：取 config store 的「Provider · 模型」，缺失回退引用本身
  function modelLabel(ref: string): string {
    const m = useConfigStore().availableModels().find((x) => x.ref === ref)
    return m?.label ?? ref
  }

  // goal/task 事件转发到对应 store（动态 import 避免循环依赖）
  async function forwardToStores(ev: StreamEvent) {
    if (ev.type === 'goal_progress') {
      const { useGoalStore } = await import('./goal')
      useGoalStore().applyProgress(ev as any)
    } else if (ev.type === 'task_notify') {
      const { useTaskStore } = await import('./task')
      const n = useTaskStore().applyNotify(ev.payload)
      pushNotification({
        id: Date.now() + Math.random(), title: n.title, body: n.body,
        taskId: ev.payload?.taskId, conversationId: ev.conversationId || ev.payload?.conversationId,
        runId: ev.runId || ev.payload?.runId,
      })
    } else if (ev.type === 'plan_changed') {
      const { usePlanStore } = await import('./plan')
      usePlanStore().applyChanged(ev)
    }
  }

  // 只缓冲新片段，保持已渲染的思考内容和展开状态直到下一帧。
  const pendingThinking = new Map<string, string>()
  let thinkRafId = 0

  function flushThinking(messageId: string): void {
    const pending = pendingThinking.get(messageId)
    if (!pending) return
    pendingThinking.delete(messageId)
    const displayed = thinking.value[messageId]
    if (displayed) displayed.buffer += pending
    else thinking.value[messageId] = { buffer: pending }
  }

  function queueThinking(messageId: string, text: string): void {
    if (!messageId || !text) return
    pendingThinking.set(messageId, (pendingThinking.get(messageId) ?? '') + text)
    if (thinkRafId) return
    thinkRafId = requestAnimationFrame(() => {
      thinkRafId = 0
      for (const id of pendingThinking.keys()) flushThinking(id)
    })
  }

  function clearContextCompression(messageId: string): void {
    const timer = contextCompressionTimers.get(messageId)
    if (timer !== undefined) window.clearTimeout(timer)
    contextCompressionTimers.delete(messageId)
    delete contextCompressing.value[messageId]
  }

  function clearThinkingCleanup(messageId: string): void {
    const timer = thinkingCleanupTimers.get(messageId)
    if (timer !== undefined) globalThis.clearTimeout(timer)
    thinkingCleanupTimers.delete(messageId)
  }

  function scheduleThinkingCleanup(messageId: string): void {
    clearThinkingCleanup(messageId)
    thinkingCleanupTimers.set(messageId, globalThis.setTimeout(() => {
      thinkingCleanupTimers.delete(messageId)
      delete thinking.value[messageId]
    }, 5_000))
  }

  function startContextCompression(messageId: string, runId: string): void {
    if (!messageId || !runId || runMetrics.get(runId)?.terminal || contextCompressing.value[messageId]) return
    contextCompressing.value[messageId] = true
    contextCompressionTimers.set(messageId, window.setTimeout(() => {
      clearContextCompression(messageId)
    }, contextCompressionTimeoutMs))
  }

  // 队列 Run 的流式事件可能早于 chat_queue_changed 到达；按消息身份有界暂存，接管后按身份回放。
  const unclaimedQueueEvents = new Map<string, { events: StreamEvent[]; bytes: number; expiresAt: number }>()
  const unclaimedContentTypes = new Set(['delta', 'thinking', 'usage', 'tool_call', 'tool_result', 'context_compression_status'])
  const unclaimedQueueTtlMs = 60_000
  let unclaimedQueueBytes = 0
  let unclaimedQueueSweep: ReturnType<typeof setInterval> | undefined

  function unclaimedKey(conversationId: string, messageId: string): string {
    return conversationId + ':' + messageId
  }

  function removeUnclaimedQueueBucket(key: string): void {
    const bucket = unclaimedQueueEvents.get(key)
    if (!bucket) return
    unclaimedQueueBytes -= bucket.bytes
    unclaimedQueueEvents.delete(key)
    if (!unclaimedQueueEvents.size && unclaimedQueueSweep !== undefined) {
      clearInterval(unclaimedQueueSweep)
      unclaimedQueueSweep = undefined
    }
  }

  function pruneExpiredUnclaimedQueueEvents(now = Date.now()): void {
    for (const [key, bucket] of unclaimedQueueEvents) {
      if (bucket.expiresAt <= now) removeUnclaimedQueueBucket(key)
    }
  }

  function ensureUnclaimedQueueSweep(): void {
    if (unclaimedQueueSweep !== undefined || !unclaimedQueueEvents.size) return
    unclaimedQueueSweep = setInterval(() => pruneExpiredUnclaimedQueueEvents(), 30_000)
  }

  function bufferUnclaimedQueueEvent(event: StreamEvent): void {
    if (!event.conversationId || !event.messageId || !unclaimedContentTypes.has(event.type)) return
    const bytes = estimateStreamEventBytes(event)
    if (bytes > MEMORY_BUDGETS.earlyEvents.maxBytes) return
    pruneExpiredUnclaimedQueueEvents()
    const key = unclaimedKey(event.conversationId, event.messageId)
    let bucket = unclaimedQueueEvents.get(key)
    if (!bucket) {
      while (unclaimedQueueEvents.size >= MEMORY_BUDGETS.earlyEvents.maxEntries) {
        const oldest = unclaimedQueueEvents.keys().next().value
        if (oldest === undefined) break
        removeUnclaimedQueueBucket(oldest)
      }
      bucket = { events: [], bytes: 0, expiresAt: Date.now() + unclaimedQueueTtlMs }
      unclaimedQueueEvents.set(key, bucket)
    }
    while (bucket.events.length >= 160 || bucket.bytes + bytes > MEMORY_BUDGETS.earlyEvents.maxBytes) {
      const removed = bucket.events.shift()
      if (!removed) break
      bucket.bytes -= estimateStreamEventBytes(removed)
      unclaimedQueueBytes -= estimateStreamEventBytes(removed)
    }
    while (unclaimedQueueBytes + bytes > MEMORY_BUDGETS.earlyEvents.maxBytes) {
      const oldest = unclaimedQueueEvents.keys().next().value
      if (oldest === undefined) break
      if (oldest === key) {
        const removed = bucket.events.shift()
        if (!removed) break
        bucket.bytes -= estimateStreamEventBytes(removed)
        unclaimedQueueBytes -= estimateStreamEventBytes(removed)
        continue
      }
      removeUnclaimedQueueBucket(oldest)
    }
    bucket.events.push(event)
    bucket.bytes += bytes
    unclaimedQueueBytes += bytes
    ensureUnclaimedQueueSweep()
  }

  function drainUnclaimedQueueEvents(conversationId: string, messageId: string): StreamEvent[] {
    const key = unclaimedKey(conversationId, messageId)
    const bucket = unclaimedQueueEvents.get(key)
    if (!bucket) return []
    removeUnclaimedQueueBucket(key)
    if (bucket.expiresAt <= Date.now()) return []
    return bucket.events.slice().sort((a, b) => (a.seq || 0) - (b.seq || 0))
  }

  function adoptForegroundRun(conversationId: string, runId: string, messageId: string): void {
    if (!conversationId || !runId || !messageId || isTerminalRun(conversationId, runId)) return
    let request = foreground.value[conversationId]
    if (!request || (request.runId && request.runId !== runId)) {
      // 同轮 RPC 尚在等待时复用占位；换轮则隔离旧请求和对账令牌。比较与回查都必须拿到 Vue 代理。
      foreground.value[conversationId] = { runId: '', messageId: '', awaitingAuthorization: false, stopping: false, earlyEvents: [], earlyEventsBytes: 0, reconcileToken: {} }
      request = foreground.value[conversationId]
    }
    const adopted = request.runId !== runId || request.messageId !== messageId
    const buffered = [...request.earlyEvents]
    request.earlyEvents = []
    request.earlyEventsBytes = 0
    request.runId = runId
    request.messageId = messageId
    request.awaitingAuthorization = false
    // 前台请求本身已提供运行标记，无须再维护一份副本。
    runningTaskRuns.delete(conversationId)
    if (!streaming.value[messageId]) {
      streaming.value[messageId] = { buffer: '', status: 'streaming', lastSeq: 0 }
    }
    const earlyUnclaimed = drainUnclaimedQueueEvents(conversationId, messageId)
    for (const event of buffered) {
      if (event.messageId === messageId) onStreamEvent(event)
    }
    for (const event of earlyUnclaimed) {
      if (event.messageId === messageId) onStreamEvent(event)
    }
    if (adopted) {
      if (conversationId === activeId.value) void reloadMessages(conversationId).catch(() => undefined)
      if (foreground.value[conversationId] === request) reconcileRun(conversationId, request)
    }
  }

  function bufferEarlyEvent(send: ForegroundSend, event: StreamEvent): void {
    const bytes = estimateStreamEventBytes(event)
    if (bytes > MEMORY_BUDGETS.earlyEvents.maxBytes) return
    while (send.earlyEvents.length >= MEMORY_BUDGETS.earlyEvents.maxEntries ||
        send.earlyEventsBytes + bytes > MEMORY_BUDGETS.earlyEvents.maxBytes) {
      const removed = send.earlyEvents.shift()
      if (!removed) break
      send.earlyEventsBytes -= estimateStreamEventBytes(removed)
    }
    send.earlyEvents.push(event)
    send.earlyEventsBytes += bytes
  }

  function pushNotification(notification: { id: number; title: string; body: string; taskId?: string; conversationId?: string; runId?: string }): void {
    const bytes = estimateValueBytes(notification) + 64
    if (bytes > MEMORY_BUDGETS.notifications.maxBytes) return
    notifications.value.push(notification)
    notificationByteSizes.set(notification.id, bytes)
    notificationsBytes += bytes
    while (notifications.value.length > MEMORY_BUDGETS.notifications.maxEntries ||
        notificationsBytes > MEMORY_BUDGETS.notifications.maxBytes) {
      const removed = notifications.value.shift()
      if (!removed) break
      notificationsBytes -= notificationByteSizes.get(removed.id) ?? 0
      notificationByteSizes.delete(removed.id)
    }
  }

  function pruneConversationDetails(): void {
    while (Object.keys(conversationDetails.value).length > maxCachedConversationDetails) {
      const oldest = Object.keys(conversationDetails.value).find(id => id !== activeId.value &&
        !isConversationRunning(id) && !pendingApprovals.value.some(approval => approval.conversationId === id))
      if (!oldest) return
      delete conversationDetails.value[oldest]
    }
  }

  function removeRunMetric(runId: string): void {
    runMetrics.delete(runId)
    runMetricsTotalBytes -= runMetricsBytes.get(runId) ?? 0
    runMetricsBytes.delete(runId)
  }

  function setRunMetric(runId: string, entry: RunMetricsEntry): void {
    runMetricsTotalBytes -= runMetricsBytes.get(runId) ?? 0
    runMetrics.delete(runId)
    runMetrics.set(runId, entry)
    const bytes = estimateValueBytes(entry.snapshot) + 96
    runMetricsBytes.set(runId, bytes)
    runMetricsTotalBytes += bytes
  }

  function oldestTerminalMetric(conversationId?: string): string | undefined {
    let oldest: string | undefined
    let oldestStarted = Infinity
    for (const [runId, entry] of runMetrics) {
      if (!entry.terminal || conversationId && entry.conversationId !== conversationId) continue
      const started = entry.snapshot?.startedAtMs ?? entry.seq
      if (started < oldestStarted) {
        oldest = runId
        oldestStarted = started
      }
    }
    return oldest
  }

  function pruneRunMetrics(conversationId?: string): void {
    if (conversationId) {
      let count = [...runMetrics.values()].filter(entry => entry.conversationId === conversationId).length
      while (count > maxRunMetricsPerConversation) {
        const runId = oldestTerminalMetric(conversationId)
        if (!runId) break
        removeRunMetric(runId)
        count--
      }
    }
    while (runMetrics.size > MEMORY_BUDGETS.runMetrics.maxEntries ||
        runMetricsTotalBytes > MEMORY_BUDGETS.runMetrics.maxBytes) {
      const runId = oldestTerminalMetric()
      if (!runId) break
      removeRunMetric(runId)
    }
  }

  // ---- 事件入口：StreamEvent 协议 ----
  function recordTerminalRun(conversationId: string, runId: string, messageId: string): void {
    if (!conversationId || !runId) return
    if (runningTaskRuns.get(conversationId) === runId) runningTaskRuns.delete(conversationId)
    pendingApprovals.value = pendingApprovals.value.filter(entry => entry.runId !== runId)
    if (!messageId) return
    removeUnclaimedQueueBucket(unclaimedKey(conversationId, messageId))
    terminalRuns.set(runId, { conversationId, messageId })
    while (terminalRuns.size > maxTerminalMessages) {
      const oldest = terminalRuns.keys().next().value
      if (oldest === undefined) break
      terminalRuns.delete(oldest)
    }
  }

  function isTerminalMessageEvent(event: StreamEvent): boolean {
    return terminalGuardedEventTypes.has(event.type) && isTerminalRun(event.conversationId, event.runId, event.messageId)
  }

  function subagentEventStatus(status: unknown): SubagentState['status'] {
    if (status === 'done') return 'done'
    if (status === 'failed' || status === 'cancelled' || status === 'error') return 'failed'
    if (status === 'unknown') return 'unknown'
    return 'done'
  }

  function syncSubagentDetail(): void {
    const detail = subagentDetail.value
    if (!detail) return
    for (const list of Object.values(subagents.value)) {
      const current = list.find((subagent) => subagent.childRunId === detail.subagent.childRunId)
      if (current) {
        detail.subagent = current
        return
      }
    }
  }

  function adoptQueueSnapshot(conversationId: string, revision: number): void {
    const queue = useChatQueueStore()
    const snap = queue.snapshotFor(conversationId)
    if (!snap?.activeRunId || !snap.activeMessageId || snap.revision !== revision || revision < queue.revisionFor(conversationId)) return
    adoptForegroundRun(conversationId, snap.activeRunId, snap.activeMessageId)
  }

  function refreshQueueRun(conversationId: string, notice?: { revision?: number; activeRunId?: string; activeMessageId?: string }): void {
    const queue = useChatQueueStore()
    const known = queue.revisionFor(conversationId)
    const revision = notice?.revision ?? 0
    if (!Number.isSafeInteger(revision) || revision < 0 || (notice && revision < known)) return
    // 新修订可先接住流；同修订不凭重复通知换轮。稍后以队列 store 验过修订的服务端快照为准。
    const pending = queue.applyChanged(conversationId, revision)
    if (revision > known && notice?.activeRunId && notice.activeMessageId) {
      adoptForegroundRun(conversationId, notice.activeRunId, notice.activeMessageId)
    }
    void pending.then(snap => {
      if (snap) adoptQueueSnapshot(conversationId, snap.revision)
    })
  }

  function onStreamEvent(ev: StreamEvent) {
    if (isTerminalMessageEvent(ev)) return
    useGitContextStore().applyChanged(ev)
    if (ev.type === 'chat_queue_changed') {
      if (ev.conversationId) {
        refreshQueueRun(ev.conversationId, ev.payload ?? {})
        if (!ev.payload?.activeMessageId && ev.conversationId === activeId.value) {
          void reloadMessages(ev.conversationId).catch(() => undefined)
        }
      }
      return
    }
    if (ev.type === 'conversation_title_changed') {
      void ensureConversationLoaded(ev.conversationId, false, false)
        .then(() => refreshConversationTitle(ev.conversationId, true))
        .catch(() => undefined)
      return
    }
    if (ev.type === 'model_retry') {
      if (ev.conversationId === activeId.value || foreground.value[ev.conversationId]) {
        const entry = parseModelRetryPayload(ev.payload)
        if (entry && ev.messageId) {
          modelRetries.value[ev.messageId] = mergeModelRetryEntries(modelRetries.value[ev.messageId] ?? [], [entry])
        }
      }
      return
    }
    if (ev.type === 'conversation_observability_changed') {
      useConversationObservabilityStore().applyChanged(ev)
      return
    }
    if (ev.type === 'conversation_progress_changed') {
      if (ev.conversationId === activeId.value || foreground.value[ev.conversationId]) {
        useMessageProgressStore().changed(ev)
      }
      return
    }
    if (ev.type === 'conversation_task_changed') {
      const payload = ev.payload as { activeRunId?: string; activeMessageId?: string } | undefined
      const accepted = taskStore.applyChanged(ev)
      const conversationId = ev.conversationId
      if (conversationId) scheduleConversationSummaryRefresh(conversationId)
      const runId = payload?.activeRunId
      const messageId = payload?.activeMessageId
      if (conversationId && runId) {
        if (!accepted || isTerminalRun(conversationId, runId)) return
        const current = foreground.value[conversationId]?.runId
        if (current && current !== runId) {
          // 任务与队列的修订不在同一序列，冲突时只信服务端当前前台身份。
          refreshQueueRun(conversationId)
          return
        }
        if (!current) runningTaskRuns.set(conversationId, runId)
      }
      if (!runId && conversationId && conversationId !== activeId.value) {
        void taskStore.refresh(conversationId).catch(() => undefined).finally(() => {
          const active = !!runningTask(conversationId) || !!foreground.value[conversationId] || runningTaskRuns.has(conversationId)
          if (!active && conversationId !== activeId.value) releaseConversationCache(conversationId, true, true)
        })
      }
      if (conversationId && runId && messageId && conversationId === activeId.value) {
        // 复用同一前台请求对象：任务绑定事件可能早于发送 RPC 返回，替换对象会让在途发送失联，草稿与任务关联都不会收口。
        adoptForegroundRun(conversationId, runId, messageId)
      }
      return
    }
    if (ev.type === 'full_access_session_changed') {
      useFullAccessStore().applySessionChanged(ev)
      return
    }
    if (ev.type === 'full_access_changed') {
      useFullAccessStore().applyChanged(ev)
      return
    }
    if (ev.type === 'run_metrics') {
      recordRunMetrics(ev)
      return
    }
    if (ev.type === 'run_file_changed') {
      if (ev.conversationId === activeId.value || foreground.value[ev.conversationId]) {
        useMessageOutputsStore().applyLiveChange(ev)
      }
      return
    }
    if (ev.type === 'work_items_changed') {
      if (ev.conversationId === activeId.value) workItemsChanged.value = ev
      return
    }
    for (const compare of Object.values(comparisons.value)) {
      if (!compare.running || !ev.conversationId) continue
      const slot = compare.slots.find((candidate) => candidate.conversationId === ev.conversationId)
      if (slot) {
        applyCompareSlotEvent(slot, ev, compare.startedAt)
        return
      }
    }
    if (ev.type === 'goal_progress' || ev.type === 'task_notify' || ev.type === 'plan_changed') {
      void forwardToStores(ev)
      return
    }
    if (ev.type === 'interrupt') {
      const request = ev.payload as Partial<ApprovalRequest>
      const normalized: ApprovalRequest = {
        ...request,
        toolCallId: request.toolCallId ?? '',
        runId: request.runId || ev.runId,
        conversationId: request.conversationId || ev.conversationId,
        toolName: request.toolName ?? 'unknown',
        toolIdentity: request.toolIdentity ?? '',
        input: request.input ?? {},
        risk: request.risk ?? 'high',
        rememberScope: request.rememberScope ?? 'conversation',
      }
      if (normalized.toolCallId && !pendingApprovals.value.some((entry) => entry.toolCallId === normalized.toolCallId)) {
        pendingApprovals.value.push(normalized)
        if (normalized.conversationId) void ensureConversationLoaded(normalized.conversationId, false, false).catch(() => undefined)
      }
      return
    }
    const knownSend = foreground.value[ev.conversationId]
    if (!knownSend || (knownSend.messageId !== '' && knownSend.messageId !== ev.messageId)) {
      if (ev.messageId && unclaimedContentTypes.has(ev.type)) bufferUnclaimedQueueEvent(ev)
    }

    const finished = ev.type === 'done' || ev.type === 'error'
    if (finished) {
      recordTerminalRun(ev.conversationId, ev.runId, ev.messageId)
      if (ev.conversationId && ev.messageId) {
        useConversationObservabilityStore().recheck(ev.conversationId)
        useMessageProgressStore().finish(ev)
        noteConversationActivity(ev.conversationId, ev.timestamp)
        settleRunMetrics(ev.conversationId, ev.runId)
      }
    }
    const send = foreground.value[ev.conversationId]
    if (send && !send.messageId && ev.messageId && (finished || ev.type === 'delta' || ev.type === 'thinking' || ev.type === 'usage' || ev.type === 'context_compression_status')) {
      bufferEarlyEvent(send, ev)
      return
    }
    if (ev.type === 'subagent_start' || ev.type === 'subagent_end') {
      const p = ev.payload as any
      if (ev.type === 'subagent_start' && p.childConversationId) {
        hiddenConversationIds.value.add(p.childConversationId)
        conversations.value = conversations.value.filter((entry) => entry.id !== p.childConversationId)
      }
      const terminal = terminalRuns.get(ev.runId)
      if (ev.type === 'subagent_start' && terminal &&
          terminal.conversationId === ev.conversationId && terminal.messageId === ev.messageId) return
      const list = subagents.value[ev.messageId] ?? []
      if (ev.type === 'subagent_start') {
        if (p.childRunId && !list.some((subagent) => subagent.childRunId === p.childRunId)) {
          list.push({
            childRunId: p.childRunId ?? '',
            childConversationId: p.childConversationId ?? '',
            brief: p.brief || '子任务',
            status: 'running',
            progressBatchId: p.progressBatchId || undefined,
            progressCallId: p.progressCallId || undefined,
            batchIndex: subagentBatchIndex(p),
          })
        }
      } else if (p.childRunId) {
        let target = list.find((subagent) => subagent.childRunId === p.childRunId)
        if (!target) {
          // 结束事件可能先于开始事件到达；仍按载荷建立终态条目，避免历史恢复丢项。
          target = {
            childRunId: p.childRunId,
            childConversationId: p.childConversationId ?? '',
            brief: p.brief || '子任务',
            status: subagentEventStatus(p.status || (p.failed === true ? 'failed' : undefined)),
            progressBatchId: p.progressBatchId || undefined,
            progressCallId: p.progressCallId || undefined,
            batchIndex: subagentBatchIndex(p),
          }
          list.push(target)
        }
        target.status = subagentEventStatus(p.status || (p.failed === true ? 'failed' : undefined))
        target.summary = p.summary
        target.failureCode = p.failureCode || undefined
        target.childConversationId ||= p.childConversationId || ''
        target.brief ||= p.brief || '子任务'
        target.progressBatchId ||= p.progressBatchId || undefined
        target.progressCallId ||= p.progressCallId || undefined
        target.batchIndex ??= subagentBatchIndex(p)
      }
      subagents.value[ev.messageId] = orderSubagentsByBatchIndex(list)
      syncSubagentDetail()
      return
    }
    if (ev.conversationId !== activeId.value && send?.messageId !== ev.messageId) return
    const st = streaming.value[ev.messageId]
    switch (ev.type) {
      case 'delta': {
        if (ev.payload?.segmentId) {
          useMessageProgressStore().delta(ev)
          if (!st || ev.seq <= st.lastSeq) return
          st.lastSeq = ev.seq
          // 有序进度已持有正文，legacy streaming buffer 不再重复保存同一段文本。
          break
        }
        if (!st || ev.seq <= st.lastSeq) return
        st.lastSeq = ev.seq
        st.buffer += (ev.payload as any).text ?? ''
        break
      }
      case 'thinking': {
        if (!runMetrics.get(ev.runId)?.terminal) queueThinking(ev.messageId, ev.payload?.text ?? '')
        break
      }
      case 'context_compression_status': {
        if (st?.status === 'streaming' && ev.payload?.status === 'running') startContextCompression(ev.messageId, ev.runId)
        break
      }
      case 'tool_call': {
        const p = ev.payload as any
        const list = toolCalls.value[ev.messageId] ?? []
        const callKey = p.internalCallId ?? p.toolCallId
        const existing = list.find((t) => t.toolCallId === callKey)
        if (existing) {
          // 迟到/重复的 tool_call 不能把已完成或失败的结果重新变成运行中
          if (existing.status === 'done' || existing.status === 'error') break
          existing.status = 'running'
          if (p.input) existing.input = p.input
        } else {
          list.push({
            toolCallId: callKey ?? `${ev.messageId}-${list.length}`,
            name: p.name ?? 'unknown',
            input: p.input,
            status: 'running',
          })
          toolCalls.value[ev.messageId] = list
        }
        break
      }
      case 'tool_result': {
        const p = ev.payload as any
        const list = toolCalls.value[ev.messageId] ?? []
        const callKey = p.internalCallId ?? p.toolCallId
        const runningByName = list.filter((t) => t.name === p.name && t.status === 'running')
        const target =
          list.find((t) => t.toolCallId === callKey) ??
          // 缺少 ID 时只在唯一候选的情况下按名兜底，避免并发同名工具串结果
          (runningByName.length === 1 ? runningByName[0] : undefined)
        if (target) {
          target.status = p.status === 'error' ? 'error' : 'done'
          target.output = p.output
          target.error = p.error
          target.durationMs = p.durationMs
        }
        break
      }
      case 'usage': {
        const list = messages.value[ev.conversationId] ?? []
        const target = list.find((m) => m.id === ev.messageId)
        if (target) (target as any).usage = ev.payload
        break
      }
      case 'done': {
        finishMessage(ev.conversationId, ev.messageId, ev.payload?.status === 'cancelled' ? 'cancelled' : 'done', ev.runId)
        break
      }
      case 'error': {
        const p = ev.payload as any
        finishMessage(ev.conversationId, ev.messageId, 'error', ev.runId, p?.failureCode)
        break
      }
      default:
        break // 未知类型忽略（契约向前兼容）
    }
  }

  function recordRunMetrics(ev: StreamEvent): void {
    const snapshot = ev.payload as RunMetricsSnapshot | undefined
    if (!ev.runId || !ev.conversationId || !ev.messageId || ev.seq <= 0 || !snapshot ||
        typeof snapshot.running !== 'boolean' || typeof snapshot.source !== 'string' ||
        !Number.isFinite(snapshot.startedAtMs) || snapshot.startedAtMs <= 0) return
    if (snapshot.source === 'compare' || snapshot.source === 'subagent') return

    const previous = runMetrics.get(ev.runId)
    if (previous && (previous.conversationId !== ev.conversationId || ev.seq <= previous.seq ||
        (previous.terminal && snapshot.running))) return
    setRunMetric(ev.runId, {
      conversationId: ev.conversationId, seq: ev.seq, terminal: !snapshot.running, snapshot,
    })
    pruneRunMetrics(ev.conversationId)
  }

  function settleRunMetrics(conversationId: string, runId: string): void {
    if (!runId) return
    const previous = runMetrics.get(runId)
    if (previous && (previous.terminal || previous.conversationId !== conversationId)) return
    // 终态事件还在时先停止本地计时，等正式终态快照给出精确耗时。
    setRunMetric(runId, {
      conversationId, seq: previous?.seq ?? 0, terminal: true,
      snapshot: previous?.snapshot ? { ...previous.snapshot, running: false, elapsedMs: undefined } : null,
    })
    pruneRunMetrics(conversationId)
  }

  function getRunMetrics(conversationId: string | null, runId: string | null): RunMetricsSnapshot | null {
    if (!conversationId) return null
    if (runId) {
      const run = runMetrics.get(runId)
      return run?.conversationId === conversationId ? run.snapshot : null
    }
    let latest: RunMetricsSnapshot | null = null
    for (const entry of runMetrics.values()) {
      if (entry.conversationId === conversationId && entry.snapshot &&
          (!latest || entry.snapshot.startedAtMs >= latest.startedAtMs)) latest = entry.snapshot
    }
    return latest
  }

  // 对比槽位事件归位：delta 累积回答、usage 记 token、done/error 收尾计时
  function applyCompareSlotEvent(slot: CompareSlotState, ev: StreamEvent, startedAt: number) {
    if (ev.seq && ev.seq <= slot.lastSeq) return
    if (ev.seq) slot.lastSeq = ev.seq
    switch (ev.type) {
      case 'delta': {
        // 终态后到达的迟到增量不再累积：CompareModels 已返回后端聚合全文，
        // 追加会造成尾部重复（事件经 IPC 异步投递，可能晚于调用响应）
        if (slot.status !== 'pending' && slot.status !== 'streaming') break
        if (slot.status === 'pending') slot.status = 'streaming'
        slot.answer += (ev.payload as any).text ?? ''
        break
      }
      case 'usage': {
        const p = ev.payload as any
        slot.inputTokens = p.inputTokens ?? slot.inputTokens
        slot.outputTokens = p.outputTokens ?? slot.outputTokens
        break
      }
      case 'done': {
        slot.status = ev.payload?.status === 'cancelled' ? 'cancelled' : 'done'
        slot.durationMs = Date.now() - startedAt
        break
      }
      case 'error': {
        slot.status = 'error'
        slot.error = taskFailureDescription((ev.payload as any)?.failureCode || '') ||
          cleanUserFacingError((ev.payload as any)?.message, '该模型调用未能完成，请检查模型配置或网络后重试。')
        slot.durationMs = Date.now() - startedAt
        break
      }
      default:
        break // 未知类型忽略（契约向前兼容）
    }
  }

  function finalizeMessageMemory(conversationId: string, messageId: string, runId?: string, preserveThinking = false): void {
    pendingThinking.delete(messageId)
    if (!preserveThinking) delete thinking.value[messageId]
    delete toolCalls.value[messageId]
    delete modelRetries.value[messageId]
    delete streaming.value[messageId]
    delete reconcileExhausted.value[messageId]
    if (runId) void useMessageOutputsStore().reconcile(conversationId, runId, messageId).catch(() => undefined)
    pruneRunMetrics(conversationId)
  }

  function finishMessage(conversationId: string, messageId: string, status: StreamingState['status'], runId: string, failureCode?: string) {
    // 切回会话和定时回查也能确认终态，不依赖 done/error 一定送达。
    if (!isTerminalRun(conversationId, runId, messageId)) recordTerminalRun(conversationId, runId, messageId)
    clearContextCompression(messageId)
    flushThinking(messageId)
    if (thinking.value[messageId]) scheduleThinkingCleanup(messageId)
    const st = streaming.value[messageId]
    const list = messages.value[conversationId] ?? []
    const target = list.find((m) => m.id === messageId)
    const current = foreground.value[conversationId]
    if (st) {
      st.status = status
      if (target) {
        target.status = status
        if (runId) target.runId = runId
        if (failureCode) target.failureCode = failureCode
        if (st.buffer && !target.parts.some((part) => part.type === 'text')) {
          target.parts.push({ seq: target.parts.length + 1, type: 'text', content: st.buffer })
        }
      }
    }
    // 终态收敛：仍有 running/pending 的工具说明结果事件缺失，标记错误而非永久转圈
    for (const call of toolCalls.value[messageId] ?? []) {
      if (call.status === 'running' || call.status === 'pending') {
        call.status = 'error'
        call.error = '运行已结束，但未收到该工具的结果'
      }
    }
    for (const subagent of subagents.value[messageId] ?? []) {
      if (subagent.status !== 'running') continue
      subagent.status = 'unknown'
      subagent.summary ||= '运行已结束，但未收到该子任务的结果。'
    }
    syncSubagentDetail()
    if (current?.messageId === messageId && current.runId === runId) {
      runReconciler.cancel(conversationId)
      delete foreground.value[conversationId]
    }
    finalizeMessageMemory(conversationId, messageId, runId, true)
    if (activeId.value === conversationId) {
      void reloadMessages(conversationId).catch(() => undefined)
    } else {
      delete subagents.value[messageId]
      if (!isConversationRunning(conversationId)) releaseConversationCache(conversationId, true, true)
    }
  }

  // ---- API 动作 ----
  // 完成提示只属于本机界面：选中会话即视为已读，侧栏、命令面板、通知等入口统一走这里。
  function acknowledgeCompletion(conversationId: string): void {
    const conversation = conversations.value.find((entry) => entry.id === conversationId)
    if (!conversation) return
    const badge = conversationCompletionBadge(conversation, taskStore.lists[conversationId])
    if (!badge || acknowledgedCompletions.value[conversationId] === badge.token) return
    acknowledgedCompletions.value = { ...acknowledgedCompletions.value, [conversationId]: badge.token }
    writeAcknowledgedCompletions(acknowledgedCompletions.value)
  }

  // 完成提示上线前的历史完成没有已读记录，首次启动时一次性静默标记，避免旧会话集体亮勾。
  async function seedCompletionAcknowledgements(): Promise<void> {
    if (isCompletionBaselineSeeded()) return
    try {
      const rows = await ChatService.ListConversationSummaries()
      const next = { ...acknowledgedCompletions.value }
      for (const row of rows) {
        const badge = conversationCompletionBadge(row)
        if (badge) next[row.id] = badge.token
      }
      acknowledgedCompletions.value = next
      if (writeAcknowledgedCompletions(next)) markCompletionBaselineSeeded()
    } catch {
      // 历史完成基线失败不打扰用户，下次启动重试。
    }
  }

  function mergeConversationRow(row: ConversationSummaryDTO): void {
    if (hiddenConversationIds.value.has(row.id)) {
      conversations.value = conversations.value.filter((entry) => entry.id !== row.id)
      return
    }
    const existing = conversations.value.find((current) => current.id === row.id)
    const merged = withConversationActivity(existing ? { ...existing, ...row } : row)
    if (existing) {
      // 修订号只在同一任务内可比：任务标识变化时必须采信服务端最新摘要，否则新任务会被旧任务的大修订号挡住。
      const incomingTaskId = row.latestTaskId ?? ''
      const existingTaskId = existing.latestTaskId ?? ''
      const taskSummary = !incomingTaskId
        ? existing
        : incomingTaskId !== existingTaskId || (row.latestTaskRevision ?? 0) >= (existing.latestTaskRevision ?? 0)
          ? row
          : existing
      merged.latestTaskId = taskSummary.latestTaskId ?? ''
      merged.latestTaskStatus = taskSummary.latestTaskStatus ?? ''
      merged.latestTaskRevision = taskSummary.latestTaskRevision ?? 0
    }
    const index = conversations.value.findIndex((current) => current.id === row.id)
    if (index < 0) conversations.value.unshift(merged)
    else conversations.value[index] = merged
  }

  function upsertConversation(conversation: ConversationSummaryDTO | ConversationDTO): void {
    if ('systemPrompt' in conversation) {
      conversationDetails.value[conversation.id] = conversation as ConversationDTO
      pruneConversationDetails()
    }
    if (hiddenConversationIds.value.has(conversation.id)) {
      conversations.value = conversations.value.filter((entry) => entry.id !== conversation.id)
      return
    }
    const row = withConversationActivity(conversation)
    mergeConversationRow(row)
    pendingConversationGroups.get(conversationGroupKey(row))?.changes.set(row.id, row)
  }

  function withConversationActivity(conversation: ConversationSummaryDTO): ConversationSummaryDTO {
    const recent = recentActivity.get(conversation.id)
    if (recent && conversationTime(recent) > conversationTime(conversation.updatedAt)) {
      return { ...conversation, updatedAt: recent }
    }
    return conversation
  }

  function noteConversationActivity(id: string, timestamp = Date.now()): void {
    const row = conversations.value.find((entry) => entry.id === id)
    if (!row || !Number.isFinite(timestamp) || timestamp <= conversationTime(row.updatedAt)) return
    row.updatedAt = new Date(timestamp).toISOString()
    recentActivity.set(id, row.updatedAt)
  }

  function conversationGroupState(key: string): ConversationGroupState {
    return conversationGroups.value[key] ??= { loaded: false, loading: false, refreshing: false, error: '', hasMore: false, cursor: '' }
  }

  function requestConversationGroup(key: string, cursor = '', silent = false): Promise<void> {
    const state = conversationGroupState(key)
    const pending = pendingConversationGroups.get(key)
    if (pending) {
      if (silent) {
        if (pending.silent) return pending.promise
        if (deferredConversationGroupRefreshes.has(key)) return pending.promise
        deferredConversationGroupRefreshes.add(key)
        return pending.promise.then(() => {
          deferredConversationGroupRefreshes.delete(key)
          return refreshConversationGroup(key, true)
        })
      }
      if (pending.silent) {
        const queued = queuedConversationGroupLoads.get(key)
        if (queued) return queued
        // 后台刷新不占用按钮状态；用户点击分页后立即显示加载，并在刷新完成后串行请求下一页。
        state.loading = true
        const promise = pending.promise.then(() => requestConversationGroup(key, cursor, false))
        queuedConversationGroupLoads.set(key, promise)
        void promise.finally(() => {
          if (queuedConversationGroupLoads.get(key) === promise) queuedConversationGroupLoads.delete(key)
        })
        return promise
      }
      return pending.promise
    }
    const projectID = key.startsWith('project:') ? key.slice('project:'.length) : ''
    const request: ConversationPageRequest = { scope: projectID ? 'project' : 'dialogues', limit: CONVERSATION_PAGE_SIZE }
    if (projectID) request.projectId = projectID
    if (cursor) request.cursor = cursor
    const changes = new Map<string, ConversationSummaryDTO | null>()
    const operation: PendingConversationGroup = { changes, promise: Promise.resolve(), silent }
    if (silent) state.refreshing = true
    else state.loading = true
    if (!silent) state.error = ''
    operation.promise = ChatService.ListConversationPage(request)
      .then((page) => {
        for (const [id, row] of changes) {
          if (row !== null) continue
          conversations.value = conversations.value.filter((entry) => entry.id !== id)
        }
        for (const row of mergeListChanges(page.items, changes)) {
          const remote = page.items.find((item) => item.id === row.id)
          const current: ConversationSummaryDTO = remote && conversationTime(remote.updatedAt) > conversationTime(row.updatedAt)
            ? { ...row, updatedAt: remote.updatedAt }
            : { ...row }
          // 详情等本地更新不携带任务字段；分页回包中的服务端摘要仍须合并，不能被本地变更整行覆盖。
          if (remote && !current.latestTaskId) {
            current.latestTaskId = remote.latestTaskId ?? ''
            current.latestTaskStatus = remote.latestTaskStatus ?? ''
            current.latestTaskRevision = remote.latestTaskRevision ?? 0
          }
          mergeConversationRow(current)
        }
        for (const row of page.items) {
          const recent = recentActivity.get(row.id)
          if (recent && conversationTime(row.updatedAt) >= conversationTime(recent)) recentActivity.delete(row.id)
        }
        state.cursor = page.nextCursor
        state.hasMore = page.hasMore
        state.loaded = true
      })
      .catch((cause: unknown) => {
        if (!silent) state.error = cause instanceof Error ? cause.message : String(cause)
      })
      .finally(() => {
        if (pendingConversationGroups.get(key) !== operation) return
        pendingConversationGroups.delete(key)
        if (silent) state.refreshing = false
        else state.loading = false
      })
    pendingConversationGroups.set(key, operation)
    return operation.promise
  }

  function ensureConversationGroupLoaded(key: string): Promise<void> {
    if (conversationGroupState(key).loaded) return Promise.resolve()
    return requestConversationGroup(key)
  }

  function loadMoreConversationGroup(key: string): Promise<void> {
    const state = conversationGroupState(key)
    const pending = pendingConversationGroups.get(key)
    if (pending && !pending.silent) return pending.promise
    if (!state.loaded) return ensureConversationGroupLoaded(key)
    if (!state.hasMore) return Promise.resolve()
    return requestConversationGroup(key, state.cursor)
  }

  function refreshConversationGroup(key: string, silent = false): Promise<void> {
    return requestConversationGroup(key, '', silent)
  }

  // 任务事件可能很密集；按分组合并刷新，且后台失败不打扰用户。
  function scheduleConversationSummaryRefresh(conversationId: string): void {
    const row = conversations.value.find((entry) => entry.id === conversationId)
    if (!row) return
    const key = conversationGroupKey(row)
    const pending = summaryRefreshTimers.get(key)
    if (pending !== undefined) window.clearTimeout(pending)
    const timer = window.setTimeout(() => {
      summaryRefreshTimers.delete(key)
      void refreshConversationGroup(key, true)
    }, 250)
    summaryRefreshTimers.set(key, timer)
  }

  async function ensureConversationLoaded(id: string, refresh = false, includeInNavigation = true): Promise<ConversationDTO | undefined> {
    if (!id) return undefined
    const cached = conversationDetails.value[id]
    if (cached && !refresh) return cached
    const detail = await ChatService.GetConversation(id)
    if (!detail) return undefined
    conversationDetails.value[id] = detail
    pruneConversationDetails()
    if (includeInNavigation) upsertConversation(detail)
    return detail
  }

  function openSubagentDetail(parentConversationId: string, subagent: SubagentState): void {
    if (!parentConversationId || !subagent.childRunId) return
    subagentDetail.value = { parentConversationId, subagent }
  }

  function closeSubagentDetail(): void {
    subagentDetail.value = null
  }

  async function recheckWorkspace(): Promise<ConversationDTO | undefined> {
    const id = activeId.value
    if (!id) return undefined
    return ensureConversationLoaded(id, true)
  }

  async function selectDefaultConversation() {
    if (activeId.value) return
    try {
      await projectStore.ensureLoaded()
    } catch {
      // 项目无法加载时，导航仅能使用已知打开项目与未分组会话。
    }
    if (activeId.value) return
    await ensureConversationGroupLoaded('dialogues')
    if (activeId.value) return
    let next = visibleConversations.value[0]
    try {
      const recent = await ChatService.ListConversationPage({
        scope: 'recent_visible',
        projectIds: projectStore.openProjects.map((project) => project.id),
        limit: 1,
      })
      if (recent.items[0]) next = recent.items[0]
    } catch {
      // 最近会话查询失败时仍使用已加载的可见会话完成启动。
    }
    if (!next) return
    if (next.projectId && projectStore.openProjects.some((project) => project.id === next.projectId)) {
      projectStore.expanded.add(next.projectId)
    }
    await ensureConversationGroupLoaded(conversationGroupKey(next))
    await selectConversation(next.id, false)
  }

  async function loadConversationOptions(): Promise<ConversationSummaryDTO[]> {
    const rows = await ChatService.ListConversationSummaries()
    conversationOptions.value = rows
    return rows
  }

  async function loadConversations() {
    await seedCompletionAcknowledgements()
    await ensureConversationGroupLoaded('dialogues')
    await selectDefaultConversation()
  }

  async function createConversationIn(projectId: string, modelRef: string, presetId: string) {
    const conv = projectId
      ? await projectStore.createConversation(projectId, modelRef, presetId)
      : await ChatService.CreateConversation(modelRef, presetId)
    if (!conv) return null
    upsertConversation(conv)
    await selectConversation(conv.id)
    return conv
  }

  // 全局新建：当前激活对话属于打开的项目时进入该项目，否则回到独立对话区。
  async function createConversation(modelRef: string, presetId = '') {
    return createConversationIn(activeProjectId.value, modelRef, presetId)
  }

  // 项目内新建：固定进入指定项目，项目内已有空对话时复用。
  async function createProjectConversation(projectId: string, modelRef: string, presetId = '') {
    return createConversationIn(projectId, modelRef, presetId)
  }

  // 独立对话区新建：不跟随当前激活对话所属项目。
  async function createDialogueConversation(modelRef: string, presetId = '') {
    return createConversationIn('', modelRef, presetId)
  }

  function releaseConversationRenderCache(conversationId: string): void {
    if (!conversationId) return
    messageRequests.set(conversationId, (messageRequests.get(conversationId) ?? 0) + 1)
    titleRequests.delete(conversationId)
    for (const message of messages.value[conversationId] ?? []) {
      clearContextCompression(message.id)
      clearThinkingCleanup(message.id)
      pendingThinking.delete(message.id)
      delete modelRetries.value[message.id]
      delete streaming.value[message.id]
      delete thinking.value[message.id]
      delete toolCalls.value[message.id]
      delete subagents.value[message.id]
      delete reconcileExhausted.value[message.id]
    }
    delete messages.value[conversationId]
    delete messagesLoading.value[conversationId]
    delete conversationDetails.value[conversationId]
    if (subagentDetail.value?.parentConversationId === conversationId) subagentDetail.value = null
    useMessageProgressStore().forgetConversation(conversationId)
    useMessageOutputsStore().forgetConversation(conversationId)
    useConversationObservabilityStore().forget(conversationId)
  }

  function releaseConversationCache(conversationId: string, force = false, preserveRunMetrics = false): void {
    if (!conversationId) return
    const active = !!foreground.value[conversationId] ||
      comparisons.value[conversationId]?.running === true ||
      runningTaskRuns.has(conversationId) ||
      !!runningTask(conversationId) ||
      pendingApprovals.value.some(approval => approval.conversationId === conversationId)
    if (active && !force) return

    messageRequests.set(conversationId, (messageRequests.get(conversationId) ?? 0) + 1)
    titleRequests.delete(conversationId)
    for (const message of messages.value[conversationId] ?? []) {
      clearContextCompression(message.id)
      clearThinkingCleanup(message.id)
      pendingThinking.delete(message.id)
      delete modelRetries.value[message.id]
      delete streaming.value[message.id]
      delete thinking.value[message.id]
      delete toolCalls.value[message.id]
      delete subagents.value[message.id]
      delete reconcileExhausted.value[message.id]
    }
    delete messages.value[conversationId]
    delete messagesLoading.value[conversationId]
    delete conversationDetails.value[conversationId]
    delete comparisons.value[conversationId]
    delete foreground.value[conversationId]
    runningTaskRuns.delete(conversationId)
    recentActivity.delete(conversationId)
    if (subagentDetail.value?.parentConversationId === conversationId) subagentDetail.value = null
    if (force) {
      runReconciler.cancel(conversationId)
      delete approvalChoices.value[conversationId]
      clearReasoningEffortChoices(conversationId)
      pendingApprovals.value = pendingApprovals.value.filter(approval => approval.conversationId !== conversationId)
    }
    if (!preserveRunMetrics) {
      for (const [runId, entry] of runMetrics) {
        if (entry.conversationId === conversationId) removeRunMetric(runId)
      }
    }
    useMessageProgressStore().forgetConversation(conversationId)
    useMessageOutputsStore().forgetConversation(conversationId)
    useConversationObservabilityStore().forget(conversationId)
    taskStore.forget(conversationId)
    void import('./plan').then(({ usePlanStore }) => {
      if (activeId.value !== conversationId) usePlanStore().forget(conversationId)
    }).catch(() => undefined)
    void import('./goal').then(({ useGoalStore }) => {
      if (activeId.value !== conversationId) useGoalStore().forgetProgress()
    }).catch(() => undefined)
    void import('./workspace').then(({ useWorkspaceStore }) => {
      if (activeId.value !== conversationId) useWorkspaceStore().releaseHeavyState(conversationId)
    }).catch(() => undefined)
  }

  function resumeConversationRun(conversationId: string): void {
    if (!conversationId || activeId.value !== conversationId) return
    refreshQueueRun(conversationId)
    let request = foreground.value[conversationId]
    if (!request) {
      const task = runningTask(conversationId)
      const runId = task?.activeRunId
      if (!runId) return
      const message = (messages.value[conversationId] ?? []).find((entry) =>
        entry.role === 'assistant' && entry.runId === runId)
      if (message) {
        foreground.value[conversationId] = {
          runId, messageId: message.id, awaitingAuthorization: false,
          stopping: false, earlyEvents: [], earlyEventsBytes: 0, reconcileToken: {},
        }
        request = foreground.value[conversationId]
        runningTaskRuns.delete(conversationId)
      } else {
        runningTaskRuns.set(conversationId, runId)
        void ChatService.IsGenerating(conversationId).then((generating) => {
          if (generating || activeId.value !== conversationId || runningTaskRuns.get(conversationId) !== runId) return
          runningTaskRuns.delete(conversationId)
          void taskStore.refresh(conversationId).catch(() => undefined)
        }).catch(() => undefined)
      }
    }
    if (!request) return
    if (!request.messageId) return
    const status = (messages.value[conversationId] ?? []).find((message) => message.id === request.messageId)?.status
    if (status === 'done' || status === 'error' || status === 'cancelled') {
      finishMessage(conversationId, request.messageId, status, request.runId)
    } else {
      reconcileRun(conversationId, request)
    }
  }

  function beginMessagesLoading(id: string): number {
    const token = ++messagesLoadingSeq
    messagesLoading.value[id] = token
    return token
  }

  function endMessagesLoading(id: string, token: number): void {
    if (messagesLoading.value[id] === token) delete messagesLoading.value[id]
  }

  async function selectConversation(id: string, markCompletionRead = true) {
    if (markCompletionRead) acknowledgeCompletion(id)
    const previousId = activeId.value
    if (previousId && previousId !== id) {
      releaseConversationRenderCache(previousId)
    }
    activeId.value = id
    error.value = ''
    resumeConversationRun(id)
    // 会话详情与历史消息分两步拉取：进入会话即置为加载态，避免首帧把“尚未加载”显示成欢迎空态。
    const loadingToken = messages.value[id] ? 0 : beginMessagesLoading(id)
    try {
      await ensureConversationLoaded(id, true)
      await reloadMessages(id)
    } finally {
      if (loadingToken) endMessagesLoading(id, loadingToken)
      // 即使消息重载瞬时失败，也要恢复已有 foreground/活跃任务的对账，避免界面卡在 running。
      resumeConversationRun(id)
    }
  }

  function setApprovalMode(mode: string): void {
    const id = activeId.value
    if (!id) return
    if (mode === '') delete approvalChoices.value[id]
    else if (mode === 'strict' || mode === 'balanced' || mode === 'auto') approvalChoices.value[id] = mode
  }

  function reasoningEffortFor(conversationId: string | null, modelRef: string): string {
    if (!conversationId || !modelRef) return ''
    return reasoningEffortChoices.value[reasoningEffortChoiceKey(conversationId, modelRef)] ?? ''
  }

  function setReasoningEffort(conversationId: string | null, modelRef: string, effort: string): void {
    if (!conversationId || !modelRef) return
    const key = reasoningEffortChoiceKey(conversationId, modelRef)
    if (effort) reasoningEffortChoices.value[key] = effort
    else delete reasoningEffortChoices.value[key]
  }

  function clearReasoningEffortChoices(conversationId: string): void {
    const prefix = `${conversationId}\u0000`
    for (const key of Object.keys(reasoningEffortChoices.value)) {
      if (key.startsWith(prefix)) delete reasoningEffortChoices.value[key]
    }
  }

  // 能力预设切换由服务层校验可选性与执行状态，成功后同步当前会话缓存。
  async function setConversationPreset(presetId: string): Promise<void> {
    const id = activeId.value
    if (!id) throw new Error('请先打开一个对话')
    await ChatService.SetConversationPreset(id, presetId)
    const conversation = conversations.value.find((entry) => entry.id === id)
    if (conversation) upsertConversation({ ...conversation, presetId })
    const detail = conversationDetails.value[id]
    if (detail) conversationDetails.value[id] = { ...detail, presetId }
  }

  // 只为包含 task/task_batch 的有序消息回查子任务，避免历史会话产生无意义的逐 Run 全量轨迹请求。
  async function restoreSubagentsForMessages(
    conversationId: string,
    candidates: Array<{ messageId: string; runId: string }>,
    request: number,
  ): Promise<void> {
    const runIds = [...new Set(candidates.map((candidate) => candidate.runId).filter(Boolean))]
    if (!runIds.length) return
    try {
      const summaries = await RunResultService.GetRunSubagents(conversationId, runIds)
      if (messageRequests.get(conversationId) !== request) return
      const byParentRun = new Map<string, SubagentState[]>()
      for (const summary of summaries) {
        if (!summary.childRunId) continue
        const list = byParentRun.get(summary.parentRunId) ?? []
        list.push(subagentStateFromSummary(summary))
        byParentRun.set(summary.parentRunId, list)
      }
      for (const { messageId, runId } of candidates) {
        const message = (messages.value[conversationId] ?? []).find((entry) => entry.id === messageId)
        if (!message || message.runId !== runId) continue
        const restored = (byParentRun.get(runId) ?? []).map((subagent) => {
          if (message.status === 'streaming' || subagent.status !== 'running') return subagent
          return { ...subagent, status: 'unknown' as const, summary: subagent.summary || '运行已结束，但未收到该子任务的结果。' }
        })
        const live = subagents.value[messageId] ?? []
        if (!restored.length && !live.length) continue
        for (const subagent of restored) {
          if (subagent.childConversationId) hiddenConversationIds.value.add(subagent.childConversationId)
        }
        subagents.value[messageId] = mergeSubagentStates(restored, live)
      }
      syncSubagentDetail()
    } catch {
      // 摘要查询失败不改变已有正文与实时子任务；下次重进会话再尝试。
    }
  }

  // 旧消息没有有序批次时，任务概览可按当前 Run 补一次轻量查询，状态仍只写回 Store。
  async function ensureSubagentsForRun(conversationId: string, runId: string): Promise<void> {
    if (!conversationId || !runId) return
    const message = (messages.value[conversationId] ?? []).find((entry) => entry.role === 'assistant' && entry.runId === runId)
    if (!message || subagents.value[message.id]?.length) return
    await restoreSubagentsForMessages(conversationId, [{ messageId: message.id, runId }], messageRequests.get(conversationId) ?? 0)
  }

  async function reloadMessages(id = activeId.value) {
    if (!id) return
    const request = (messageRequests.get(id) ?? 0) + 1
    messageRequests.set(id, request)
    // 没有缓存消息时按首次加载处理：ListMessages 返回前由加载态占位，返回后再交给空态判断。
    const loadingToken = messages.value[id] ? 0 : beginMessagesLoading(id)
    try {
      const data = await ChatService.ListMessages(id)
      if (messageRequests.get(id) === request) {
        const subagentCandidates: Array<{ messageId: string; runId: string }> = []
        for (const message of data) {
          if (message.progress && message.runId) {
            if (message.progress.parts.some((part) => part.calls.some((call) => call.tool === 'task' || call.tool === 'task_batch'))) {
              subagentCandidates.push({ messageId: message.id, runId: message.runId })
            }
            if (message.status === 'streaming') useMessageProgressStore().setPinned(message.id, true)
            useMessageProgressStore().ingest(
              { conversationId: id, runId: message.runId, messageId: message.id },
              message.progress, message.status !== 'streaming',
            )
            // 有序详情由 messageProgress 单独持有；消息表不再重复引用同一份大 DTO。
            message.progress = undefined
          }
        }
        const previousMessages = messages.value[id] ?? []
        messages.value[id] = data
        if (subagentCandidates.length) void restoreSubagentsForMessages(id, subagentCandidates, request)
        const loadedById = new Map(data.map((message) => [message.id, message]))
        for (const messageId of new Set([...previousMessages.map((message) => message.id), ...data.map((message) => message.id)])) {
          if (loadedById.get(messageId)?.status === 'streaming') continue
          clearThinkingCleanup(messageId)
          delete thinking.value[messageId]
        }
        for (const message of data) {
          const restored = modelRetryEntriesFromParts(message.parts)
          if (restored.length || modelRetries.value[message.id]?.length) {
            modelRetries.value[message.id] = mergeModelRetryEntries(modelRetries.value[message.id] ?? [], restored)
          }
        }
        await refreshConversationTitle(id).catch(() => undefined)
      }
    } finally {
      if (loadingToken) endMessagesLoading(id, loadingToken)
    }
  }

  async function refreshConversationTitle(id: string, summarySaved = false) {
    const row = conversations.value.find(c => c.id === id)
    if (!row || (!summarySaved && dialogueDisplayTitle(row.title) !== '新对话')) return
    const request = Symbol()
    titleRequests.set(id, request)
    try {
      const title = await ChatService.GetConversationTitle(id)
      const current = conversations.value.find(c => c.id === id)
      if (!current || titleRequests.get(id) !== request || current.title !== row.title || title === current.title) return
      upsertConversation({ ...current, title })
      const detail = conversationDetails.value[id]
      if (detail) conversationDetails.value[id] = { ...detail, title }
    } finally {
      if (titleRequests.get(id) === request) titleRequests.delete(id)
    }
  }

  async function renameConversation(id: string, title: string) {
    await ChatService.RenameConversation(id, title)
    const conv = conversations.value.find((c) => c.id === id)
    if (conv) {
      upsertConversation({ ...conv, title })
      noteConversationActivity(id)
    }
    const detail = conversationDetails.value[id]
    if (detail) conversationDetails.value[id] = { ...detail, title }
  }

  async function togglePin(id: string, pinned: boolean) {
    await ChatService.SetConversationPinned(id, pinned)
    const conv = conversations.value.find((c) => c.id === id)
    if (conv) upsertConversation({ ...conv, pinned })
    const detail = conversationDetails.value[id]
    if (detail) conversationDetails.value[id] = { ...detail, pinned }
  }

  async function deleteConversation(id: string) {
    await ChatService.DeleteConversation(id)
    releaseConversationCache(id, true)
    const removed = conversations.value.find((entry) => entry.id === id)
    if (removed) pendingConversationGroups.get(conversationGroupKey(removed))?.changes.set(id, null)
    conversations.value = conversations.value.filter((c) => c.id !== id)
    if (activeId.value === id) {
      activeId.value = null
      error.value = ''
      await selectDefaultConversation()
    }
  }

  // 斜杠命令：/skill-name 剩余文本 → 注入技能全文（普通发送与对比共用展开）
  async function expandSlashCommand(raw: string): Promise<string> {
    const text = raw.trim()
    if (!text.startsWith('/')) return text
    const name = text.slice(1).split(/\s+/)[0]
    const rest = text.slice(name.length + 1).trim()
    try {
      const skill = await SkillService.GetSkill(name)
      if (skill?.content) {
        return `请严格遵循以下技能指令完成任务：\n\n${skill.content}\n\n用户请求：${rest}`
      }
    } catch {
      // 技能不存在：按原文发送
    }
    return text
  }

  async function send(content: string, modelRef: string, presetID = '', reasoningEffort = '', approvalMode = '', attachmentIds: string[] = []) {
    const conversationId = activeId.value
    if (!conversationId || (!content.trim() && !attachmentIds.length) || busy.value) return null
    try {
      return await startForeground(conversationId, async (request) => {
        const text = await expandSlashCommand(content)
        if (request.stopping) return null
        const result = attachmentIds.length
          ? await ChatService.SendWithAttachments({ conversationId, content: text, modelRef, presetId: presetID, reasoningEffort, approvalMode, attachmentIds })
          : approvalMode
            ? await ChatService.SendMessageWithApproval(conversationId, text, modelRef, presetID, reasoningEffort, approvalMode)
            : await ChatService.SendMessage(conversationId, text, modelRef, presetID, reasoningEffort)
        if (!result) throw new Error('发送失败，未获取到运行信息')
        return result
      })
    } catch (cause: unknown) {
      if (String(cause).includes('未结束的计划')) {
        const { usePlanStore } = await import('./plan')
        await usePlanStore().refresh(conversationId).catch(() => undefined)
      }
      reportError(conversationId, cause, '消息发送失败，请检查网络或模型配置后重试。')
      return null
    }
  }

  async function submitChatInput(input: ChatInputSubmitInput): Promise<ChatInputSubmitResultDTO | null> {
    const conversationId = input.conversationId
    if (!conversationId) return null
    const content = await expandSlashCommand(input.content)
    const queue = useChatQueueStore()
    const result = await queue.submit({ ...input, content })
    if (!result?.ok) return result
    noteConversationActivity(conversationId)
    // 回执的 Run 是这条输入的执行记录，不一定仍是前台。只接管已通过修订检查的快照。
    if (result.snapshot) {
      adoptQueueSnapshot(conversationId, result.snapshot.revision)
    } else if (result.disposition === 'started' && result.runId && result.assistantMessageId &&
        !foreground.value[conversationId] && (result.revision ?? 0) >= queue.revisionFor(conversationId)) {
      adoptForegroundRun(conversationId, result.runId, result.assistantMessageId)
    }
    return result
  }

  async function prepareFullAccess(input: FullAccessInput) {
    const content = await expandSlashCommand(input.content)
    return ChatService.PrepareFullAccess({ ...input, content })
  }

  async function confirmFullAccess(conversationId: string, preparationId: string): Promise<SendResult | null> {
    if (activeId.value !== conversationId || busy.value) return null
    return startForeground(conversationId, () => ChatService.ConfirmFullAccess(preparationId), true)
  }

  async function sendWithFullAccessSession(input: FullAccessSessionInput): Promise<SendResult | null> {
    const conversationId = input.conversationId
    if (activeId.value !== conversationId || busy.value) return null
    return startForeground(conversationId, async (request) => {
      const content = await expandSlashCommand(input.content)
      if (activeId.value !== conversationId || request.stopping) return null
      const result = await ChatService.SendWithFullAccessSession({ ...input, content })
      if (!result) throw new Error('发送失败，未获取到运行信息')
      return result
    })
  }

  async function continueTask(
    target: TaskResumeTarget,
    input: Pick<TaskContinueRequest, 'requestId' | 'content' | 'modelRef' | 'presetId' | 'reasoningEffort' | 'approvalMode' | 'attachmentIds' | 'action'>,
  ): Promise<TaskContinueResult | null> {
    const conversationId = target.conversationId
    if (activeId.value !== conversationId || busy.value) return null
    return startForeground(conversationId, async (request) => {
      const content = await expandSlashCommand(input.content)
      if (activeId.value !== conversationId || request.stopping) return null
      const { action, ...rest } = input
      const session = useFullAccessStore().sessionFor(conversationId)
      const result = session
        ? await ChatService.SendWithFullAccessSession({
            conversationId, sessionId: session.id, requestId: input.requestId, content,
            modelRef: input.modelRef, presetId: input.presetId, reasoningEffort: input.reasoningEffort,
            attachmentIds: input.attachmentIds,
            ...(target.kind === 'legacy'
              ? { legacyRunId: target.runId, expectedRevision: 0 }
              : { taskId: target.taskId, expectedRevision: target.revision }),
            ...(action ? { action } : {}),
          }).then((sent) => sent ? { ...sent, existing: false } : null)
        : target.kind === 'legacy'
          ? await ChatService.ContinueLegacyTask({ ...rest, conversationId, runId: target.runId, content, expectedRevision: 0 })
          : await ChatService.ContinueTask({
              ...rest, action: action || 'continue', conversationId, taskId: target.taskId, expectedRevision: target.revision, content,
            })
      if (!result?.runId) throw new Error('未收到续作记录，请先检查运行详情。')
      return result
    })
  }

  async function startForeground<T extends SendResult>(
    conversationId: string,
    start: (request: ForegroundSend) => Promise<T | null>,
    awaitingAuthorization = false,
  ): Promise<T | null> {
    foreground.value[conversationId] = { runId: '', messageId: '', awaitingAuthorization, stopping: false, earlyEvents: [], earlyEventsBytes: 0, reconcileToken: {} }
    const request = foreground.value[conversationId]
    error.value = ''
    try {
      const result = await start(request)
      if (!result) return null
      if (foreground.value[conversationId] !== request) return null
      if (awaitingAuthorization && !result.runId) throw new Error('授权未完成，请重试')
      noteConversationActivity(conversationId)
      request.runId = result.runId
      request.messageId = result.assistantMessageId
      terminalRuns.delete(result.runId)
      request.awaitingAuthorization = false
      // 任务绑定事件可能已先建立本轮流式状态，不能重置已累积的正文与序号。
      if (!streaming.value[result.assistantMessageId]) {
        streaming.value[result.assistantMessageId] = {
          buffer: '',
          status: 'streaming',
          lastSeq: 0,
        }
      }
      for (const event of request.earlyEvents) {
        if (event.messageId === result.assistantMessageId) onStreamEvent(event)
      }
      request.earlyEvents = []
      request.earlyEventsBytes = 0
      void reloadMessages(conversationId).catch(() => undefined)
      if (foreground.value[conversationId] === request) {
        reconcileRun(conversationId, request)
        if (request.stopping) {
          await ChatService.CancelRun(result.runId).catch((cause: unknown) => {
            request.stopping = false
            reportError(conversationId, cause, '停止请求未能完成，请重试。')
          })
        }
      }
      return result
    } finally {
      if (!request.runId && foreground.value[conversationId] === request) {
        for (const event of request.earlyEvents) clearContextCompression(event.messageId)
        delete foreground.value[conversationId]
      }
    }
  }

  function isRunReconcileActive(request: RunReconcileRequest): boolean {
    const current = foreground.value[request.conversationId]
    return current?.reconcileToken === request.token &&
      current.runId === request.runId && current.messageId === request.messageId
  }

  async function reconcileRunOnce(request: RunReconcileRequest): Promise<boolean> {
    if (!isRunReconcileActive(request)) return true
    try {
      if (!(await ChatService.IsGenerating(request.conversationId))) {
        const status = await ChatService.GetRunMessageStatus(request.conversationId, request.runId)
        if (!isRunReconcileActive(request)) return true
        if (status === 'done' || status === 'error' || status === 'cancelled') {
          noteConversationActivity(request.conversationId)
          settleRunMetrics(request.conversationId, request.runId)
          finishMessage(request.conversationId, request.messageId, status, request.runId)
          return true
        }
      }
    } catch {
      // 后台对账失败不写全局错误横幅，由控制器按有限退避继续。
    }
    return false
  }

  function reconcileRun(conversationId: string, request: ForegroundSend): void {
    if (!request.runId || !request.messageId) return
    delete reconcileExhausted.value[request.messageId]
    runReconciler.start({
      conversationId,
      runId: request.runId,
      messageId: request.messageId,
      token: request.reconcileToken,
    })
  }

  function retryRunReconcile(conversationId = activeId.value): void {
    if (!conversationId) return
    const request = foreground.value[conversationId]
    if (request) reconcileRun(conversationId, request)
  }

  function syncRunReconcilerVisibility(): void {
    runReconciler.setVisible(typeof document === 'undefined' || document.visibilityState !== 'hidden')
  }

  async function cancelActiveRun() {
    const conversationId = activeId.value
    const request = conversationId ? foreground.value[conversationId] : undefined
    const runId = request?.runId || activeTask.value?.activeRunId
    if (!conversationId || request?.awaitingAuthorization || request?.stopping) return
    if (!runId) {
      // 队列项已取得前台预留但尚未物化 Run 时，通过 StopChatQueueCurrent 取消预留并暂停队列。
      const snap = useChatQueueStore().snapshotFor(conversationId)
      const stopped = await ChatService.StopChatQueueCurrent({
        conversationId, expectedQueueRevision: snap?.revision ?? 0, expectedActiveRunId: '',
      }).catch(() => null)
      if (stopped?.snapshot) useChatQueueStore().applySnapshot(stopped.snapshot)
      return
    }
    if (request) request.stopping = true
    try {
      await ChatService.CancelRun(runId)
    } catch (cause: unknown) {
      if (request) request.stopping = false
      reportError(conversationId, cause, '停止请求未能完成，请重试。')
    }
  }

  function reportError(conversationId: string, cause: unknown, fallback = '操作未能完成，请稍后重试。') {
    if (activeId.value === conversationId) error.value = cleanUserFacingError(cause, fallback)
  }

  // 先建立影子会话的事件映射，再启动实际模型调用。
  async function sendCompare(content: string, modelRefs: string[], presetId: string) {
    const convId = activeId.value
    if (!convId || !content.trim() || busy.value) return
    if (modelRefs.length < 1 || modelRefs.length > 4) {
      error.value = '多模型对比需要选择 1-4 个模型'
      return
    }

    error.value = ''
    comparisons.value[convId] = {
      groupId: '',
      running: true,
      stopping: false,
      startedAt: 0,
      slots: modelRefs.map((modelRef) => ({
        modelRef,
        modelName: modelLabel(modelRef),
        conversationId: '',
        assistantMessageId: '',
        runId: '',
        status: 'pending',
        answer: '',
        error: '',
        durationMs: 0,
        inputTokens: 0,
        outputTokens: 0,
        lastSeq: 0,
      })),
    }
    const state = comparisons.value[convId]

    try {
      const text = await expandSlashCommand(content)
      if (state.stopping) {
        for (const slot of state.slots) slot.status = 'cancelled'
        return
      }
      const prepared = await CompareService.StartComparison(convId, text, modelRefs, presetId)
      if (!prepared) throw new Error('创建模型对比失败')
      noteConversationActivity(convId)
      state.groupId = prepared.groupId
      state.slots = prepared.slots.map((slot) => ({
        ...slot,
        status: 'pending',
        lastSeq: 0,
      }))
      void reloadMessages(convId).catch(() => undefined)
      if (state.stopping) {
        await CompareService.CancelComparison(state.groupId)
        for (const slot of state.slots) slot.status = 'cancelled'
        return
      }
      state.startedAt = Date.now()
      const finalSlots = await CompareService.RunComparison(state.groupId)
      state.slots = finalSlots.map((slot) => ({
        ...slot,
        status: slot.status === 'done' || slot.status === 'cancelled' ? slot.status : 'error',
        error: slot.status === 'done' || slot.status === 'cancelled' ? '' : cleanUserFacingError(slot.error, '该模型调用未能完成，请检查模型配置或网络后重试。'),
        lastSeq: 0,
      }))
    } catch (cause: unknown) {
      if (state.groupId) {
        void CompareService.CancelComparison(state.groupId).catch(() => undefined)
      }
      for (const slot of state.slots) {
        if (slot.status === 'pending' || slot.status === 'streaming') {
          slot.status = 'error'
          slot.error = '该模型调用未能完成，请检查模型配置后重试。'
        }
      }
      reportError(convId, cause, '多模型对比未能完成，请检查模型配置后重试。')
    } finally {
      state.running = false
      state.stopping = false
    }
  }

  // 接力：选中回答落入主会话（assistant 消息 + 主会话切换为该模型，M5 D6）
  async function adoptCompare(slot: CompareSlotState) {
    const convId = activeId.value
    const state = convId ? comparisons.value[convId] : undefined
    if (!convId || !state || state.running || !state.slots.includes(slot) || slot.status !== 'done') return false
    try {
      await CompareService.AdoptComparison(convId, slot.conversationId)
      if (comparisons.value[convId] === state) delete comparisons.value[convId]
      await reloadMessages(convId)
      // 刷新主会话绑定模型，Composer 经 activeModelRef 同步选择
      await ensureConversationLoaded(convId, true)
      return true
    } catch (cause: unknown) {
      reportError(convId, cause, '选用该回答失败，请重试。')
      return false
    }
  }

  async function cancelCompare() {
    const convId = activeId.value
    const state = selectedCompare.value
    if (!convId || !state?.running || state.stopping) return
    state.stopping = true
    if (!state.groupId) return
    try {
      await CompareService.CancelComparison(state.groupId)
    } catch (cause: unknown) {
      state.stopping = false
      reportError(convId, cause, '停止对比未能完成，请重试。')
    }
  }

  // ---- 审批 ----
  function deferApproval(toolCallId: string): void {
    deferredApprovalId.value = toolCallId
  }

  function showDeferredApproval(): void {
    deferredApprovalId.value = ''
  }

  function showRunApproval(conversationId: string, runId: string, toolCallId?: string): boolean {
    const approval = pendingApprovals.value.find((item) =>
      item.conversationId === conversationId && item.runId === runId && (!toolCallId || item.toolCallId === toolCallId),
    )
    if (!approval) return false
    selectedApproval.value = approval
    showDeferredApproval()
    return true
  }

  async function resolveApproval(toolCallId: string, allow: boolean, remember: boolean) {
    try {
      await ChatService.ResolveApproval(toolCallId, allow, remember)
    } catch (error: unknown) {
      if (!String(error).includes('not found or expired')) throw error
    }
    pendingApprovals.value = pendingApprovals.value.filter((approval) => approval.toolCallId !== toolCallId)
  }

  // ---- 事件订阅生命周期 ----
  let unsub: (() => void) | null = null
  function startListening() {
    if (unsub) return
    // Wails v3 回调收到的是 WailsEvent 包装 {name, data, sender}，StreamEvent 在 ev.data
    // （@wailsio/runtime events.js dispatchWailsEvent；官方示例同样取 e.data）
    unsub = Events.On('chat:event', (ev: any) => onStreamEvent((ev?.data ?? ev) as StreamEvent))
    if (typeof document !== 'undefined') document.addEventListener('visibilitychange', syncRunReconcilerVisibility)
    syncRunReconcilerVisibility()
  }
  function stopListening() {
    unsub?.()
    unsub = null
    if (typeof document !== 'undefined') document.removeEventListener('visibilitychange', syncRunReconcilerVisibility)
    runReconciler.cancelAll()
    for (const key of [...unclaimedQueueEvents.keys()]) removeUnclaimedQueueBucket(key)
  }
  onScopeDispose(() => {
    stopListening()
    for (const key of [...unclaimedQueueEvents.keys()]) removeUnclaimedQueueBucket(key)
  })

  registerMemoryDiagnostics('conversation', () => {
    let messageCount = 0
    let messageBytes = 0
    for (const rows of Object.values(messages.value)) {
      messageCount += rows.length
      for (const message of rows) {
        messageBytes += 128 + estimateValueBytes(message.parts)
        if (message.progress) messageBytes += estimateValueBytes(message.progress.parts)
      }
    }
    return {
      activeId: activeId.value,
      conversations: Object.keys(messages.value).length,
      messages: messageCount,
      messageBytes,
      details: Object.keys(conversationDetails.value).length,
      reasoningEffortChoices: Object.keys(reasoningEffortChoices.value).length,
      toolCalls: Object.values(toolCalls.value).reduce((total, rows) => total + rows.length, 0),
      thinking: Object.values(thinking.value).reduce((total, state) => total + state.buffer.length, 0),
      subagents: Object.values(subagents.value).reduce((total, rows) => total + rows.length, 0),
      streaming: Object.keys(streaming.value).length,
      foreground: Object.keys(foreground.value).length,
      runMetrics: runMetrics.size,
      runMetricsBytes: runMetricsTotalBytes,
      terminalMessages: terminalRuns.size,
      notifications: notifications.value.length,
      notificationBytes: notificationsBytes,
      earlyEvents: Object.values(foreground.value).reduce((total, request) => total + request.earlyEvents.length, 0),
      earlyEventsBytes: Object.values(foreground.value).reduce((total, request) => total + request.earlyEventsBytes, 0),
      unclaimedEvents: unclaimedQueueEvents.size,
      unclaimedEventsBytes: unclaimedQueueBytes,
      contextTimers: contextCompressionTimers.size,
      thinkingTimers: thinkingCleanupTimers.size,
      summaryTimers: summaryRefreshTimers.size,
      reconcilers: runReconciler.activeCount,
    }
  })

  return {
    conversations, visibleConversations, activeConversation, activeId, messages, messagesLoading, modelRetries, streaming, contextCompressing, thinking, toolCalls, subagents, subagentDetail, sending, stopping, error, pendingApprovals, notifications,
    conversationGroups, conversationOptions, conversationDetails, acknowledgedCompletions,
    busy, foreground, foregroundRunId, fullAccessConfirming, workItemsChanged, isConversationRunning, isProjectRunning,
    getRunMetrics,
    compareSlots, comparing,
    activeApprovalMode, setApprovalMode, reasoningEffortFor, setReasoningEffort, setConversationPreset, prepareFullAccess, confirmFullAccess, sendWithFullAccessSession,
    continueTask,
    deferredApprovalId, currentApproval, deferApproval, showDeferredApproval, showRunApproval,
    loadConversations, loadConversationOptions, recheckWorkspace, createConversation, createProjectConversation, createDialogueConversation, upsertConversation, selectConversation, acknowledgeCompletion,
    ensureConversationLoaded, ensureConversationGroupLoaded, loadMoreConversationGroup, refreshConversationGroup,
    openSubagentDetail, closeSubagentDetail, ensureSubagentsForRun,
    renameConversation, togglePin, deleteConversation,
    send, submitChatInput, cancelActiveRun, resolveApproval, reloadMessages,
    reconcileExhausted, retryRunReconcile,
    getUnclaimedQueueEventStats: () => ({ buckets: unclaimedQueueEvents.size, bytes: unclaimedQueueBytes }),
    sendCompare, adoptCompare, cancelCompare,
    startListening, stopListening,
  }
})
