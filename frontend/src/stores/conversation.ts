/* 会话 Store：会话列表 / 消息树 / 流式状态 / 工具调用 / 思考流 / 审批队列 / 多模型对比。
 * 核心是 onStreamEvent —— StreamEvent 协议的唯一前端入口（工程契约 §6.1）；
 * 对比影子会话事件按槽位 assistantMessageId 归位（M5 设计文档 D6）。 */
import { defineStore } from 'pinia'
import { computed, ref } from 'vue'
import { ChatService, CompareService, Events, SkillService, type MessageDTO, type StreamEvent } from '@/api'
import { useConfigStore } from './config'

export interface StreamingState {
  buffer: string
  status: 'streaming' | 'done' | 'error' | 'cancelled'
  lastSeq: number
  error?: string
}

export interface ApprovalRequest {
  toolCallId: string
  toolName: string
  input: any
  risk: string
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
  status: 'running' | 'done'
  summary?: string
}

/** 对比槽位：一条提示词 fan-out 到影子会话后的单模型结果（M5 D6）。
 * status 生命周期：pending（调用在途）→ streaming（收到 delta）→ done / error。 */
export interface CompareSlotState {
  modelRef: string
  modelName: string
  conversationId: string
  assistantMessageId: string
  runId: string
  status: 'pending' | 'streaming' | 'done' | 'error'
  answer: string
  error: string
  durationMs: number
  inputTokens: number
  outputTokens: number
}

export const useConversationStore = defineStore('conversation', () => {
  const conversations = ref<any[]>([])
  const activeId = ref<string | null>(null)
  const messages = ref<Record<string, MessageDTO[]>>({})
  const streaming = ref<Record<string, StreamingState>>({})
  const toolCalls = ref<Record<string, ToolCallState[]>>({})
  const thinking = ref<Record<string, ThinkingState>>({})
  const subagents = ref<Record<string, SubagentState[]>>({})
  const pendingApprovals = ref<ApprovalRequest[]>([])
  const notifications = ref<{ id: number; title: string; body: string }[]>([])
  const sending = ref(false)
  const error = ref('')

  // ---- 多模型对比（M5 D6）：影子会话事件按槽位 assistantMessageId 归位 ----
  const compareSlots = ref<CompareSlotState[]>([])
  const comparing = computed(() =>
    compareSlots.value.some((s) => s.status === 'pending' || s.status === 'streaming'),
  )
  let compareStartedAt = 0
  let compareCall: ReturnType<typeof CompareService.CompareModels> | null = null

  // rAF 批量 flush：token delta 不逐 token 触发响应式
  const dirty = new Set<string>()
  let rafId = 0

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
      notifications.value.push({ id: Date.now() + Math.random(), title: n.title, body: n.body })
    }
  }

  // 思考流：raw 累积 + rAF flush
  const thinkRaw = new Map<string, string>()
  let thinkRafId = 0

  function scheduleThinkingFlush(messageId: string) {
    const th = thinking.value[messageId]
    thinkRaw.set(messageId, (thinkRaw.get(messageId) ?? '') + th.buffer)
    th.buffer = ''
    if (thinkRafId) return
    thinkRafId = requestAnimationFrame(() => {
      thinkRafId = 0
      for (const [id, raw] of thinkRaw) {
        const t = thinking.value[id]
        if (t) t.buffer += raw
      }
      thinkRaw.clear()
    })
  }

  function scheduleFlush(messageId: string) {
    dirty.add(messageId)
    if (rafId) return
    rafId = requestAnimationFrame(() => {
      rafId = 0
      for (const id of dirty) {
        const st = streaming.value[id]
        if (!st) continue
        const list = messages.value[activeId.value!] ?? []
        const target = list.find((m) => m.id === id)
        if (target) {
          const last = target.parts[target.parts.length - 1]
          if (last && last.type === 'text') {
            last.content = st.buffer
          } else {
            target.parts.push({ seq: target.parts.length + 1, type: 'text', content: st.buffer })
          }
        }
      }
      dirty.clear()
    })
  }

  // ---- 事件入口：StreamEvent 协议 ----
  function onStreamEvent(ev: StreamEvent) {
    // 对比分流：影子会话（conversationId ≠ 主会话）事件按槽位 assistantMessageId 归位，
    // 必须在主会话 activeId 过滤之前，否则影子事件会被直接丢弃（M5 D6）
    const slot = ev.messageId
      ? compareSlots.value.find((s) => s.assistantMessageId === ev.messageId)
      : undefined
    if (slot) {
      applyCompareSlotEvent(slot, ev)
      return
    }
    if (ev.conversationId !== activeId.value) return
    const st = streaming.value[ev.messageId]
    switch (ev.type) {
      case 'delta': {
        if (!st || ev.seq <= st.lastSeq) return
        st.lastSeq = ev.seq
        st.buffer += (ev.payload as any).text ?? ''
        scheduleFlush(ev.messageId)
        break
      }
      case 'thinking': {
        let th = thinking.value[ev.messageId]
        if (!th) {
          th = { buffer: '' }
          thinking.value[ev.messageId] = th
        }
        th.buffer += (ev.payload as any).text ?? ''
        scheduleThinkingFlush(ev.messageId)
        break
      }
      case 'tool_call': {
        const p = ev.payload as any
        const list = toolCalls.value[ev.messageId] ?? []
        const existing = list.find((t) => t.toolCallId === p.toolCallId)
        if (existing) {
          // 迟到/重复的 tool_call 不能把已完成或失败的结果重新变成运行中
          if (existing.status === 'done' || existing.status === 'error') break
          existing.status = 'running'
          if (p.input) existing.input = p.input
        } else {
          list.push({
            toolCallId: p.toolCallId ?? `${ev.messageId}-${list.length}`,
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
        const runningByName = list.filter((t) => t.name === p.name && t.status === 'running')
        const target =
          list.find((t) => t.toolCallId === p.toolCallId) ??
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
        const list = messages.value[activeId.value!] ?? []
        const target = list.find((m) => m.id === ev.messageId)
        if (target) (target as any).usage = ev.payload
        break
      }
      case 'interrupt': {
        const req = ev.payload as ApprovalRequest
        if (!pendingApprovals.value.some((a) => a.toolCallId === req.toolCallId)) {
          pendingApprovals.value.push(req)
        }
        break
      }
      case 'subagent_start': {
        const p = ev.payload as any
        const list = subagents.value[ev.messageId] ?? []
        list.push({
          childRunId: p.childRunId ?? '',
          childConversationId: p.childConversationId ?? '',
          brief: p.brief ?? '',
          status: 'running',
        })
        subagents.value[ev.messageId] = list
        break
      }
      case 'subagent_end': {
        const p = ev.payload as any
        const list = subagents.value[ev.messageId] ?? []
        const target = list.find((s) => s.childRunId === p.childRunId)
        if (target) {
          target.status = 'done'
          target.summary = p.summary
        }
        break
      }
      case 'goal_progress':
      case 'task_notify': {
        // 转发给对应 store（延迟 import 避免循环依赖）
        void forwardToStores(ev)
        break
      }
      case 'done': {
        finishMessage(ev.messageId, (ev.payload as any).status === 'cancelled' ? 'cancelled' : 'done')
        break
      }
      case 'error': {
        const p = ev.payload as any
        finishMessage(ev.messageId, 'error', p?.message)
        break
      }
      default:
        break // 未知类型忽略（契约向前兼容）
    }
  }

  // 对比槽位事件归位：delta 累积回答、usage 记 token、done/error 收尾计时
  function applyCompareSlotEvent(slot: CompareSlotState, ev: StreamEvent) {
    switch (ev.type) {
      case 'delta': {
        // 终态后到达的迟到增量不再累积：CompareModels 已返回后端聚合全文，
        // 追加会造成尾部重复（事件经 IPC 异步投递，可能晚于调用响应）
        if (slot.status === 'done' || slot.status === 'error') break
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
        if (slot.status !== 'error') {
          slot.status = 'done'
          if (!slot.durationMs && compareStartedAt) {
            slot.durationMs = Math.max(0, Date.now() - compareStartedAt)
          }
        }
        break
      }
      case 'error': {
        slot.status = 'error'
        slot.error = (ev.payload as any)?.message ?? '生成失败'
        break
      }
      default:
        break // 未知类型忽略（契约向前兼容）
    }
  }

  function finishMessage(messageId: string, status: StreamingState['status'], errMsg?: string) {
    const st = streaming.value[messageId]
    if (st) {
      st.status = status
      st.error = errMsg
      const list = messages.value[activeId.value!] ?? []
      const target = list.find((m) => m.id === messageId)
      if (target) {
        target.status = status === 'done' ? 'done' : status
      }
      delete streaming.value[messageId]
      delete thinking.value[messageId]
    }
    // 终态收敛：仍有 running/pending 的工具说明结果事件缺失，标记错误而非永久转圈
    for (const call of toolCalls.value[messageId] ?? []) {
      if (call.status === 'running' || call.status === 'pending') {
        call.status = 'error'
        call.error = '运行已结束，但未收到该工具的结果'
      }
    }
    // 终态事件可能早于 SendMessage 返回到达（模型快速失败时的竞态）：无流式状态时
    // 也必须收尾，否则 sending 卡死、后续发送被静默丢弃；内容以后端落库为准。
    // 工具卡片展示态保留：收尾只刷新内容，清理只发生在切换会话（reloadMessages 默认行为）
    void reloadMessages({ clearToolState: false })
    if (Object.keys(streaming.value).length === 0) sending.value = false
  }

  // ---- API 动作 ----
  async function loadConversations() {
    conversations.value = await ChatService.ListConversations()
    if (!activeId.value && conversations.value.length > 0) {
      await selectConversation(conversations.value[0].id)
    }
  }

  async function createConversation(modelRef: string, presetId = '') {
    const conv = await ChatService.CreateConversation(modelRef, presetId)
    if (!conv) return null
    conversations.value.unshift(conv)
    await selectConversation(conv.id)
    return conv
  }

  async function selectConversation(id: string) {
    activeId.value = id
    compareSlots.value = []
    await reloadMessages()
  }

  async function reloadMessages(opts: { clearToolState?: boolean } = {}) {
    if (!activeId.value) return
    messages.value[activeId.value] = await ChatService.ListMessages(activeId.value)
    // 工具调用不落库为结构化数据，仅切换会话时清理展示态（收尾刷新要保留）
    if (opts.clearToolState !== false) {
      toolCalls.value = {}
      thinking.value = {}
    }
  }

  async function renameConversation(id: string, title: string) {
    await ChatService.RenameConversation(id, title)
    const conv = conversations.value.find((c) => c.id === id)
    if (conv) conv.title = title
  }

  async function togglePin(id: string, pinned: boolean) {
    await ChatService.SetConversationPinned(id, pinned)
    await loadConversations()
  }

  async function deleteConversation(id: string) {
    await ChatService.DeleteConversation(id)
    conversations.value = conversations.value.filter((c) => c.id !== id)
    if (activeId.value === id) {
      activeId.value = conversations.value[0]?.id ?? null
      await reloadMessages()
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

  async function send(content: string, modelRef: string, presetID = '', reasoningEffort = '') {
    if (!activeId.value || !content.trim() || sending.value) return

    const text = await expandSlashCommand(content)

    sending.value = true
    error.value = ''
    try {
      const result = await ChatService.SendMessage(activeId.value, text, modelRef, presetID, reasoningEffort)
      if (!result) {
        sending.value = false
        error.value = '发送失败：未获取到消息 ID'
        return
      }
      // 用户消息先落 UI（保留上一回合的工具卡片展示态）
      await reloadMessages({ clearToolState: false })
      streaming.value[result.assistantMessageId] = {
        buffer: '',
        status: 'streaming',
        lastSeq: 0,
      }
    } catch (e: any) {
      sending.value = false
      error.value = e?.message ?? String(e)
    }
  }

  async function cancel(runId: string) {
    await ChatService.CancelRun(runId)
  }

  // ---- 多模型对比（M5 D6）----
  // 一条提示词 fan-out 到 1-4 个影子会话并行执行；后端阻塞至全部结束后返回槽位汇总，
  // 执行期间的流式事件按 assistantMessageId 归位（applyCompareSlotEvent）
  async function sendCompare(content: string, modelRefs: string[]) {
    const convId = activeId.value
    if (!convId || !content.trim() || sending.value) return
    if (modelRefs.length < 1 || modelRefs.length > 4) {
      error.value = '对比模式需要选择 1-4 个模型'
      return
    }

    sending.value = true
    error.value = ''
    compareStartedAt = Date.now()
    compareSlots.value = modelRefs.map((modelRef) => ({
      modelRef,
      modelName: modelLabel(modelRef),
      conversationId: '',
      assistantMessageId: '',
      runId: '',
      status: 'pending' as const,
      answer: '',
      error: '',
      durationMs: 0,
      inputTokens: 0,
      outputTokens: 0,
    }))

    try {
      const call = CompareService.CompareModels(convId, await expandSlashCommand(content), modelRefs)
      compareCall = call
      const slots = await call
      compareSlots.value = slots.map((s) => ({
        modelRef: s.modelRef,
        modelName: s.modelName || modelLabel(s.modelRef),
        conversationId: s.conversationId,
        assistantMessageId: s.assistantMessageId,
        runId: s.runId,
        status: s.status === 'error' ? ('error' as const) : ('done' as const),
        answer: s.answer,
        error: s.error,
        durationMs: s.durationMs,
        inputTokens: s.inputTokens,
        outputTokens: s.outputTokens,
      }))
      // 主会话的 user 消息已由 CompareModels 落库，拉取刷新消息流
      await reloadMessages()
    } catch (e: any) {
      if (e?.name === 'CancelError') {
        compareSlots.value = []
      } else {
        error.value = e?.message ?? String(e)
        compareSlots.value = compareSlots.value.map((s) =>
          s.status === 'pending' ? { ...s, status: 'error' as const, error: '对比调用失败' } : s,
        )
      }
    } finally {
      compareCall = null
      sending.value = false
    }
  }

  // 接力：选中回答落入主会话（assistant 消息 + 主会话切换为该模型，M5 D6）
  async function adoptCompare(slot: CompareSlotState) {
    const convId = activeId.value
    if (!convId || !slot.conversationId) return
    try {
      await CompareService.AdoptComparison(convId, slot.conversationId)
      compareSlots.value = []
      await reloadMessages()
      // 刷新主会话绑定模型，Composer 经 activeModelRef 同步选择
      await loadConversations()
    } catch (e: any) {
      error.value = e?.message ?? String(e)
    }
  }

  // 取消对比：取消在途调用（尽力而为）；后端若仍在执行，迟到事件因无槽位被丢弃
  function cancelCompare() {
    compareCall?.cancel()
    compareSlots.value = []
    sending.value = false
  }

  // ---- 审批 ----
  async function resolveApproval(toolCallId: string, allow: boolean, remember: boolean) {
    await ChatService.ResolveApproval(toolCallId, allow, remember)
    pendingApprovals.value = pendingApprovals.value.filter((a) => a.toolCallId !== toolCallId)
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
    conversations, activeId, messages, streaming, thinking, toolCalls, subagents, sending, error, pendingApprovals, notifications,
    compareSlots, comparing,
    loadConversations, createConversation, selectConversation,
    renameConversation, togglePin, deleteConversation,
    send, cancel, resolveApproval, reloadMessages,
    sendCompare, adoptCompare, cancelCompare,
    startListening, stopListening,
  }
})
