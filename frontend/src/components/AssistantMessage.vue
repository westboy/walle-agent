/* AssistantMessage：正文独占会话列，执行过程按需展开。 */
<template>
  <div v-show="message.status === 'streaming' || hasBody" class="msg assistant" :class="{ error: message.status === 'error' }" :data-run-id="message.runId">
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
      :message-status="message.status"
      :elapsed-ms="elapsedMs"
      @visibility-change="executionVisible = $event"
      @view-run="openRun"
    />
    <MessageStatusLine
      v-if="showOrderedStatusLine"
      :state="executionState"
      :thinking-only="thinkingOnly"
      :elapsed-label="executionElapsedLabel"
    />
    <div v-if="showStreamStatus || (message.status === 'cancelled' && !ordered && !hasTimeline)" class="meta">
      <span v-if="showStreamStatus" class="status streaming">
        <LoadingRing />
        <span>生成中…</span>
      </span>
      <span v-else-if="message.status === 'cancelled' && !ordered && !hasTimeline" class="status cancelled">已取消</span>
    </div>

    <div v-if="unmatchedApprovals.length" class="message-conditions">
      <n-button
        v-for="approval in unmatchedApprovals"
        :key="approval.toolCallId"
        size="tiny"
        secondary
        @click="showApproval(approval.toolCallId)"
      >查看审批 · {{ approval.toolName }}</n-button>
    </div>
    <MessageProgress
      v-if="ordered && (ordered.parts.length || hasVisibleThinking || subagentList.length) && conversationId"
      :parts="ordered.parts"
      :conversation-id="conversationId"
      :run-id="message.runId"
      :message-id="message.id"
      :needs-review="messageTask?.status === 'needs_review'"
      :thinking-text="thinkingText"
      :live-thinking-text="liveThinkingText"
      :has-thinking="hasVisibleThinking"
      :subagents="subagentList"
      :status="message.status"
      :running-title="runningTitle"
      :tool-calls="toolList"
      :allow-live-details="allowLiveToolDetails"
      @view-run="openRun"
    />
    <div v-else-if="!ordered && hasText" class="content markdown-body" v-html="rendered"></div>
    <div v-else-if="showStreamSkeleton" class="content-skeleton" aria-label="正在生成回答">
      <span></span><span></span><span></span>
    </div>
    <LoadingRing v-if="!ordered && message.status === 'streaming' && hasText && !showStreamStatus" class="stream-spinner" />
    <div
      v-if="ordered && message.status === 'streaming'"
      class="running-indicator"
      role="status"
      :aria-label="thinkingOnly ? '正在思考' : '正在执行'"
    >
      <LoadingRing />
      <span class="running-label">运行中</span>
      <span v-if="executionElapsedLabel" class="running-separator">·</span>
      <span v-if="executionElapsedLabel" class="running-time">{{ executionElapsedLabel }}</span>
    </div>

    <div v-if="message.status === 'error'" class="error-box" role="alert">
      <div class="error-heading">
        <span class="error-icon"><Icon name="alert" /></span>
        <strong>执行失败</strong>
      </div>
      <p class="error-message">{{ errorSummary }}</p>
      <details v-if="errorText" class="error-details">
        <summary>技术详情</summary>
        <pre>{{ errorText }}</pre>
      </details>
      <div v-if="messageTask" class="error-recovery">
        <p v-if="taskDescription(messageTask)" class="error-recovery-copy">{{ taskDescription(messageTask) }}</p>
        <div class="error-recovery-actions">
          <n-button
            v-if="messageTask.recovery.primaryAction"
            size="tiny"
            type="primary"
            :disabled="!taskStore.currentRevision(messageTask)"
            @click="emitPrimaryTaskAction"
          >{{ taskPrimaryLabel(messageTask) }}</n-button>
          <n-button
            v-if="messageTask.recovery.primaryAction !== 'view_run' && messageTask.recovery.allowedActions.includes('view_run')"
            size="tiny"
            quaternary
            @click="emitTaskAction('view_run')"
          >查看执行详情</n-button>
        </div>
      </div>
    </div>

    <MessageOutputs
      v-if="outputItems.length || outputEntry?.error"
      :items="outputItems"
      :error="outputEntry?.error"
      @retry="retryOutputs"
    />

    <div v-if="hasBody" class="message-actions">
      <span class="message-time">{{ formattedTime }}</span>
      <n-button quaternary size="tiny" title="复制" :disabled="!hasText" @click="copyText">
        <template #icon><Icon name="copy" /></template>
      </n-button>
      <n-button v-if="message.runId" quaternary size="tiny" title="查看执行详情" @click="openRun(message.runId)">
        <template #icon><Icon name="activity" /></template>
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
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { useMessage } from 'naive-ui'
import { executionDuration, isMeasured } from '@/composables/observabilityFormat'
import { countUniqueProgressCalls } from '@/composables/progressTools'
import { messageOutputItems } from '@/composables/messageOutputs'
import { renderMarkdown } from '@/composables/useMarkdown'
import { runningActivityLabel } from '@/composables/toolPresentation'
import {
  taskDescription,
  taskPrimaryLabel,
  type TaskAction,
} from '@/composables/taskPresentation'
import { useConversationObservabilityStore } from '@/stores/conversationObservability'
import ExecutionTimeline from './ExecutionTimeline.vue'
import Icon from './Icon.vue'
import LoadingRing from './LoadingRing.vue'
import MessageOutputs from './MessageOutputs.vue'
import MessageProgress from './MessageProgress.vue'
import MessageStatusLine from './MessageStatusLine.vue'
import { useConversationStore } from '@/stores/conversation'
import { useConversationTasksStore } from '@/stores/conversationTasks'
import { useFullAccessStore } from '@/stores/fullAccess'
import { useMessageOutputsStore } from '@/stores/messageOutputs'
import { useMessageProgressStore } from '@/stores/messageProgress'
import { useWorkspaceStore } from '@/stores/workspace'
import type { ConversationTaskDTO, MessageDTO } from '@/api'

const props = defineProps<{ message: MessageDTO; conversationId: string | null }>()
const emit = defineEmits<{
  (e: 'task-action', action: TaskAction, task: ConversationTaskDTO): void
}>()
const store = useConversationStore()
const observability = useConversationObservabilityStore()
const taskStore = useConversationTasksStore()
const progressStore = useMessageProgressStore()
const outputsStore = useMessageOutputsStore()
const workspaceStore = useWorkspaceStore()
const fullAccessStore = useFullAccessStore()
const messageApi = useMessage()
const streamState = computed(() => store.streaming[props.message.id])
const ordered = computed(() => {
  const { conversationId, message } = props
  if (!conversationId || !message.runId) return
  return progressStore.view({ conversationId, messageId: message.id, runId: message.runId })
})
const orderedToolCount = computed(() => countUniqueProgressCalls(ordered.value?.parts ?? []))
const outputKey = computed(() => props.conversationId && props.message.runId
  ? `${props.conversationId}:${props.message.id}`
  : '')
const outputEntry = computed(() => outputKey.value ? outputsStore.entries[outputKey.value] : undefined)
const outputItems = computed(() => messageOutputItems(outputEntry.value?.files ?? [], outputEntry.value?.artifacts ?? []))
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
  [() => props.conversationId, () => props.message.runId, () => props.message.status],
  ([conversationId, runId, status]) => {
    if (conversationId && runId && status !== 'streaming') {
      outputsStore.load(conversationId, runId, props.message.id)
    }
  },
  { immediate: true },
)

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
  if (ordered.value?.parts.length) {
    return ordered.value.parts.filter((part) => part.kind === 'text').map((part) => part.text).join('')
  }
  if (props.message.status === 'streaming' && streamState.value) {
    return streamState.value.buffer
  }
  return props.message.parts.filter((p) => p.type === 'text').map((p) => p.content).join('')
})
const rendered = computed(() => renderMarkdown(rawText.value))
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
const runningTitle = computed(() => activeToolCall.value
  ? runningActivityLabel(activeToolCall.value.name, activeToolCall.value.input)
  : liveThinkingText.value || thinkingOnly.value ? '正在思考' : '正在执行')
const allowLiveToolDetails = computed(() => !fullAccessStore.runs.some((run) => run.runId === props.message.runId))
const showStreamStatus = computed(() => props.message.status === 'streaming' && !ordered.value && !executionVisible.value)
const showStreamSkeleton = computed(() => props.message.status === 'streaming' && !hasText.value &&
  !hasVisibleThinking.value && orderedToolCount.value === 0 && subagentList.value.length === 0 && !executionVisible.value)
const hasTimeline = computed(() => !ordered.value && (hasVisibleThinking.value || subagentList.value.length > 0 ||
  toolList.value.length > 0 || !!props.message.runId),
)

const unmatchedApprovals = computed(() => !ordered.value ? [] : store.pendingApprovals.filter((approval) =>
  approval.conversationId === props.conversationId && approval.runId === props.message.runId &&
  !ordered.value?.parts.some((part) => part.id === approval.progressBatchId &&
    part.calls.some((call) => call.id === approval.progressCallId)),
))
const messageTask = computed(() => {
  const { message, conversationId } = props
  if (!conversationId || !message.runId || message.status === 'streaming') return undefined
  return taskStore.lists[conversationId]?.find((task) =>
    task.lastRunId === message.runId && !task.planId && !task.goalId &&
    (task.status === 'ready' || task.status === 'needs_review'),
  )
})

const errorText = computed(() => {
  const errParts = props.message.parts.filter((p) => p.type === 'error')
  if (errParts.length) return errParts[errParts.length - 1].content
  return streamState.value?.error ?? '生成失败'
})
const errorSummary = computed(() => {
  const text = errorText.value
  if (/NodeRunError|stream/i.test(text)) return '执行连接中断，本轮未能完成。'
  if (/timeout|超时/i.test(text)) return '执行超时，本轮未能完成。'
  return '本轮执行失败。'
})

// 轨迹回查可以让只有工具操作的历史回复重新显示。
const hasBody = computed(
  () =>
    hasText.value ||
    hasVisibleThinking.value ||
    toolList.value.length > 0 ||
    subagentList.value.length > 0 ||
    executionVisible.value ||
    !!ordered.value?.parts.length ||
    outputItems.value.length > 0 ||
    !!outputEntry.value?.error ||
    !!messageTask.value ||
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

function openRun(runId: string): void {
  if (runId) workspaceStore.openRun(runId)
}

function retryOutputs(): void {
  if (props.conversationId && props.message.runId) {
    outputsStore.load(props.conversationId, props.message.runId, props.message.id, true)
  }
}

function showApproval(toolCallId: string): void {
  if (props.conversationId) store.showRunApproval(props.conversationId, props.message.runId, toolCallId)
}

function emitTaskAction(action: TaskAction): void {
  const task = messageTask.value
  if (!task || !taskStore.currentRevision(task)) return
  emit('task-action', action, task)
}

const taskActionValues = new Set<TaskAction>([
  'continue', 'supplement', 'review', 'recheck', 'view_run', 'view_plan', 'view_goal', 'open_settings', 'end',
])

function emitPrimaryTaskAction(): void {
  const action = messageTask.value?.recovery.primaryAction as TaskAction | undefined
  if (action && taskActionValues.has(action)) emitTaskAction(action)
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
.status.error { color: var(--w-color-danger); }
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
}
.message-actions :deep(.n-button) { min-width: 28px; min-height: 28px; color: var(--w-color-text-2); }
.message-actions :deep(.w-icon) { font-size: 15px; }
.message-actions :deep(.n-button:hover:not(:disabled)) { color: var(--w-color-primary); }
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
.error-heading {
  display: flex;
  align-items: center;
  gap: var(--w-space-2);
  color: var(--w-color-danger);
  font-size: var(--w-font-size);
}
.error-icon {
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
.error-details {
  margin: var(--w-space-2) 0 0 var(--w-space-6);
  color: var(--w-color-text-2);
  font-size: var(--w-font-size-sm);
}
.error-details summary { cursor: pointer; }
.error-details pre {
  max-height: 160px;
  overflow: auto;
  margin: var(--w-space-2) 0 0;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  font-family: var(--w-font-mono);
}
.error-recovery {
  margin-top: var(--w-space-3);
  padding-top: var(--w-space-2);
  border-top: 1px solid var(--w-color-danger-border);
}
.error-recovery-copy {
  margin: 0 0 var(--w-space-2);
  color: var(--w-color-text-2);
  font-size: var(--w-font-size-sm);
  line-height: 1.6;
}
.error-recovery-actions {
  display: flex;
  flex-wrap: wrap;
  gap: var(--w-space-1);
}
</style>
