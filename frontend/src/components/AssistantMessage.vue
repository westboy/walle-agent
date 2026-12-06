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
      :elapsed-ms="elapsedMs"
      @visibility-change="executionVisible = $event"
      @view-run="openRun"
    />
    <div v-if="showStreamStatus || message.status === 'cancelled' || message.status === 'error' || usage" class="meta">
      <span v-if="showStreamStatus" class="status streaming">生成中…</span>
      <span v-else-if="message.status === 'cancelled'" class="status cancelled">已取消</span>
      <span v-else-if="message.status === 'error'" class="status error">出错了</span>
      <span v-if="usage" class="usage">{{ usage.inputTokens + usage.outputTokens }} tokens</span>
    </div>

    <div v-if="unmatchedApprovals.length || (ordered && messageTask?.status === 'needs_review')" class="message-conditions">
      <n-button
        v-for="approval in unmatchedApprovals"
        :key="approval.toolCallId"
        size="tiny"
        secondary
        @click="showApproval(approval.toolCallId)"
      >查看审批 · {{ approval.toolName }}</n-button>
      <n-button v-if="ordered && messageTask?.status === 'needs_review'" size="tiny" secondary @click="openMessageTask">
        查看待核验事项
      </n-button>
    </div>
    <MessageProgress
      v-if="ordered?.parts.length && conversationId"
      :parts="ordered.parts"
      :conversation-id="conversationId"
      :run-id="message.runId"
      :message-id="message.id"
      :needs-review="messageTask?.status === 'needs_review'"
      @view-run="openRun(message.runId)"
    />
    <div v-else-if="!ordered && hasText" class="content markdown-body" v-html="rendered"></div>
    <div v-else-if="showStreamStatus" class="content-skeleton" aria-label="正在生成回答">
      <span></span><span></span><span></span>
    </div>
    <span v-if="message.status === 'streaming' && hasText" class="stream-spinner" aria-hidden="true"></span>

    <div v-if="message.status === 'error'" class="error-box">
      <p>{{ errorText }}</p>
    </div>

    <div v-if="hasBody" class="message-actions">
      <span class="message-time">{{ formattedTime }}</span>
      <n-button quaternary size="tiny" title="复制" :disabled="!hasText" @click="copyText">
        <template #icon><Icon name="copy" /></template>
      </n-button>
      <n-button v-if="message.runId" quaternary size="tiny" title="查看执行详情" @click="openRun(message.runId)">
        <template #icon><Icon name="activity" /></template>
      </n-button>
      <n-button
        v-if="messageTask"
        quaternary
        size="tiny"
        :disabled="!taskStore.currentRevision(messageTask)"
        :aria-label="(messageTask.status === 'ready' ? '继续任务 ' : '查看任务 ') + messageTask.title"
        @click="openMessageTask"
      >{{ messageTask.status === 'ready' ? '继续任务' : '查看任务' }}</n-button>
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
import { computed, ref } from 'vue'
import { useMessage } from 'naive-ui'
import { renderMarkdown } from '@/composables/useMarkdown'
import ExecutionTimeline from './ExecutionTimeline.vue'
import Icon from './Icon.vue'
import MessageProgress from './MessageProgress.vue'
import { useConversationStore } from '@/stores/conversation'
import { useConversationTasksStore } from '@/stores/conversationTasks'
import { useMessageProgressStore } from '@/stores/messageProgress'
import { useWorkspaceStore } from '@/stores/workspace'
import type { MessageDTO } from '@/api'

const props = defineProps<{ message: MessageDTO; conversationId: string | null }>()
const store = useConversationStore()
const taskStore = useConversationTasksStore()
const progressStore = useMessageProgressStore()
const workspaceStore = useWorkspaceStore()
const messageApi = useMessage()
const streamState = computed(() => store.streaming[props.message.id])
const ordered = computed(() => {
  const { conversationId, message } = props
  if (!conversationId || !message.runId) return
  return progressStore.view({ conversationId, messageId: message.id, runId: message.runId })
})
const executionVisible = ref(false)
const showStreamStatus = computed(() => props.message.status === 'streaming' && !executionVisible.value)
const elapsedMs = computed(() => {
  if (!props.message.runId) return undefined
  const metrics = store.getRunMetrics(props.conversationId, props.message.runId)
  return metrics?.running ? undefined : metrics?.elapsedMs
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

const thinkingText = computed(() => {
  const live = store.thinking[props.message.id]?.buffer ?? ''
  return live || props.message.parts.filter((p) => p.type === 'thinking').map((p) => p.content).join('')
})
const hasVisibleThinking = computed(() => visibleText.test(thinkingText.value))

const toolList = computed(() => store.toolCalls[props.message.id] ?? [])

// 子智能体嵌套卡片（subagent_start/end 事件）
const subagentList = computed(() => store.subagents[props.message.id] ?? [])
const hasTimeline = computed(() => hasVisibleThinking.value || subagentList.value.length > 0 ||
  (!ordered.value && (toolList.value.length > 0 || !!props.message.runId)),
)

const usage = computed(() => (props.message as any).usage)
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

// 轨迹回查可以让只有工具操作的历史回复重新显示。
const hasBody = computed(
  () =>
    hasText.value ||
    hasVisibleThinking.value ||
    toolList.value.length > 0 ||
    subagentList.value.length > 0 ||
    executionVisible.value ||
    !!ordered.value?.parts.length ||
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
const feedback = ref<'up' | 'down' | null>(() => {
  try {
    const value = localStorage.getItem(feedbackKey)
    return value === 'up' || value === 'down' ? value : null
  } catch {
    return null
  }
})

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

function showApproval(toolCallId: string): void {
  if (props.conversationId) store.showRunApproval(props.conversationId, props.message.runId, toolCallId)
}

function openMessageTask(): void {
  const task = messageTask.value
  if (!task || !taskStore.currentRevision(task)) return
  if (task.status === 'ready') taskStore.requestResume(task)
  else taskStore.openOverview(task)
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
.meta { display: flex; align-items: center; gap: var(--w-space-2); margin-bottom: var(--w-space-2); min-height: 24px; }
.message-conditions { display: flex; flex-wrap: wrap; gap: var(--w-space-1); margin-bottom: var(--w-space-1); }
.status { font-size: var(--w-font-size-sm); }
.status.streaming { color: var(--w-color-info); }
.status.cancelled { color: var(--w-color-text-3); }
.status.error { color: var(--w-color-danger); }
.usage { font-size: var(--w-font-size-sm); color: var(--w-color-text-3); font-family: var(--w-font-mono); }
.message-actions {
  margin-top: var(--w-space-2);
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: flex-start;
  gap: 2px;
  opacity: 0.45;
  transition: opacity 0.15s ease;
}
.msg:hover .message-actions,
.msg:focus-within .message-actions { opacity: 1; }
.message-time {
  margin-right: var(--w-space-1);
  color: var(--w-color-text-3);
  font-size: var(--w-font-size-sm);
  font-family: var(--w-font-mono);
}
.message-actions :deep(.n-button) { color: var(--w-color-text-3); }
.message-actions :deep(.n-button:hover:not(:disabled)) { color: var(--w-color-primary); }
.message-actions :deep(.n-button:disabled) { opacity: 0.35; }
.content { font-size: var(--w-font-size-lg); line-height: var(--w-line-height); }
.stream-spinner {
  display: inline-block;
  width: 12px;
  height: 12px;
  margin-left: 2px;
  border: 1.5px solid var(--w-color-border);
  border-top-color: var(--w-color-primary);
  border-radius: 50%;
  vertical-align: text-bottom;
  animation: stream-spinner-turn 0.9s linear infinite;
}
@keyframes stream-spinner-turn { to { transform: rotate(360deg); } }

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
  .stream-spinner,
  .content-skeleton span { animation: none; }
}
.msg.error .content { border-left: 3px solid var(--w-color-danger); padding-left: var(--w-space-3); }
.error-box {
  margin-top: var(--w-space-2); padding: var(--w-space-2) var(--w-space-3);
  background: var(--w-color-surface-2); border-radius: var(--w-radius-sm);
  color: var(--w-color-danger); font-size: var(--w-font-size-sm);
}
</style>
