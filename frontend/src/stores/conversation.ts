/* 会话 Store：会话列表 / 消息树 / 流式状态 / 工具调用 / 思考流 / 审批队列 / 多模型对比。
 * 核心是 onStreamEvent —— StreamEvent 协议的唯一前端入口（工程契约 §6.1）；
 * 对比影子会话在开始运行前登记，按已知 conversationId 路由。 */
import { defineStore } from 'pinia'
import { computed, ref, shallowReactive, shallowRef } from 'vue'
import {
  ChatService, CompareService, Events, SkillService,
  type ConversationDTO, type ConversationSummaryDTO, type ConversationPageRequest, type FullAccessInput, type FullAccessSessionInput, type MessageDTO, type SendResult, type StreamEvent,
  type TaskContinueRequest, type TaskContinueResult,
} from '@/api'
import { useConfigStore } from './config'
import { useConversationObservabilityStore } from './conversationObservability'
import { useConversationTasksStore, conversationTaskActive, type TaskResumeTarget } from './conversationTasks'
import { CONVERSATION_PAGE_SIZE, conversationGroupKey, conversationTime, mergeListChanges, orderedVisibleConversations } from './conversationNavigation'
import { dialogueDisplayTitle } from '../composables/dialogueLabels'
import { cleanUserFacingError, taskFailureDescription } from '../composables/taskPresentation'
import { mergeModelRetryEntries, modelRetryEntriesFromParts, parseModelRetryPayload, type ModelRetryEntry } from '../composables/modelRetry'
import { useFullAccessStore } from './fullAccess'
import { useGitContextStore } from './gitContext'
import { useMessageOutputsStore } from './messageOutputs'
import { useMessageProgressStore } from './messageProgress'
import { useProjectStore } from './project'
import type { RunMetricsSnapshot } from './runMetrics'

export interface ConversationGroupState {
  loaded: boolean
  loading: boolean
  error: string
  hasMore: boolean
  cursor: string
}

interface PendingConversationGroup {
  changes: Map<string, ConversationSummaryDTO | null>
  promise: Promise<void>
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
  status: 'running' | 'done' | 'failed'
  summary?: string
  failureCode?: string
  progressBatchId?: string
  progressCallId?: string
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
}

interface RunMetricsEntry {
  conversationId: string
  seq: number
  terminal: boolean
  snapshot: RunMetricsSnapshot | null
}

// 摘要请求在后端最长等待 60 秒，前端多留一点余量后清理临时提示。
const contextCompressionTimeoutMs = 65_000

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
  const approvalChoices = ref<Record<string, string>>({})
  const activeApprovalMode = computed(() => activeId.value ? approvalChoices.value[activeId.value] ?? '' : '')
  const hiddenConversationIds = ref(new Set<string>())
  const visibleConversations = computed(() => orderedVisibleConversations(
    conversations.value.filter((entry) => !hiddenConversationIds.value.has(entry.id)),
    new Set(projectStore.openProjects.map((project) => project.id)),
  ))
  const conversationGroups = ref<Record<string, ConversationGroupState>>({})
  const pendingConversationGroups = new Map<string, PendingConversationGroup>()
  const summaryRefreshTimers = new Map<string, number>()
  const recentActivity = new Map<string, string>()
  const messages = ref<Record<string, MessageDTO[]>>({})
  // 历史消息首次加载中的会话 → 加载令牌：界面据此显示加载态，避免把“尚未加载”误显示成欢迎空态。
  const messagesLoading = ref<Record<string, number>>({})
  let messagesLoadingSeq = 0
  let conversationSelectionSeq = 0
  const modelRetries = ref<Record<string, ModelRetryEntry[]>>({})
  const streaming = ref<Record<string, StreamingState>>({})
  const contextCompressing = ref<Record<string, boolean>>({})
  const contextCompressionTimers = new Map<string, number>()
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
  const runningTaskConversations = ref(new Set<string>())
  const runMetrics = shallowReactive(new Map<string, RunMetricsEntry>())
  const workItemsChanged = shallowRef<StreamEvent | null>(null)
  const activeTask = computed(() => {
    const id = activeId.value
    if (!id) return undefined
    return (taskStore.lists[id] ?? []).find(conversationTaskActive)
  })
  const foregroundRunId = computed(() => activeId.value ? foreground.value[activeId.value]?.runId || activeTask.value?.activeRunId || null : null)

  const comparisons = ref<Record<string, CompareState>>({})
  const selectedCompare = computed(() => activeId.value ? comparisons.value[activeId.value] : undefined)
  const compareSlots = computed(() => selectedCompare.value?.slots ?? [])
  const comparing = computed(() => selectedCompare.value?.running ?? false)
  const fullAccessConfirming = computed(() => !!(activeId.value && foreground.value[activeId.value]?.awaitingAuthorization))
  const busy = computed(() => comparing.value || !!(activeId.value && foreground.value[activeId.value]) || !!activeTask.value)
  const runningConversationIds = computed(() => {
    const ids = new Set(runningTaskConversations.value)
    for (const [id, request] of Object.entries(foreground.value)) {
      if (!request.awaitingAuthorization) ids.add(id)
    }
    for (const [id, state] of Object.entries(comparisons.value)) {
      if (state.running) ids.add(id)
    }
    for (const [id, tasks] of Object.entries(taskStore.lists)) {
      if (tasks.some(conversationTaskActive)) ids.add(id)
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
      notifications.value.push({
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

  function startContextCompression(messageId: string, runId: string): void {
    if (!messageId || !runId || runMetrics.get(runId)?.terminal || contextCompressing.value[messageId]) return
    contextCompressing.value[messageId] = true
    contextCompressionTimers.set(messageId, window.setTimeout(() => {
      clearContextCompression(messageId)
    }, contextCompressionTimeoutMs))
  }

  // ---- 事件入口：StreamEvent 协议 ----
  function onStreamEvent(ev: StreamEvent) {
    useGitContextStore().applyChanged(ev)
    if (ev.type === 'conversation_title_changed') {
      void ensureConversationLoaded(ev.conversationId, false, false)
        .then(() => refreshConversationTitle(ev.conversationId, true))
        .catch(() => undefined)
      return
    }
    if (ev.type === 'model_retry') {
      const entry = parseModelRetryPayload(ev.payload)
      if (entry && ev.messageId) {
        modelRetries.value[ev.messageId] = mergeModelRetryEntries(modelRetries.value[ev.messageId] ?? [], [entry])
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
      taskStore.applyChanged(ev)
      const conversationId = ev.conversationId
      if (conversationId) scheduleConversationSummaryRefresh(conversationId)
      const runId = payload?.activeRunId
      const messageId = payload?.activeMessageId
      if (conversationId && runId) runningTaskConversations.value.add(conversationId)
      if (conversationId && runId && messageId && conversationId === activeId.value) {
        let request = foreground.value[conversationId]
        if (!request || request.runId !== runId) {
          request = { runId: '', messageId: '', awaitingAuthorization: false, stopping: false, earlyEvents: [] }
          foreground.value[conversationId] = request
        }
        const adopted = request.runId !== runId || request.messageId !== messageId
        request.runId = runId
        request.messageId = messageId
        request.awaitingAuthorization = false
        if (!streaming.value[messageId]) {
          streaming.value[messageId] = { buffer: '', status: 'streaming', lastSeq: 0 }
        }
        if (adopted) reconcileRun(conversationId, request)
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
      useMessageOutputsStore().applyLiveChange(ev)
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
    const finished = ev.type === 'done' || ev.type === 'error'
    if (finished) {
      pendingApprovals.value = pendingApprovals.value.filter((entry) => entry.runId !== ev.runId)
      if (ev.conversationId) runningTaskConversations.value.delete(ev.conversationId)
      if (ev.conversationId && ev.messageId) {
        useConversationObservabilityStore().recheck(ev.conversationId)
        useMessageProgressStore().finish(ev)
        noteConversationActivity(ev.conversationId, ev.timestamp)
        settleRunMetrics(ev.conversationId, ev.runId)
      }
    }
    const send = foreground.value[ev.conversationId]
    if (send && !send.messageId && ev.messageId && (finished || ev.type === 'delta' || ev.type === 'thinking' || ev.type === 'usage' || ev.type === 'context_compression_status')) {
      send.earlyEvents.push(ev)
      return
    }
    if (ev.type === 'subagent_start' || ev.type === 'subagent_end') {
      const p = ev.payload as any
      const list = subagents.value[ev.messageId] ?? []
      if (ev.type === 'subagent_start') {
        if (p.childConversationId) {
          hiddenConversationIds.value.add(p.childConversationId)
          conversations.value = conversations.value.filter((entry) => entry.id !== p.childConversationId)
        }
        if (p.childRunId && !list.some((subagent) => subagent.childRunId === p.childRunId)) {
          list.push({
            childRunId: p.childRunId ?? '',
            childConversationId: p.childConversationId ?? '',
            brief: p.brief ?? '',
            status: 'running',
            progressBatchId: p.progressBatchId || undefined,
            progressCallId: p.progressCallId || undefined,
          })
        }
      } else {
        const target = list.find((subagent) => subagent.childRunId === p.childRunId)
        if (target) {
          target.status = p.status === 'failed' || p.status === 'cancelled' || p.status === 'error' || p.failed === true ? 'failed' : 'done'
          target.summary = p.summary
          target.failureCode = p.failureCode || undefined
        }
      }
      subagents.value[ev.messageId] = list
      return
    }
    if (ev.conversationId !== activeId.value && send?.messageId !== ev.messageId) return
    const st = streaming.value[ev.messageId]
    switch (ev.type) {
      case 'delta': {
        if (ev.payload?.segmentId) useMessageProgressStore().delta(ev)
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
        finishMessage(ev.conversationId, ev.messageId, ev.payload?.status === 'cancelled' ? 'cancelled' : 'done')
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
    runMetrics.set(ev.runId, {
      conversationId: ev.conversationId, seq: ev.seq, terminal: !snapshot.running, snapshot,
    })
  }

  function settleRunMetrics(conversationId: string, runId: string): void {
    if (!runId) return
    const previous = runMetrics.get(runId)
    if (previous && (previous.terminal || previous.conversationId !== conversationId)) return
    // 终态事件还在时先停止本地计时，等正式终态快照给出精确耗时。
    runMetrics.set(runId, {
      conversationId, seq: previous?.seq ?? 0, terminal: true,
      snapshot: previous?.snapshot ? { ...previous.snapshot, running: false, elapsedMs: undefined } : null,
    })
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

  function finishMessage(conversationId: string, messageId: string, status: StreamingState['status'], runId?: string, failureCode?: string) {
    clearContextCompression(messageId)
    flushThinking(messageId)
    const st = streaming.value[messageId]
    if (st) {
      st.status = status
      const list = messages.value[conversationId] ?? []
      const target = list.find((m) => m.id === messageId)
      if (target) {
        target.status = status
        if (runId) target.runId = runId
        if (failureCode) target.failureCode = failureCode
        if (st.buffer && !target.parts.some((part) => part.type === 'text')) {
          target.parts.push({ seq: target.parts.length + 1, type: 'text', content: st.buffer })
        }
      }
      delete streaming.value[messageId]
    }
    // 终态收敛：仍有 running/pending 的工具说明结果事件缺失，标记错误而非永久转圈
    for (const call of toolCalls.value[messageId] ?? []) {
      if (call.status === 'running' || call.status === 'pending') {
        call.status = 'error'
        call.error = '运行已结束，但未收到该工具的结果'
      }
    }
    if (foreground.value[conversationId]?.messageId === messageId) {
      delete foreground.value[conversationId]
    }
    void reloadMessages(conversationId).catch(() => undefined)
  }

  // ---- API 动作 ----
  function mergeConversationRow(row: ConversationSummaryDTO): void {
    if (hiddenConversationIds.value.has(row.id)) {
      conversations.value = conversations.value.filter((entry) => entry.id !== row.id)
      return
    }
    const existing = conversations.value.find((current) => current.id === row.id)
    const merged = withConversationActivity(existing ? { ...existing, ...row } : row)
    if (existing) {
      const taskSummary = (row.latestTaskRevision ?? 0) >= (existing.latestTaskRevision ?? 0) ? row : existing
      merged.latestTaskId = taskSummary.latestTaskId ?? ''
      merged.latestTaskStatus = taskSummary.latestTaskStatus ?? ''
      merged.latestTaskRevision = taskSummary.latestTaskRevision ?? 0
    }
    const index = conversations.value.findIndex((current) => current.id === row.id)
    if (index < 0) conversations.value.unshift(merged)
    else conversations.value[index] = merged
  }

  function upsertConversation(conversation: ConversationSummaryDTO | ConversationDTO): void {
    if ('systemPrompt' in conversation) conversationDetails.value[conversation.id] = conversation as ConversationDTO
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
    return conversationGroups.value[key] ??= { loaded: false, loading: false, error: '', hasMore: false, cursor: '' }
  }

  function requestConversationGroup(key: string, cursor = '', silent = false): Promise<void> {
    const pending = pendingConversationGroups.get(key)
    if (pending) return pending.promise
    const state = conversationGroupState(key)
    const projectID = key.startsWith('project:') ? key.slice('project:'.length) : ''
    const request: ConversationPageRequest = { scope: projectID ? 'project' : 'dialogues', limit: CONVERSATION_PAGE_SIZE }
    if (projectID) request.projectId = projectID
    if (cursor) request.cursor = cursor
    const changes = new Map<string, ConversationSummaryDTO | null>()
    const operation: PendingConversationGroup = { changes, promise: Promise.resolve() }
    state.loading = true
    if (!silent) state.error = ''
    operation.promise = ChatService.ListConversationPage(request)
      .then((page) => {
        for (const [id, row] of changes) {
          if (row !== null) continue
          conversations.value = conversations.value.filter((entry) => entry.id !== id)
        }
        for (const row of mergeListChanges(page.items, changes)) {
          const remote = page.items.find((item) => item.id === row.id)
          const current = remote && conversationTime(remote.updatedAt) > conversationTime(row.updatedAt)
            ? { ...row, updatedAt: remote.updatedAt }
            : row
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
        state.loading = false
      })
    pendingConversationGroups.set(key, operation)
    return operation.promise
  }

  function ensureConversationGroupLoaded(key: string): Promise<void> {
    if (conversationGroupState(key).loaded) return Promise.resolve()
    return requestConversationGroup(key)
  }

  function loadMoreConversationGroup(key: string): Promise<void> {
    const pending = pendingConversationGroups.get(key)
    if (pending) return pending.promise
    const state = conversationGroupState(key)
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
    await selectConversation(next.id)
  }

  async function loadConversationOptions(): Promise<ConversationSummaryDTO[]> {
    const rows = await ChatService.ListConversationSummaries()
    conversationOptions.value = rows
    return rows
  }

  async function loadConversations() {
    await ensureConversationGroupLoaded('dialogues')
    await selectDefaultConversation()
  }

  async function createConversation(modelRef: string, presetId = '') {
    const conv = await ChatService.CreateConversation(modelRef, presetId)
    if (!conv) return null
    upsertConversation(conv)
    await selectConversation(conv.id)
    return conv
  }

  function beginMessagesLoading(id: string): number {
    const token = ++messagesLoadingSeq
    messagesLoading.value[id] = token
    return token
  }

  function endMessagesLoading(id: string, token: number): void {
    if (messagesLoading.value[id] === token) delete messagesLoading.value[id]
  }

  async function selectConversation(id: string) {
    const previousId = activeId.value
    if (previousId && previousId !== id) delete messagesLoading.value[previousId]
    const selection = ++conversationSelectionSeq
    activeId.value = id
    error.value = ''
    // 会话详情与历史消息分两步拉取：进入会话即置为加载态，避免首帧把“尚未加载”显示成欢迎空态。
    const loadingToken = messages.value[id] ? 0 : beginMessagesLoading(id)
    try {
      await ensureConversationLoaded(id, true)
      if (selection !== conversationSelectionSeq || activeId.value !== id) return
      await reloadMessages(id)
    } finally {
      if (loadingToken) endMessagesLoading(id, loadingToken)
    }
  }

  function setApprovalMode(mode: string): void {
    const id = activeId.value
    if (!id) return
    if (mode === '') delete approvalChoices.value[id]
    else if (mode === 'strict' || mode === 'balanced' || mode === 'auto') approvalChoices.value[id] = mode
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

  async function reloadMessages(id = activeId.value) {
    if (!id) return
    const request = (messageRequests.get(id) ?? 0) + 1
    messageRequests.set(id, request)
    // 没有缓存消息时按首次加载处理：ListMessages 返回前由加载态占位，返回后再交给空态判断。
    const loadingToken = messages.value[id] ? 0 : beginMessagesLoading(id)
    try {
      const data = await ChatService.ListMessages(id)
      if (messageRequests.get(id) === request) {
        for (const message of data) {
          if (message.progress && message.runId) {
            useMessageProgressStore().ingest(
              { conversationId: id, runId: message.runId, messageId: message.id },
              message.progress, message.status !== 'streaming',
            )
          }
          if (message.status !== 'streaming' && thinking.value[message.id] && message.parts.some((part) => part.type === 'thinking' && part.content)) {
            delete thinking.value[message.id]
          }
        }
        messages.value[id] = data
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
    useConversationObservabilityStore().forget(id)
    useMessageOutputsStore().forgetConversation(id)
    useMessageProgressStore().forgetConversation(id)
    for (const message of messages.value[id] ?? []) {
      clearContextCompression(message.id)
      delete modelRetries.value[message.id]
    }
    delete approvalChoices.value[id]
    for (const [runId, entry] of runMetrics) {
      if (entry.conversationId === id) runMetrics.delete(runId)
    }
    const removed = conversations.value.find((entry) => entry.id === id)
    if (removed) pendingConversationGroups.get(conversationGroupKey(removed))?.changes.set(id, null)
    delete conversationDetails.value[id]
    recentActivity.delete(id)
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
    input: Pick<TaskContinueRequest, 'requestId' | 'content' | 'modelRef' | 'presetId' | 'reasoningEffort' | 'approvalMode' | 'action'>,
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
    foreground.value[conversationId] = { runId: '', messageId: '', awaitingAuthorization, stopping: false, earlyEvents: [] }
    const request = foreground.value[conversationId]
    error.value = ''
    try {
      const result = await start(request)
      if (!result) return null
      if (awaitingAuthorization && !result.runId) throw new Error('授权未完成，请重试')
      noteConversationActivity(conversationId)
      request.runId = result.runId
      request.messageId = result.assistantMessageId
      request.awaitingAuthorization = false
      streaming.value[result.assistantMessageId] = {
        buffer: '',
        status: 'streaming',
        lastSeq: 0,
      }
      for (const event of request.earlyEvents) {
        if (event.messageId === result.assistantMessageId) onStreamEvent(event)
      }
      request.earlyEvents = []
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

  function reconcileRun(conversationId: string, request: ForegroundSend) {
    // 事件丢失时用已落库的终态恢复停止按钮和输入区。
    window.setTimeout(async () => {
      if (foreground.value[conversationId] !== request) return
      try {
        if (!(await ChatService.IsGenerating(conversationId))) {
          const list = await ChatService.ListMessages(conversationId)
          const status = list.find((entry) => entry.id === request.messageId)?.status
          if (foreground.value[conversationId] !== request) return
          if (status === 'done' || status === 'error' || status === 'cancelled') {
            noteConversationActivity(conversationId)
            settleRunMetrics(conversationId, request.runId)
            finishMessage(conversationId, request.messageId, status)
            return
          }
        }
      } catch {
        // 应用 IPC 短暂不可用时，等待下一次对账。
      }
      if (foreground.value[conversationId] === request) reconcileRun(conversationId, request)
    }, 2000)
  }

  async function cancelActiveRun() {
    const conversationId = activeId.value
    const request = conversationId ? foreground.value[conversationId] : undefined
    const runId = request?.runId || activeTask.value?.activeRunId
    if (!conversationId || !runId || request?.awaitingAuthorization || request?.stopping) return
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
  }
  function stopListening() {
    unsub?.()
    unsub = null
  }

  return {
    conversations, visibleConversations, activeConversation, activeId, messages, messagesLoading, modelRetries, streaming, contextCompressing, thinking, toolCalls, subagents, subagentDetail, sending, stopping, error, pendingApprovals, notifications,
    conversationGroups, conversationOptions, conversationDetails,
    busy, foregroundRunId, fullAccessConfirming, workItemsChanged, isConversationRunning, isProjectRunning,
    getRunMetrics,
    compareSlots, comparing,
    activeApprovalMode, setApprovalMode, setConversationPreset, prepareFullAccess, confirmFullAccess, sendWithFullAccessSession,
    continueTask,
    deferredApprovalId, currentApproval, deferApproval, showDeferredApproval, showRunApproval,
    loadConversations, loadConversationOptions, recheckWorkspace, createConversation, upsertConversation, selectConversation,
    ensureConversationLoaded, ensureConversationGroupLoaded, loadMoreConversationGroup, refreshConversationGroup,
    openSubagentDetail, closeSubagentDetail,
    renameConversation, togglePin, deleteConversation,
    send, cancelActiveRun, resolveApproval, reloadMessages,
    sendCompare, adoptCompare, cancelCompare,
    startListening, stopListening,
  }
})
