/* SubagentDetailDialog：在父会话内只读查看子任务正文与执行步骤。 */
<template>
  <n-modal
    v-model:show="show"
    preset="card"
    title="子任务执行详情"
    :style="{ width: 'min(880px, calc(100vw - 32px))' }"
  >
    <div v-if="selected" class="subagent-detail" :aria-busy="loading">
      <header class="detail-heading">
        <div class="detail-title">
          <h3>{{ selected.subagent.brief || '子任务' }}</h3>
          <span class="detail-status" :class="statusTone" role="status"><LoadingRing v-if="running" />{{ statusLabel }}</span>
        </div>
        <dl class="detail-meta">
          <dt>运行编号</dt>
          <dd :title="selected.subagent.childRunId">{{ selected.subagent.childRunId }}</dd>
        </dl>
      </header>

      <div v-if="loadFailed" class="detail-error" role="alert">
        <div class="detail-error-row">
          <span>子任务执行记录加载失败，请重试。</span>
          <n-button size="tiny" quaternary @click="load">重试</n-button>
        </div>
        <details v-if="loadError" class="detail-error-raw">
          <summary>技术详情</summary>
          <p>{{ loadError }}</p>
        </details>
      </div>
      <div class="detail-scroll">
        <section v-if="output || cleanedSummary" class="detail-section" aria-label="执行结果">
          <h4>执行结果</h4>
          <MarkdownContent v-if="output" :source="output" class="detail-output" />
          <p v-else class="detail-summary">{{ cleanedSummary }}</p>
        </section>
        <p v-else-if="loading" class="detail-state">正在读取子任务记录…</p>

        <section class="detail-section" aria-label="执行过程">
          <h4>执行过程</h4>
          <ExecutionTimeline
            :key="selected.subagent.childRunId"
            :conversation-id="selected.parentConversationId"
            :run-id="selected.subagent.childRunId"
            :running="running"
            :message-status="projection.message?.status"
            :thinking-text="projection.thinking"
            :tool-list="[]"
            :subagents="[]"
            default-expanded
            poll-while-running
            force-visible
          />
        </section>
      </div>
    </div>
  </n-modal>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { ChatService, type MessageDTO } from '@/api'
import { cleanSubagentDisplaySummary, subagentMessageProjection } from '@/composables/taskOverview'
import { useConversationStore } from '@/stores/conversation'
import ExecutionTimeline from './ExecutionTimeline.vue'
import LoadingRing from './LoadingRing.vue'
import MarkdownContent from './MarkdownContent.vue'

const store = useConversationStore()
const selected = computed(() => store.subagentDetail)
const show = computed({
  get: () => !!store.subagentDetail,
  set: (open: boolean) => { if (!open) store.closeSubagentDetail() },
})
const messages = ref<MessageDTO[]>([])
const loading = ref(false)
const loadFailed = ref(false)
const loadError = ref('')
let requestId = 0
let pollTimer: number | undefined

const childRunId = computed(() => selected.value?.subagent.childRunId ?? '')
const projection = computed(() => subagentMessageProjection(messages.value, childRunId.value))
const output = computed(() => projection.value.output)
const cleanedSummary = computed(() => selected.value?.subagent.summary ? cleanSubagentDisplaySummary(selected.value.subagent.summary) : '')
const effectiveStatus = computed<'running' | 'done' | 'failed' | 'cancelled' | 'unknown'>(() => {
  const selectedStatus = selected.value?.subagent.status
  if (selectedStatus === 'unknown') return 'unknown'
  if (selectedStatus === 'failed') return 'failed'
  if (selectedStatus === 'done') return 'done'
  const messageStatus = projection.value.message?.status
  if (messageStatus === 'error') return 'failed'
  if (messageStatus === 'cancelled') return 'cancelled'
  if (messageStatus === 'done') return 'done'
  return 'running'
})
const running = computed(() => effectiveStatus.value === 'running')
const statusLabel = computed(() => ({
  running: '运行中', done: '已完成', failed: '未完成', cancelled: '已取消', unknown: '结果未知',
})[effectiveStatus.value])
const statusTone = computed(() => effectiveStatus.value === 'cancelled' ? 'cancelled' : effectiveStatus.value)

function clearPoll(): void {
  if (pollTimer === undefined) return
  window.clearTimeout(pollTimer)
  pollTimer = undefined
}

async function load(): Promise<void> {
  const detail = selected.value
  const runId = detail?.subagent.childRunId ?? ''
  const conversationId = detail?.subagent.childConversationId ?? ''
  const request = ++requestId
  loadFailed.value = false
  loadError.value = ''
  if (!detail || !runId || !conversationId) return
  if (!messages.value.length) loading.value = true
  try {
    const data = await ChatService.ListMessages(conversationId)
    if (request !== requestId || childRunId.value !== runId) return
    messages.value = data
  } catch (cause: unknown) {
    if (request === requestId && childRunId.value === runId) {
      loadFailed.value = true
      loadError.value = cause instanceof Error ? cause.message : String(cause ?? '')
    }
  } finally {
    if (request === requestId) loading.value = false
  }
  if (request === requestId && show.value && running.value) {
    clearPoll()
    pollTimer = window.setTimeout(() => { void load() }, 1_000)
  }
}

watch([show, childRunId], ([open]) => {
  ++requestId
  clearPoll()
  messages.value = []
  loadFailed.value = false
  loadError.value = ''
  loading.value = false
  if (open && childRunId.value) void load()
}, { immediate: true })
watch(running, (isRunning) => {
  if (!show.value) return
  if (isRunning) void load()
  else {
    clearPoll()
    void load()
  }
})
onBeforeUnmount(() => {
  ++requestId
  clearPoll()
})
</script>

<style scoped>
.subagent-detail { display: flex; flex-direction: column; min-height: 0; max-height: min(720px, calc(100vh - 96px)); }
.detail-heading { display: grid; gap: var(--w-space-2); padding-bottom: var(--w-space-3); border-bottom: 1px solid var(--w-color-border); }
.detail-title { display: flex; align-items: flex-start; justify-content: space-between; gap: var(--w-space-3); }
.detail-title h3 { min-width: 0; margin: 0; color: var(--w-color-text); font-size: var(--w-font-size-lg); font-weight: 600; line-height: 1.5; overflow-wrap: anywhere; }
.detail-status { display: inline-flex; align-items: center; gap: var(--w-space-1); flex-shrink: 0; padding: 2px var(--w-space-2); border-radius: var(--w-radius-sm); background: var(--w-color-surface-2); color: var(--w-color-text-2); font-size: var(--w-font-size-xs); line-height: 1.3; }
.detail-status.running { color: var(--w-color-info-text); }
.detail-status.done { color: var(--w-color-success-text); }
.detail-status.failed { color: var(--w-color-warning-text); }
.detail-status.unknown { color: var(--w-color-warning-text); }
.detail-meta { display: flex; align-items: baseline; gap: var(--w-space-2); min-width: 0; margin: 0; font-size: var(--w-font-size-xs); }
.detail-meta dt { flex-shrink: 0; color: var(--w-color-text-3); }
.detail-meta dd { min-width: 0; margin: 0; overflow: hidden; color: var(--w-color-text-2); font-family: var(--w-font-mono); text-overflow: ellipsis; white-space: nowrap; }
.detail-error { display: flex; flex-direction: column; gap: var(--w-space-1); margin: var(--w-space-2) 0 0; color: var(--w-color-danger-text); font-size: var(--w-font-size-sm); }
.detail-error-row { display: flex; align-items: center; justify-content: space-between; gap: var(--w-space-2); }
.detail-error-raw { color: var(--w-color-text-3); font-size: var(--w-font-size-xs); }
.detail-error-raw summary { cursor: pointer; }
.detail-error-raw p { margin: var(--w-space-1) 0 0; white-space: pre-wrap; overflow-wrap: anywhere; }
.detail-scroll { min-height: 0; overflow-y: auto; overscroll-behavior: contain; }
.detail-section { padding-top: var(--w-space-4); }
.detail-section h4 { margin: 0 0 var(--w-space-2); color: var(--w-color-text-2); font-size: var(--w-font-size-sm); font-weight: 500; }
.detail-output, .detail-summary { color: var(--w-color-text); font-size: var(--w-font-size); line-height: 1.7; overflow-wrap: anywhere; }
.detail-summary { margin: 0; white-space: pre-wrap; }
.detail-state { margin: var(--w-space-4) 0 0; color: var(--w-color-text-3); font-size: var(--w-font-size-sm); }
</style>
