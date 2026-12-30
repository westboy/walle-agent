/* AssistantMessage：正文独占会话列，执行过程按需展开。 */
<template>
  <div ref="rootEl" v-show="!shouldHydrate ? (message.parts.length > 0 || !!message.runId) : (message.status === 'streaming' || hasBody || $slots.plan)" class="msg assistant" :class="{ error: showFailure }" :data-run-id="message.runId">
    <div v-if="!shouldHydrate" class="message-placeholder" :style="{ height: `${placeholderHeight}px` }" aria-hidden="true"></div>
    <template v-else>
    <ExecutionTimeline
      v-if="hasTimeline"
      :thinking-text="hasVisibleThinking ? thinkingText : ''"
      :tool-list="ordered ? [] : toolList"
      :subagents="subagentList"
      :allow-history="!ordered"
      :show-archive-entry="!ordered && !hasText"
      :conversation-id="conversationId"
      :run-id="message.runId"
      :running="message.status === 'streaming'"
      :message-status="pauseReason ? 'stopped' : message.status"
      :elapsed-ms="elapsedMs"
      @visibility-change="executionVisible = $event"
    />
    <MessageStatusLine
      v-if="showOrderedStatusLine"
      :state="executionState"
      :thinking-only="thinkingOnly"
      :running-title="contextCompressing ? '正在整理上下文…' : undefined"
      :elapsed-label="executionElapsedLabel"
    />
    <div v-if="showStreamStatus || (message.status === 'cancelled' && !ordered && !hasTimeline)" class="meta">
      <span v-if="showStreamStatus" class="status streaming">
        <LoadingRing />
        <span>{{ contextCompressing ? '正在整理上下文…' : '生成中…' }}</span>
        <n-button v-if="syncExhausted" quaternary size="tiny" @click="retrySync">重试同步</n-button>
      </span>
      <span v-else-if="message.status === 'cancelled' && !ordered && !hasTimeline" class="status cancelled">已取消</span>
    </div>

    <div v-if="messageApprovals.length" class="message-conditions">
      <n-button
        v-for="approval in messageApprovals"
        :key="approval.toolCallId"
        size="tiny"
        secondary
        @click="showApproval(approval.toolCallId)"
      >查看审批 · {{ toolDisplayName(approval.toolName) }}</n-button>
    </div>
    <slot v-if="message.planGenerationId" name="plan">
      <p v-if="planVersion">已生成计划 v{{ planVersion.version }}</p>
    </slot>
    <MessageProgress
      v-else-if="ordered && (ordered.parts.length || hasVisibleThinking || subagentList.length) && conversationId"
      :parts="ordered.parts"
      :conversation-id="conversationId"
      :run-id="message.runId"
      :message-id="message.id"
      :needs-review="needsReview"
      :thinking-text="thinkingText"
      :live-thinking-text="liveThinkingText"
      :has-thinking="hasVisibleThinking"
      :subagents="subagentList"
      :status="message.status"
      :running-title="runningTitle"
      :tool-calls="toolList"
      :allow-live-details="allowLiveToolDetails"
      :file-changes="liveFileChanges"
      :height-cache="progressHeights"
      @undo="path => outputEntry && outputsStore.requestUndo(outputEntry, path)"
    />
    <MarkdownContent v-else-if="!ordered && hasText" :source="rawText" :cacheable="message.status !== 'streaming'" class="content" link-target="workspace" />
    <div v-else-if="showStreamSkeleton" class="content-skeleton" aria-label="正在生成回答">
      <span></span><span></span><span></span>
    </div>
    <LoadingRing v-if="!ordered && message.status === 'streaming' && hasText && !showStreamStatus" class="stream-spinner" />
    <div
      v-if="ordered && message.status === 'streaming'"
      class="running-indicator"
      role="status"
      :aria-label="thinkingOnly ? '正在思考…' : '正在处理…'"
    >
      <LoadingRing />
      <span class="running-label">运行中</span>
      <span v-if="executionElapsedLabel" class="running-separator">·</span>
      <span v-if="executionElapsedLabel" class="running-time">{{ executionElapsedLabel }}</span>
    </div>

    <div v-if="pauseReason && !messageTask" class="meta" role="status">{{ pauseReason }}</div>
    <div
      v-if="showFailure || messageTask"
      :class="{ 'error-box': showFailure && !circuitPauseTask }"
      :role="showFailure && !circuitPauseTask && messageTask ? 'alert' : undefined"
    >
      <div v-if="showFailure && !circuitPauseTask && !messageTask" role="alert">
        <div class="error-heading">
          <span class="error-icon"><Icon name="alert" /></span>
          <strong>执行失败</strong>
        </div>
        <p class="error-message">{{ errorSummary }}</p>
      </div>
      <TaskDecisionCard
        v-if="messageTask" :key="messageTask.id" :task="messageTask" :source="message"
        :submitting="taskSubmitting" @task-action="(action, task) => emit('task-action', action, task)"
      />
      <RunDiagnostics
        v-if="showFailure && !circuitPauseTask" :key="message.runId" :conversation-id="conversationId"
        :run-id="message.runId" :failure-code="message.failureCode"
      />
    </div>

    <ModelRetryNotice v-if="retryEntries.length" :entries="retryEntries" />

    <MessageOutputs
      v-if="outputItems.length || outputEntry?.error || unrecordedChanges.length"
      :items="outputItems"
      :run-id="message.runId"
      :conversation-id="conversationId"
      :error="outputEntry?.error"
      :running="message.status === 'streaming'"
      :unrecorded="unrecordedChanges"
      @undo="path => outputEntry && outputsStore.requestUndo(outputEntry, path)"
      @retry="retryOutputs"
    />

    <div v-if="hasBody" class="message-actions">
      <span class="message-time">{{ formattedTime }}</span>
      <n-button quaternary size="tiny" :title="planVersion ? `复制本轮计划 v${planVersion.version}` : '复制'" :disabled="!hasText" @click="copyText">
        <template #icon><Icon name="copy" /></template>
      </n-button>
      <n-button quaternary size="tiny" title="分支（尚未实现）" disabled>
        <template #icon><Icon name="git" /></template>
      </n-button>
      <n-button
        quaternary
        size="tiny"
        :title="feedback === 'up' ? '取消有用' : '有用'"
        :type="feedback === 'up' ? 'primary' : 'tertiary'"
        @click="toggleFeedback('up')"
      >
        <template #icon><Icon name="thumb-up" /></template>
      </n-button>
      <n-button
        quaternary
        size="tiny"
        :title="feedback === 'down' ? '取消没用' : '没用'"
        :type="feedback === 'down' ? 'primary' : 'tertiary'"
        @click="toggleFeedback('down')"
      >
        <template #icon><Icon name="thumb-down" /></template>
      </n-button>
    </div>
    </template>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { useMessage } from 'naive-ui'
import { executionDuration, isMeasured } from '@/composables/observabilityFormat'
import { countUniqueProgressCalls, successfulFileWriteCallSignature } from '@/composables/progressTools'
import { fileChangeKey, messageOutputItems, type FileChangeSummary } from '@/composables/messageOutputs'
import { mergeModelRetryEntries, modelRetryEntriesFromParts } from '@/composables/modelRetry'
import { isTaskCircuitPause, runPauseReason, taskFailureDescription, type TaskAction } from '@/composables/taskPresentation'
import { runningActivityLabel, toolDisplayName } from '@/composables/toolPresentation'
import { useConversationObservabilityStore } from '@/stores/conversationObservability'
import ExecutionTimeline from './ExecutionTimeline.vue'
import Icon from './Icon.vue'
import LoadingRing from './LoadingRing.vue'
import MessageOutputs from './MessageOutputs.vue'
import MessageProgress from './MessageProgress.vue'
import MessageStatusLine from './MessageStatusLine.vue'
import ModelRetryNotice from './ModelRetryNotice.vue'
import MarkdownContent from './MarkdownContent.vue'
import { useConversationStore } from '@/stores/conversation'
import TaskDecisionCard from './TaskDecisionCard.vue'
import RunDiagnostics from './RunDiagnostics.vue'
import { useFullAccessStore } from '@/stores/fullAccess'
import { useMessageOutputsStore } from '@/stores/messageOutputs'
import { useMessageProgressStore } from '@/stores/messageProgress'
import type { ConversationTaskDTO, MessageDTO, PlanVersionDTO } from '@/api'

const props = defineProps<{
  message: MessageDTO
  conversationId: string | null
  planVersion?: PlanVersionDTO
  messageTask?: ConversationTaskDTO
  needsReview?: boolean
  taskSubmitting?: string
  visible?: boolean
}>()
const emit = defineEmits<{ (e: 'task-action', action: TaskAction, task: ConversationTaskDTO): void }>()
const store = useConversationStore()
const observability = useConversationObservabilityStore()
const progressStore = useMessageProgressStore()
const outputsStore = useMessageOutputsStore()
const fullAccessStore = useFullAccessStore()
const messageApi = useMessage()
const rootEl = ref<HTMLElement>()
// 虚拟进度只在可见时挂载；高度数字随消息组件保留，重新进入视口时不再从估值撑开。
const progressHeights = new Map<string, number>()
let lastHydratedHeight: number | null = null
const streamState = computed(() => store.streaming[props.message.id])
const shouldHydrate = computed(() => props.visible !== false || props.message.status === 'streaming' ||
  !!(props.message.runId && store.foregroundRunId === props.message.runId))
const placeholderHeight = computed(() => {
  // shouldHydrate 切换时重新求值，读取卸载前捕获的真实高度。
  void shouldHydrate.value
  if (lastHydratedHeight !== null) return lastHydratedHeight
  const chars = props.message.parts.reduce((total, part) => total + part.content.length, 0)
  return Math.min(1_200, Math.max(64, Math.ceil(chars / 120) * 26))
})

function captureHydratedHeight(): void {
  const el = rootEl.value
  if (!el) return
  const style = getComputedStyle(el)
  const padding = (Number.parseFloat(style.paddingTop) || 0) + (Number.parseFloat(style.paddingBottom) || 0)
  const height = Math.max(0, el.getBoundingClientRect().height - padding)
  if (height > 0) lastHydratedHeight = height
}

watch(shouldHydrate, (hydrate, previous) => {
  // pre flush 时重子树仍在 DOM 中，先把真实高度留给离屏占位。
  if (!hydrate && previous) captureHydratedHeight()
})
const syncExhausted = computed(() => store.reconcileExhausted?.[props.message.id] === true)
const contextCompressing = computed(() => props.message.status === 'streaming' && !!store.contextCompressing[props.message.id])
const ordered = computed(() => {
  const { conversationId, message } = props
  if (!conversationId || !message.runId) return
  return progressStore.view({ conversationId, messageId: message.id, runId: message.runId })
})
const orderedToolCount = computed(() => countUniqueProgressCalls(ordered.value?.parts ?? []))
const successfulWriteCalls = computed(() => props.message.status === 'streaming'
  ? successfulFileWriteCallSignature(ordered.value?.parts ?? [])
  : '')
watch(successfulWriteCalls, (current, previous) => {
  if (!current || current === previous || !props.conversationId || !props.message.runId) return
  outputsStore.scheduleRefresh(props.conversationId, props.message.runId, props.message.id)
})
const outputKey = computed(() => props.conversationId && props.message.runId
  ? `${props.conversationId}:${props.message.id}`
  : '')
const outputEntry = computed(() => outputKey.value ? outputsStore.entries[outputKey.value] : undefined)
const outputItems = computed(() => {
  const entry = outputEntry.value
  if (!entry) return []
  const files = [...entry.files]
  const known = new Set(files.map(fileChangeKey))
  for (const live of Object.values(entry.liveFiles)) {
    if (!live.recorded || known.has(fileChangeKey(live)) || !(entry.running || entry.loading || !entry.loaded)) continue
    known.add(fileChangeKey(live))
    files.push({
      relativePath: live.relativePath, source: live.source, diffState: live.diffState,
      added: live.added, removed: live.removed, outsideWorkspace: false, workspacePath: '', createdAt: live.createdAt ?? '',
    })
  }
  return messageOutputItems(files, entry.artifacts ?? [])
})
const liveFileChanges = computed<FileChangeSummary[]>(() => {
  const entry = outputEntry.value
  if (!entry) return []
  const persistent = new Map(entry.files.map(file => [fileChangeKey(file), file]))
  return Object.values(entry.liveFiles).flatMap(live => {
    const saved = persistent.get(fileChangeKey(live))
    if (!entry.running && !entry.loading && entry.loaded && live.recorded && !saved) return []
    return [{
      ...live,
      diffState: saved?.diffState ?? live.diffState,
      added: saved?.added ?? live.added,
      removed: saved?.removed ?? live.removed,
      undoState: saved?.undoState,
      createdAt: saved?.createdAt ?? live.createdAt,
    }]
  })
})
const unrecordedChanges = computed(() => Object.values(outputEntry.value?.unrecorded ?? {}))
const retryEntries = computed(() => mergeModelRetryEntries(
  store.modelRetries[props.message.id] ?? [],
  modelRetryEntriesFromParts(props.message.parts),
))
type ExecutionState = 'running' | 'done' | 'error' | 'cancelled'

const executionVisible = ref(false)
const executionState = computed<ExecutionState>(() => {
  if (props.message.status === 'streaming') return 'running'
  if (props.message.status === 'error') return 'error'
  if (props.message.status === 'cancelled') return 'cancelled'
  return 'done'
})
const nowMs = ref(Date.now())
let elapsedTimer: number | undefined

function stopElapsedTimer(): void {
  if (elapsedTimer !== undefined) window.clearInterval(elapsedTimer)
  elapsedTimer = undefined
}

watch(() => props.message.status === 'streaming', (running) => {
  stopElapsedTimer()
  if (running) elapsedTimer = window.setInterval(() => { nowMs.value = Date.now() }, 1_000)
}, { immediate: true })
onBeforeUnmount(stopElapsedTimer)

watch(
  [() => props.conversationId, () => props.message.runId, () => props.message.status, shouldHydrate],
  ([conversationId, runId, status, hydrate], previous) => {
    if (!conversationId || !runId || !hydrate) return
    if (status === 'streaming') {
      void outputsStore.load(conversationId, runId, props.message.id, false, true)
    } else if (previous?.[2] === 'streaming') {
      void outputsStore.reconcile(conversationId, runId, props.message.id)
    } else {
      void outputsStore.load(conversationId, runId, props.message.id, false, false)
    }
  },
  { immediate: true },
)

watch([shouldHydrate, () => props.message.progress], ([hydrate]) => {
  if (!props.conversationId || !props.message.runId) return
  progressStore.setPinned(props.message.id, hydrate)
  outputsStore.setPinned(props.conversationId, props.message.id, hydrate)
  outputsStore.touch(props.conversationId, props.message.id)
  if (hydrate && props.message.progress) {
    progressStore.ingest(
      { conversationId: props.conversationId, runId: props.message.runId, messageId: props.message.id },
      props.message.progress,
      props.message.status !== 'streaming',
    )
    progressStore.touch({ conversationId: props.conversationId, runId: props.message.runId, messageId: props.message.id })
  } else if (hydrate && props.conversationId && props.message.runId) {
    const source = { conversationId: props.conversationId, runId: props.message.runId, messageId: props.message.id }
    void progressStore.ensure(source)
  }
}, { immediate: true })
onBeforeUnmount(() => {
  progressStore.setPinned(props.message.id, false)
  if (props.conversationId) outputsStore.setPinned(props.conversationId, props.message.id, false)
})

const elapsedMs = computed(() => {
  if (!props.message.runId) return undefined
  const metrics = store.getRunMetrics(props.conversationId, props.message.runId)
  if (metrics?.running) return Math.max(metrics.elapsedMs ?? 0, nowMs.value - metrics.startedAtMs)
  const observed = observability.run
  if (observed?.runId === props.message.runId && isMeasured(observed.elapsedMs)) return observed.elapsedMs
  return metrics?.elapsedMs
})
const executionElapsedLabel = computed(() => {
  const duration = executionDuration(elapsedMs.value)
  return duration ? `${executionState.value === 'running' ? '已用时' : '用时'} ${duration}` : ''
})

// 流式时用 store buffer（rAF flush 后的内容），完成后用落库 parts
const rawText = computed(() => {
  // 计划输出由 PlanCard 按持久化版本展示，流式 JSON 和历史原文均不进入正文。
  if (props.message.planGenerationId) return props.planVersion?.body ?? ''
  if (ordered.value?.parts.length) {
    return ordered.value.parts.filter((part) => part.kind === 'text').map((part) => part.text).join('')
  }
  if (props.message.status === 'streaming' && streamState.value) {
    return streamState.value.buffer
  }
  return props.message.parts.filter((p) => p.type === 'text').map((p) => p.content).join('')
})
// 零宽字符不算可见内容，避免空消息渲染出空白卡片
const visibleText = /[^\s\u200B-\u200D\uFEFF]/
const hasText = computed(() => ordered.value
  ? ordered.value.parts.some((part) => part.kind === 'text' && visibleText.test(part.text))
  : visibleText.test(rawText.value),
)

const orderedThinkingText = computed(() => (ordered.value?.parts ?? []).map((part) => part.thinking ?? '').join(''))
const liveThinkingText = computed(() => {
  const live = store.thinking[props.message.id]?.buffer ?? ''
  if (!live) return ''
  if (orderedThinkingText.value && live.startsWith(orderedThinkingText.value)) return live.slice(orderedThinkingText.value.length)
  return orderedThinkingText.value ? '' : live
})
const thinkingText = computed(() => orderedThinkingText.value || liveThinkingText.value ||
  props.message.parts.filter((p) => p.type === 'thinking').map((p) => p.content).join(''))
const hasVisibleThinking = computed(() => visibleText.test(thinkingText.value))
const toolList = computed(() => store.toolCalls[props.message.id] ?? [])

// 子智能体嵌套卡片（subagent_start/end 事件）
const subagentList = computed(() => store.subagents[props.message.id] ?? [])
const hasOrderedExecutionSummary = computed(() => !!ordered.value &&
  (orderedToolCount.value > 0 || hasVisibleThinking.value || subagentList.value.length > 0))
const showOrderedStatusLine = computed(() => !!ordered.value && props.message.status !== 'error' && (
  (props.message.status !== 'streaming' && hasOrderedExecutionSummary.value) ||
  props.message.status === 'cancelled' ||
  (props.message.status === 'streaming' && !hasOrderedExecutionSummary.value)
))
const thinkingOnly = computed(() => hasVisibleThinking.value && orderedToolCount.value === 0 && subagentList.value.length === 0)
const activeToolCall = computed(() => toolList.value.find((call) => call.status === 'running') ??
  toolList.value.find((call) => call.status === 'pending'))
const runningTitle = computed(() => contextCompressing.value
  ? '正在整理上下文…'
  : activeToolCall.value
    ? runningActivityLabel(activeToolCall.value.name, activeToolCall.value.input)
    : liveThinkingText.value || thinkingOnly.value ? '正在思考…' : '正在处理…')
const allowLiveToolDetails = computed(() => !fullAccessStore.isFullAccessRun(props.message.runId))
const showStreamStatus = computed(() => props.message.status === 'streaming' && !ordered.value && !executionVisible.value)
const showStreamSkeleton = computed(() => props.message.status === 'streaming' && !hasText.value &&
  !hasVisibleThinking.value && orderedToolCount.value === 0 && subagentList.value.length === 0 && !executionVisible.value)
const hasTimeline = computed(() => !ordered.value && (hasVisibleThinking.value || subagentList.value.length > 0 ||
  toolList.value.length > 0 || !!props.message.runId),
)

const messageApprovals = computed(() => (store.pendingApprovals ?? []).filter((approval) =>
  approval.conversationId === props.conversationId && !!props.message.runId && approval.runId === props.message.runId,
))

const pauseReason = computed(() => runPauseReason(props.message.failureCode))
const circuitPauseTask = computed(() => props.messageTask ? isTaskCircuitPause(props.messageTask) : false)
const showFailure = computed(() => props.message.status === 'error' && !pauseReason.value)
const errorSummary = computed(() => taskFailureDescription(props.message.failureCode ?? '') || '本轮执行失败。')

// 轨迹回查可以让只有工具操作的历史回复重新显示。
const hasBody = computed(
  () =>
    hasText.value ||
    hasVisibleThinking.value ||
    toolList.value.length > 0 ||
    subagentList.value.length > 0 ||
    executionVisible.value ||
    !!ordered.value?.parts.length ||
    retryEntries.value.length > 0 ||
    outputItems.value.length > 0 ||
    !!outputEntry.value?.error ||
    !!props.messageTask ||
    props.message.status === 'error' ||
    props.message.status === 'cancelled',
)

const formattedTime = computed(() => {
  const date = new Date(props.message.createdAt)
  if (Number.isNaN(date.getTime())) return ''
  return date.toLocaleTimeString('zh-CN', { hour: '2-digit', minute: '2-digit', hour12: false })
})

const feedbackKey = `walle:feedback:${props.message.id}`
function readFeedback(): 'up' | 'down' | null {
  try {
    const value = localStorage.getItem(feedbackKey)
    return value === 'up' || value === 'down' ? value : null
  } catch {
    return null
  }
}
const feedback = ref<'up' | 'down' | null>(readFeedback())

function toggleFeedback(value: 'up' | 'down') {
  feedback.value = feedback.value === value ? null : value
  try {
    if (feedback.value) localStorage.setItem(feedbackKey, feedback.value)
    else localStorage.removeItem(feedbackKey)
  } catch {
    // 本地反馈不可持久化时仍保留本次会话状态
  }
  messageApi.success(feedback.value ? '已记录反馈' : '已取消反馈')
}

function retrySync(): void {
  if (props.conversationId) store.retryRunReconcile(props.conversationId)
}

function retryOutputs(): void {
  if (props.conversationId && props.message.runId) {
    outputsStore.load(props.conversationId, props.message.runId, props.message.id, true)
  }
}

function showApproval(toolCallId: string): void {
  if (props.conversationId) store.showRunApproval(props.conversationId, props.message.runId, toolCallId)
}

// 复制整条回答的纯文本（代码块复制由 useMarkdown 的全局委托处理）
async function copyText() {
  const text = rawText.value
  if (!text.trim()) return
  try {
    await navigator.clipboard.writeText(text)
    messageApi.success('已复制回答')
  } catch {
    messageApi.error('复制失败')
  }
}
</script>

<style scoped>
.msg {
  min-width: 0;
  margin-bottom: var(--w-space-4);
  padding: var(--w-space-1) 0;
  background: transparent;
  border: none;
  border-radius: 0;
}
.message-placeholder {
  min-height: 64px;
  contain: layout paint style;
}
.meta { display: flex; align-items: center; gap: var(--w-space-2); margin-bottom: var(--w-space-1); min-height: 24px; }
.message-conditions { display: flex; flex-wrap: wrap; gap: var(--w-space-1); margin-bottom: var(--w-space-1); }
.status { font-size: var(--w-font-size-sm); }
.status.streaming {
  display: inline-flex;
  align-items: center;
  gap: var(--w-space-1);
  min-height: 24px;
  padding: 0 var(--w-space-2);
  border-radius: var(--w-radius-sm);
  background: var(--w-color-surface-2);
  color: var(--w-color-text-2);
  font-weight: 500;
}
.status.streaming .loading-ring { color: var(--w-color-info); }
.status.cancelled { color: var(--w-color-text-2); }
.status.error { color: var(--w-color-danger-text); }
.message-actions {
  margin-top: var(--w-space-2);
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: flex-start;
  gap: var(--w-space-1);
}
.message-time {
  margin-right: var(--w-space-1);
  color: var(--w-color-text-2);
  font-size: var(--w-font-size-sm);
  font-family: var(--w-font-mono);
  font-variant-numeric: tabular-nums;
}
.message-actions :deep(.n-button) { min-width: 28px; min-height: 28px; color: var(--w-color-text-2); }
.message-actions :deep(.w-icon) { font-size: 15px; }
.message-actions :deep(.n-button:hover:not(:disabled)) { color: var(--w-color-link); }
.message-actions :deep(.n-button:disabled) { opacity: 0.35; }
.content { font-size: var(--w-font-size-lg); line-height: var(--w-line-height); }
.stream-spinner { margin-left: var(--w-space-1); color: var(--w-color-primary); vertical-align: text-bottom; }
.running-indicator {
  display: inline-flex;
  align-items: center;
  gap: var(--w-space-1);
  min-height: 24px;
  margin-top: var(--w-space-2);
  padding: 0 var(--w-space-2);
  border-radius: var(--w-radius-sm);
  background: var(--w-color-surface-2);
  color: var(--w-color-text-2);
  font-size: var(--w-font-size-sm);
}
.running-indicator .loading-ring { color: var(--w-color-info); }
.running-label { font-weight: 500; }
.running-separator { color: var(--w-color-text-3); }
.running-time { font-variant-numeric: tabular-nums; white-space: nowrap; }

/* 流式无正文时的轻量骨架屏，避免留下空白卡片 */
.content-skeleton {
  display: flex; flex-direction: column; gap: var(--w-space-2);
  padding: var(--w-space-1) 0;
  min-height: 48px;
}
.content-skeleton span {
  display: block; height: 10px;
  border-radius: var(--w-radius-sm);
  background: linear-gradient(90deg, var(--w-color-surface-2) 25%, var(--w-color-border) 37%, var(--w-color-surface-2) 63%);
  background-size: 400% 100%;
  animation: skeleton-shimmer 1.4s ease infinite;
}
.content-skeleton span:nth-child(1) { width: 92%; }
.content-skeleton span:nth-child(2) { width: 76%; }
.content-skeleton span:nth-child(3) { width: 84%; }
@keyframes skeleton-shimmer {
  0% { background-position: 100% 50%; }
  100% { background-position: 0 50%; }
}
@media (prefers-reduced-motion: reduce) {
  .content-skeleton span { animation: none; }
}
.error-box {
  margin-top: var(--w-space-2);
  padding: var(--w-space-3);
  border: 1px solid var(--w-color-danger-border);
  border-radius: var(--w-radius-md);
  background: var(--w-color-danger-soft);
}
.error-box :deep(.diagnostics) { margin: var(--w-space-2) 0 0; }
.error-box :deep(.task-decision-card) { margin-top: 0; }
.error-heading {
  display: flex;
  align-items: center;
  gap: var(--w-space-2);
  color: var(--w-color-danger-text);
  font-size: var(--w-font-size);
}
.error-icon {
  color: var(--w-color-danger);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 20px;
  height: 20px;
  flex-shrink: 0;
  font-size: 16px;
}
.error-message {
  margin: var(--w-space-1) 0 0 var(--w-space-6);
  color: var(--w-color-text);
  font-size: var(--w-font-size-sm);
  line-height: 1.6;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}
</style>
