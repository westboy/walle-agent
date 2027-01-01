<template>
  <section v-if="steps.length || archiveEntry || forceVisible" class="execution-timeline" aria-label="执行过程" @keydown.esc="collapseOnEscape">
    <button
      ref="summaryButton"
      type="button"
      class="execution-summary"
      :aria-expanded="expanded"
      :aria-controls="detailsId"
      @click="expanded = !expanded"
    >
      <span class="disclosure-slot">
        <Icon :name="expanded ? 'chevron-down' : 'chevron-right'" class="disclosure-icon" />
      </span>
      <span class="summary-title">{{ summaryTitle }}</span>
      <span class="summary-status" :class="summaryState">
        <LoadingRing v-if="summaryState === 'running'" />
        <Icon v-else :name="summaryStatusIcon" class="summary-status-icon" />
      </span>
      <span v-if="elapsedTime" class="summary-time">{{ elapsedTime }}</span>
      <span v-if="summaryCounts" class="summary-count">{{ summaryCounts }}</span>
      <span v-if="failedCount" :class="summaryState === 'error' ? 'summary-failure' : 'summary-note'">{{ summaryState === 'error' ? `${failedCount} 项失败` : `过程中 ${failedCount} 项未成功` }}</span>
    </button>

    <div v-if="expanded" :id="detailsId" class="execution-details">
      <ol class="step-list">
        <li v-for="(step, index) in steps" :key="step.key" class="execution-step">
          <button
            type="button"
            class="step-toggle"
            :aria-expanded="openSteps.has(step.key)"
            :aria-controls="`${detailsId}-step-${index}`"
            @click="toggleStep(step.key)"
          >
            <Icon :name="step.icon" class="step-icon" />
            <span class="step-text">
              <span class="step-title">{{ step.title }}</span>
              <span v-if="step.path" class="step-path" :title="step.path">{{ step.path }}</span>
            </span>
            <span v-if="step.status" class="step-state" :class="step.status">{{ statusLabel(step.status) }}</span>
            <Icon :name="openSteps.has(step.key) ? 'chevron-down' : 'chevron-right'" class="disclosure-icon" />
          </button>
          <div v-if="openSteps.has(step.key)" :id="`${detailsId}-step-${index}`" class="step-detail">
            <template v-if="step.key === 'thinking'">
              <p v-if="running && liveThinkingTruncated" class="thinking-note">流式显示最新片段，执行结束后可查看完整记录。</p>
              <div class="thinking-body" :class="{ 'has-bottom-fade': showThinkingFade }">
                <pre ref="thinkingViewport" class="step-code thinking-code" tabindex="0" aria-label="思考记录" @scroll="onThinkingScroll">{{ shownThinking }}</pre>
              </div>
            </template>
            <template v-else-if="step.tool">
              <DiffBody v-if="fileDiffFor(step.tool)" :file="fileDiffFor(step.tool)!" :conversation-id="conversationId ?? ''" :run-id="runId" />
              <p v-else-if="isSuccessfulFileWrite(step.tool)" class="step-empty">未能读取文件差异。</p>
              <pre v-else class="step-code">{{ toolDetail(step.tool) }}</pre>
            </template>
            <template v-else-if="step.subagent">
              <p v-if="step.detail" class="step-detail-text">{{ step.detail }}</p>
              <p v-else class="step-empty">暂无详细记录</p>
              <n-button size="tiny" secondary @click="viewSubagent(step.subagent)">查看执行详情</n-button>
            </template>
            <pre v-else-if="step.detail" class="step-code">{{ step.detail }}</pre>
            <p v-else class="step-empty">暂无详细记录</p>
          </div>
        </li>
      </ol>
      <p v-if="!steps.length" class="step-empty">{{ historyLoading ? '正在读取执行记录…' : '暂无可查看的执行步骤' }}</p>
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref, useId, useTemplateRef, watch, type ComputedRef } from 'vue'
import { RunResultService, type RunEventDTO } from '@/api'
import { messageAtBottom } from '@/composables/messageScroll'
import { executionDuration } from '@/composables/observabilityFormat'
import { normalizeThinkingText } from '@/composables/thinkingText'
import type { ReviewFile } from '@/composables/reviewDiff'
import { toolDisplayName, toolIconName, toolInputTarget } from '@/composables/toolPresentation'
import { cleanSubagentDisplaySummary, mergeSubagentStates } from '@/composables/taskOverview'
import { orderSubagentsByBatchIndex, subagentBatchIndex } from '@/composables/subagentOrder'
import { useConversationStore, type SubagentState, type ToolCallState } from '@/stores/conversation'
import DiffBody from './DiffBody.vue'
import Icon from './Icon.vue'
import LoadingRing from './LoadingRing.vue'

const props = defineProps<{
  conversationId?: string | null
  runId?: string
  running?: boolean
  messageStatus?: string
  elapsedMs?: number
  thinkingText?: string
  allowHistory?: boolean
  showArchiveEntry?: boolean
  defaultExpanded?: boolean
  pollWhileRunning?: boolean
  forceVisible?: boolean
  toolList: ToolCallState[]
  subagents: SubagentState[]
}>()
const emit = defineEmits<{
  (e: 'visibility-change', visible: boolean): void
}>()

type StepState = ToolCallState['status'] | 'unknown' | 'incomplete'
type Step = {
  key: string
  title: string
  icon: string
  status?: StepState
  detail?: string
  tool?: ToolCallState
  subagent?: SubagentState
  path?: string
}

const detailsId = useId()
const summaryButton = ref<HTMLButtonElement>()
const expanded = ref(props.defaultExpanded ?? false)
const store = useConversationStore()
const openSteps = ref(new Set<string>())
const historicalTools = ref<ToolCallState[]>([])
const historicalSubagents = ref<SubagentState[]>([])
const historyLoading = ref(false)
const archiveEntry = computed(() => props.allowHistory !== false && props.showArchiveEntry &&
  !props.running && !!props.conversationId && !!props.runId,
)
const tools = computed(() => props.toolList.length ? props.toolList : historicalTools.value)
const subagents = computed(() => mergeSubagentStates(historicalSubagents.value, props.subagents))
const thinkingViewport = useTemplateRef<HTMLPreElement[]>('thinkingViewport')
const thinkingOpen = computed(() => expanded.value && openSteps.value.has('thinking'))
const liveThinking = ref('')
const liveThinkingTruncated = ref(false)
const shownThinking = computed(() => normalizeThinkingText(props.running ? liveThinking.value : props.thinkingText ?? ''))
const hasThinking = computed(() => !!props.thinkingText)
const liveThinkingLimit = 6_000
const showThinkingFade = ref(false)
let thinkingTimer: number | undefined
let followThinkingTail = true

watch([() => props.conversationId, () => props.runId], () => {
  expanded.value = props.defaultExpanded ?? false
  openSteps.value.clear()
  cancelThinkingUpdate()
  historicalTools.value = []
  historicalSubagents.value = []
})

watch(
  () => thinkingOpen.value && props.running ? props.thinkingText ?? '' : null,
  (text, previous) => {
    if (text === null) {
      cancelThinkingUpdate()
      liveThinking.value = ''
      liveThinkingTruncated.value = false
    } else if (previous === null) {
      renderThinkingTail(text)
    } else if (thinkingTimer === undefined) {
      thinkingTimer = window.setTimeout(() => {
        thinkingTimer = undefined
        if (thinkingOpen.value && props.running) renderThinkingTail(props.thinkingText ?? '')
      }, 100)
    }
  },
  { immediate: true },
)
onBeforeUnmount(cancelThinkingUpdate)

watch([shownThinking, thinkingOpen, () => !!props.running], ([, open, running], [, wasOpen, wasRunning]) => {
  const viewport = thinkingViewport.value?.[0]
  if (!open || !viewport) {
    showThinkingFade.value = false
    return
  }
  if (!wasOpen) followThinkingTail = true
  if (followThinkingTail && (running || wasRunning)) viewport.scrollTop = viewport.scrollHeight
  updateThinkingFade(viewport)
}, { flush: 'post' })

function cancelThinkingUpdate(): void {
  if (thinkingTimer === undefined) return
  window.clearTimeout(thinkingTimer)
  thinkingTimer = undefined
}

function renderThinkingTail(text: string): void {
  const start = Math.max(0, text.length - liveThinkingLimit)
  // 裁剪流式预览时保留 UTF-16 代理对的完整性。
  const first = text.charCodeAt(start)
  const skipLowSurrogate = start > 0 && first >= 0xdc00 && first <= 0xdfff
  liveThinking.value = text.slice(start + Number(skipLowSurrogate))
  liveThinkingTruncated.value = start > 0
}

function onThinkingScroll(event: Event): void {
  const viewport = event.currentTarget as HTMLPreElement
  updateThinkingFade(viewport)
  if (!props.running) return
  followThinkingTail = viewport.scrollHeight - viewport.scrollTop - viewport.clientHeight <= 12
}

// 固定高度内下方仍有内容时显示底部遮罩，滚到底部即收起，避免遮住最后一行。
function updateThinkingFade(viewport: HTMLPreElement): void {
  const overflow = viewport.scrollHeight > viewport.clientHeight + 2
  showThinkingFade.value = overflow && !messageAtBottom(viewport.scrollTop, viewport.clientHeight, viewport.scrollHeight)
}

watch(
  [() => props.conversationId, () => props.runId, () => !!props.running, expanded, () => props.allowHistory, () => !!props.pollWhileRunning],
  async ([conversationId, runId, running, open, allow, poll], _, onCleanup) => {
    historyLoading.value = false
    if (!conversationId || !runId || (running && !poll) || !open || allow === false ||
        (props.toolList.length && props.subagents.length)) return

    let current = true
    let timer: number | undefined
    onCleanup(() => {
      current = false
      if (timer !== undefined) window.clearTimeout(timer)
    })
    const load = async () => {
      historyLoading.value = true
      try {
        const events = await RunResultService.GetRunEvents(conversationId, runId)
        if (current) restoreHistory(events)
      } catch {
        // 诊断轨迹可以关闭，已有实时执行记录仍显示。
      } finally {
        if (current) historyLoading.value = false
      }
      if (current && running && poll) timer = window.setTimeout(() => { void load() }, 1_000)
    }
    await load()
  },
  { immediate: true },
)

function restoreHistory(events: RunEventDTO[]): void {
  const calls = new Map<string, ToolCallState>()
  const children = new Map<string, SubagentState>()
  for (const event of events) {
    const payload = event.payload
    if (event.type === 'tool_call' && (payload?.internalCallId || payload?.toolCallId)) {
      const callKey = payload.internalCallId ?? payload.toolCallId
      calls.set(callKey, {
        toolCallId: callKey,
        name: payload.name ?? '',
        input: payload.input,
        status: payload.status === 'done' ? 'done' : 'running',
      })
    } else if (event.type === 'tool_result' && (payload?.internalCallId || payload?.toolCallId)) {
      const callKey = payload.internalCallId ?? payload.toolCallId
      const call = calls.get(callKey)
      if (!call) continue
      call.status = payload.status === 'error' || payload.error ? 'error' : 'done'
      call.output = payload.output == null ? undefined : String(payload.output)
      call.error = payload.error == null ? undefined : String(payload.error)
      call.durationMs = payload.durationMs
    } else if (event.type === 'subagent_start' && payload?.childRunId) {
      if (children.has(payload.childRunId)) continue
      children.set(payload.childRunId, {
        childRunId: payload.childRunId,
        childConversationId: payload.childConversationId ?? '',
        brief: payload.brief ?? '',
        status: 'running',
        progressBatchId: payload.progressBatchId || undefined,
        progressCallId: payload.progressCallId || undefined,
        batchIndex: subagentBatchIndex(payload),
      })
    } else if (event.type === 'subagent_end' && payload?.childRunId) {
      const child: SubagentState = children.get(payload.childRunId) ?? {
        childRunId: payload.childRunId,
        childConversationId: payload.childConversationId ?? '',
        brief: payload.brief || '子任务',
        status: 'running' as const,
        progressBatchId: payload.progressBatchId || undefined,
        progressCallId: payload.progressCallId || undefined,
        batchIndex: subagentBatchIndex(payload),
      }
      children.set(payload.childRunId, child)
      child.status = payload.status === 'failed' || payload.status === 'cancelled' || payload.status === 'error' ? 'failed' : 'done'
      child.summary = payload.summary == null ? undefined : cleanSubagentDisplaySummary(String(payload.summary))
      child.failureCode = payload.failureCode || undefined
      child.progressBatchId ||= payload.progressBatchId || undefined
      child.progressCallId ||= payload.progressCallId || undefined
      child.batchIndex ??= subagentBatchIndex(payload)
    }
  }
  historicalTools.value = [...calls.values()]
  historicalSubagents.value = [...children.values()]
}

const fileWritingTools = new Set(['file_write', 'write_file', 'create_file', 'edit', 'apply_patch'])

const thinkingStep: Step = { key: 'thinking', title: '思考记录', icon: 'brain' }
const toolSteps = computed<Step[]>(() => tools.value.map((call) => {
  const fileChange = fileWritingTools.has(call.name)
  return {
    key: `tool:${call.toolCallId}`,
    title: fileChange ? '文件改动' : toolDisplayName(call.name, call.input),
    icon: fileChange ? 'file-text' : toolIconName(call.name),
    status: stepState(call.status),
    path: displayPath(call.input),
    tool: call,
  }
}))
const childStep = (child: SubagentState): Step => ({
  key: `subagent:${child.childRunId}`,
  title: child.brief || '子任务',
  icon: 'git',
  status: stepState(child.status),
  detail: child.summary ? cleanSubagentDisplaySummary(child.summary) : undefined,
  subagent: child,
})
const steps = computed<Step[]>(() => {
  const result: Step[] = hasThinking.value ? [thinkingStep] : []
  const childrenByCall = new Map<string, Step[]>()
  const unbound: Step[] = []
  for (const child of orderSubagentsByBatchIndex(subagents.value)) {
    const step = childStep(child)
    const callId = child.progressCallId
    if (callId && tools.value.some((tool) => tool.toolCallId === callId)) {
      const siblings = childrenByCall.get(callId) ?? []
      siblings.push(step)
      childrenByCall.set(callId, siblings)
    } else {
      // 旧事件没有可核实行内锚点时只保留独立摘要，不按时间或工具名称猜测位置。
      unbound.push(step)
    }
  }
  for (const tool of toolSteps.value) {
    result.push(tool)
    result.push(...(childrenByCall.get(tool.tool?.toolCallId ?? '') ?? []))
  }
  result.push(...unbound)
  return result
})

watch(() => steps.value.length > 0 || !!archiveEntry.value, (visible) => emit('visibility-change', visible), { immediate: true })

const summaryCounts = computed(() => [
  tools.value.length ? `${tools.value.length} 次工具调用` : '',
  subagents.value.length ? `${subagents.value.length} 个子任务` : '',
].filter(Boolean).join(' · ') || (hasThinking.value ? '思考记录' : ''))
const failedCount = computed(() => steps.value.filter((step) => step.status === 'error' || step.status === 'incomplete').length)
const summaryState = computed(() => {
  if (props.running) return 'running'
  if (props.messageStatus === 'stopped') return 'cancelled'
  if (props.messageStatus === 'error') return 'error'
  if (props.messageStatus === 'cancelled') return 'cancelled'
  return 'done'
})
const summaryTitle = computed(() => {
  if (summaryState.value === 'running') {
    return hasThinking.value && !tools.value.length && !subagents.value.length ? '正在思考…' : '正在处理…'
  }
  return { done: '已完成', error: '执行失败', cancelled: '已停止' }[summaryState.value]
})
const summaryStatusIcon = computed(() => ({
  done: 'check', error: 'alert', cancelled: 'square', running: 'activity',
}[summaryState.value]))
const elapsedTime = computed(() => {
  const duration = executionDuration(props.elapsedMs)
  return duration ? `${props.running ? '已用时' : '用时'} ${duration}` : ''
})

function stepState(status: ToolCallState['status'] | SubagentState['status']): StepState {
  if (status === 'failed') return 'incomplete'
  if (!props.running && (status === 'pending' || status === 'running')) return 'unknown'
  return status
}

function statusLabel(status: StepState): string {
  return { pending: '等待中', running: '运行中', done: '已完成', error: '失败', unknown: '记录不完整', incomplete: '未完成' }[status]
}

const formattedTools = new WeakMap<ToolCallState, ComputedRef<string>>()

function toolDetail(call: ToolCallState): string {
  let detail = formattedTools.get(call)
  if (!detail) {
    const input = computed(() => typeof call.input === 'string' ? call.input : JSON.stringify(call.input ?? {}, null, 2))
    detail = computed(() => [
      call.name,
      `参数\n${input.value}`,
      call.output ? `结果\n${call.output}` : '',
      call.error ? `错误\n${call.error}` : '',
    ].filter(Boolean).join('\n\n'))
    formattedTools.set(call, detail)
  }
  return detail.value
}

function isSuccessfulFileWrite(call: ToolCallState): boolean {
  return call.status === 'done' && fileWritingTools.has(call.name)
}

function fileDiffFor(call: ToolCallState): ReviewFile | undefined {
  if (!isSuccessfulFileWrite(call) || !props.conversationId || !props.runId) return undefined
  const path = toolInputTarget(call.input)
  return path ? { path, category: 'snapshot', status: 'M' } : undefined
}

function displayPath(input: unknown): string | undefined {
  if (!input || typeof input !== 'object') return undefined
  const fields = input as Record<string, unknown>
  const value = fields.path ?? fields.file_path ?? fields.filePath
  return typeof value === 'string' ? value.trim() : undefined
}

function viewSubagent(subagent: SubagentState): void {
  if (props.conversationId) store.openSubagentDetail(props.conversationId, subagent)
}

function toggleStep(key: string): void {
  if (openSteps.value.has(key)) openSteps.value.delete(key)
  else openSteps.value.add(key)
}

function collapseOnEscape(event: KeyboardEvent): void {
  if (!expanded.value) return
  event.stopPropagation()
  expanded.value = false
  summaryButton.value?.focus()
}
</script>

<style scoped>
.execution-timeline {
  min-width: 0;
  margin: 0 0 var(--w-space-2);
  font-size: var(--w-font-size-sm);
}

.execution-summary, .step-toggle {
  border: 0;
  background: transparent;
  border-radius: var(--w-radius-sm);
  color: inherit;
  font: inherit;
  text-align: left;
  cursor: pointer;
}

.execution-summary {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: var(--w-space-1) var(--w-space-2);
  width: 100%;
  min-height: 32px;
  padding: 0;
  color: var(--w-color-text-2);
}


.execution-summary:focus-visible, .step-toggle:focus-visible {
  outline: 1px solid var(--w-color-primary);
  outline-offset: -1px;
}

.summary-title { font-size: var(--w-font-size); font-weight: 600; }
.disclosure-slot {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 20px;
  height: 20px;
  flex-shrink: 0;
}
.step-icon { font-size: 16px; flex-shrink: 0; }
.summary-status {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 16px;
  height: 16px;
  flex-shrink: 0;
}
.summary-status.running { color: var(--w-color-info); }
.summary-status.done { color: var(--w-color-success); }
.summary-status.error { color: var(--w-color-danger); }
.summary-status.cancelled { color: var(--w-color-text-2); }
.summary-status-icon { font-size: 14px; }
.summary-failure, .step-state.error { color: var(--w-color-danger-text); }
.summary-note { color: var(--w-color-text-3); }
.step-state.incomplete { color: var(--w-color-warning-text); }
.summary-time { font-variant-numeric: tabular-nums; white-space: nowrap; }
.disclosure-icon { font-size: 14px; flex-shrink: 0; }

.execution-details {
  margin: 0 0 var(--w-space-1) var(--w-space-6);
  max-height: min(360px, 50vh);
  overflow-y: auto;
  scrollbar-gutter: stable;
  overscroll-behavior: contain;
}

.step-list { margin: 0; padding: 0; list-style: none; }
.execution-step + .execution-step { margin-top: var(--w-space-1); }
.step-toggle {
  display: flex;
  align-items: center;
  gap: var(--w-space-2);
  width: 100%;
  min-height: 32px;
  padding: var(--w-space-1) var(--w-space-2);
  color: var(--w-color-text-2);
}

.step-text { flex: 1; min-width: 0; display: flex; align-items: baseline; gap: var(--w-space-2); }
.step-title, .step-path { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.step-title { font-size: var(--w-font-size); font-weight: 500; }
.step-path { color: var(--w-color-text-3); }
.step-state { flex-shrink: 0; white-space: nowrap; }
.step-state.running, .step-state.pending { color: var(--w-color-info-text); }

.step-detail {
  margin: var(--w-space-1) 0 var(--w-space-2);
  overflow: hidden;
  border: 1px solid var(--w-color-border);
  border-radius: var(--w-radius-sm);
  background: var(--w-color-surface-2);
}

.step-code {
  margin: 0;
  padding: var(--w-space-2) var(--w-space-3);
  max-height: 240px;
  overflow: auto;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  font-family: var(--w-font-mono);
  font-size: var(--w-font-size-sm);
  line-height: 1.6;
}

.thinking-note {
  padding: var(--w-space-2) var(--w-space-3) 0;
  color: var(--w-color-text-2);
}
.thinking-body { position: relative; }
.thinking-code { overscroll-behavior: contain; }
.thinking-code:focus-visible { outline: 1px solid var(--w-color-primary); outline-offset: -1px; }
/* 底部渐隐遮罩：右侧让出滚动条宽度，避免盖住滚动条 */
.thinking-body::after {
  content: '';
  position: absolute;
  left: 0;
  right: var(--w-scrollbar-size);
  bottom: 0;
  height: 32px;
  pointer-events: none;
  background: linear-gradient(to bottom, transparent, var(--w-color-surface-2));
  opacity: 0;
}
.thinking-body.has-bottom-fade::after { opacity: 1; }
.step-detail-text { margin: 0; padding: var(--w-space-2) var(--w-space-3); white-space: pre-wrap; overflow-wrap: anywhere; color: var(--w-color-text-2); font-size: var(--w-font-size-sm); line-height: 1.6; }
.step-detail .n-button { margin: 0 var(--w-space-3) var(--w-space-2); }
.step-detail :deep(.code) { max-height: 240px; overflow: auto; }
.step-empty { margin: 0; padding: var(--w-space-1) 0; color: var(--w-color-text-2); }

</style>
