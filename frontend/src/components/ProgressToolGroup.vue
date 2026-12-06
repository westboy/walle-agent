<template>
  <section class="progress-tools" data-progress-anchor @keydown.esc="onEscape">
    <button
      ref="trigger"
      type="button"
      class="batch-trigger"
      :aria-expanded="expanded"
      :aria-controls="expanded ? panelId : undefined"
      @click="expanded ? collapse() : expanded = true"
    >
      <Icon :name="running ? 'activity' : 'list'" :class="{ 'batch-running': running }" />
      <strong>{{ summary }}</strong>
      <span v-for="state in counts" :key="state.status" class="batch-state" :data-status="state.status">
        {{ state.count }} {{ statusLabel(state.status) }}
      </span>
      <Icon name="chevron-down" class="batch-chevron" :class="{ expanded }" />
    </button>

    <div v-if="waitingApprovals.length" class="batch-approvals">
      <button
        v-for="approval in waitingApprovals"
        :key="approval.toolCallId"
        type="button"
        class="batch-link"
        @click="conversation.showRunApproval(conversationId, runId, approval.toolCallId)"
      >查看审批 · {{ approval.toolName }}</button>
    </div>
    <div v-if="expanded" :id="panelId" class="batch-panel">
      <ul v-if="calls.length" class="batch-calls">
        <li v-for="row in calls.slice(0, shown)" :key="row.key" class="batch-call">
          <button
            type="button"
            class="call-trigger"
            :aria-expanded="detailTarget === row.key"
            @click="detailTarget = detailTarget === row.key ? '' : row.key"
          >
            <span class="call-name">{{ row.call.label || row.call.tool || '工具调用' }}</span>
            <span v-if="reasonLabel(row.call.reason)" class="call-reason">{{ reasonLabel(row.call.reason) }}</span>
            <span class="batch-state" :data-status="displayStatus(row.call)">{{ statusLabel(displayStatus(row.call)) }}</span>
            <span v-if="row.call.durationMs != null" class="call-duration">{{ row.call.durationMs }} ms</span>
            <Icon name="chevron-down" class="batch-chevron" :class="{ expanded: detailTarget === row.key }" />
          </button>
          <div v-if="detailTarget === row.key" class="call-details" :aria-busy="detailLoading">
            <p v-if="detailLoading" role="status">正在读取详情…</p>
            <div v-else-if="detailError" role="alert">
              <p>未能读取工具详情。</p>
              <button type="button" class="batch-link" @click="retryCounter++">重试</button>
            </div>
            <template v-else-if="detail?.input || detail?.output || detail?.error">
              <div v-if="detail.input"><strong>参数</strong><pre>{{ detail.input }}</pre></div>
              <div v-if="detail.output"><strong>结果</strong><pre>{{ detail.output }}</pre></div>
              <div v-if="detail.error"><strong>错误</strong><pre>{{ detail.error }}</pre></div>
            </template>
            <p v-else>这次调用未保存可查看的详情。</p>
          </div>
        </li>
      </ul>
      <button v-if="shown < calls.length" type="button" class="batch-link" @click="shown += pageSize">
        显示更多调用
      </button>
      <button type="button" class="batch-link" @click="emit('view-run')">查看执行详情</button>
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed, ref, useId, watch } from 'vue'
import { RunResultService, type ProgressCallDTO, type ProgressPartDTO, type ProgressToolDetailDTO } from '@/api'
import { useConversationStore } from '@/stores/conversation'
import Icon from './Icon.vue'

const props = defineProps<{
  batches: ProgressPartDTO[]
  conversationId: string
  runId: string
  messageId: string
  needsReview: boolean
}>()
const emit = defineEmits<{ (e: 'view-run'): void }>()
const conversation = useConversationStore()
const panelId = useId()
const trigger = ref<HTMLButtonElement>()
const expanded = ref(false)
const pageSize = 24
const shown = ref(pageSize)
const detailTarget = ref('')
const detail = ref<ProgressToolDetailDTO | undefined>()
const detailLoading = ref(false)
const detailError = ref(false)
const retryCounter = ref(0)
const detailsByBatch = new Map<string, { revision: number; rows: ProgressToolDetailDTO[] }>()

const calls = computed(() => {
  const seen = new Set<string>()
  return props.batches.flatMap((batch) => [...batch.calls].sort((a, b) => a.ordinal - b.ordinal)
    .filter((call) => {
      if (seen.has(call.id)) return false
      seen.add(call.id)
      return true
    })
    .map((call) => ({ key: batch.id + ':' + call.id, batchId: batch.id, revision: batch.revision, call })),
  )
})
const running = computed(() => calls.value.some(({ call }) => call.status === 'running'))
const executed = computed(() => calls.value.filter(({ call }) => call.started).length)
const waitingApprovals = computed(() => conversation.pendingApprovals.filter((approval) =>
  approval.conversationId === props.conversationId && approval.runId === props.runId &&
  !!approval.progressBatchId && !!approval.progressCallId &&
  calls.value.some(({ batchId, call }) => batchId === approval.progressBatchId && call.id === approval.progressCallId),
))
const summary = computed(() => executed.value ? '执行工具 ' + executed.value + ' 次' : '工具批次')
const counts = computed(() => {
  const statuses = ['waiting_approval', 'queued', 'running', 'failed', 'denied', 'not_executed', 'stopped', 'needs_review', 'unknown']
  return statuses.map((status) => ({
    status, count: calls.value.filter(({ call }) =>
      (call.status === 'not_executed' && call.reason === 'denied' ? 'denied' : displayStatus(call)) === status,
    ).length,
  })).filter((state) => state.count > 0)
})
const opened = computed(() => {
  const key = detailTarget.value
  return expanded.value && key ? calls.value.find((row) => row.key === key) : undefined
})

watch([() => props.conversationId, () => props.runId, () => props.messageId], () => {
  collapse()
  detailsByBatch.clear()
})

watch([() => opened.value?.key, () => opened.value?.revision, retryCounter], async (_, _previous, onCleanup) => {
  const row = opened.value
  detail.value = undefined
  detailError.value = false
  detailLoading.value = false
  if (!row) return
  const { conversationId, runId, messageId } = props
  const cached = detailsByBatch.get(row.batchId)
  if (cached?.revision === row.revision) {
    detail.value = cached.rows.find((entry) => entry.callId === row.call.id)
    return
  }
  detailLoading.value = true
  let current = true
  onCleanup(() => { current = false })
  const same = () => current && props.conversationId === conversationId && props.runId === runId &&
    props.messageId === messageId && opened.value?.key === row.key && opened.value?.revision === row.revision
  try {
    const rows = await RunResultService.GetProgressToolDetails(conversationId, runId, messageId, row.batchId)
    if (!same()) return
    const items = rows ?? []
    detailsByBatch.set(row.batchId, { revision: row.revision, rows: items })
    detail.value = items.find((entry) => entry.callId === row.call.id)
  } catch {
    if (same()) detailError.value = true
  } finally {
    if (same()) detailLoading.value = false
  }
})

function collapse(): void {
  expanded.value = false
  detailTarget.value = ''
  shown.value = pageSize
}

function onEscape(event: KeyboardEvent): void {
  if (!expanded.value) return
  event.stopPropagation()
  collapse()
  trigger.value?.focus()
}

function displayStatus(call: ProgressCallDTO): string {
  return call.status === 'unknown' && props.needsReview && 'reviewable' in call && call.reviewable === true
    ? 'needs_review'
    : call.status
}

function statusLabel(status: string): string {
  switch (status) {
    case 'queued': return '待执行'
    case 'waiting_approval': return '等待审批'
    case 'running': return '执行中'
    case 'succeeded': return '已完成'
    case 'failed': return '失败'
    case 'denied': return '审批已拒绝'
    case 'not_executed': return '未执行'
    case 'stopped': return '已停止'
    case 'needs_review': return '待核验'
    case 'unknown': return '结果未知'
    default: return '状态未知'
  }
}

function reasonLabel(reason: string): string {
  switch (reason) {
    case 'denied': return '审批已拒绝'
    case 'blocked': return '受执行规则阻止'
    case 'invalid_request': return '请求无效'
    case 'cancelled_before_start': return '执行前已取消'
    case 'interrupted': return '执行已中断'
    case 'unavailable': return '工具不可用'
    default: return ''
  }
}
</script>

<style scoped>
.progress-tools, .batch-calls, .batch-panel, .call-details { min-width: 0; }
.progress-tools { font-size: var(--w-font-size-sm); color: var(--w-color-text-2); }
.batch-trigger, .call-trigger, .batch-link {
  border: 0;
  border-radius: var(--w-radius-sm);
  background: transparent;
  color: inherit;
  font: inherit;
  text-align: left;
  cursor: pointer;
}
.batch-trigger, .call-trigger { display: flex; flex-wrap: wrap; align-items: center; gap: var(--w-space-1) var(--w-space-2); max-width: 100%; min-height: 28px; padding: var(--w-space-1) var(--w-space-2); }
.batch-trigger:hover, .call-trigger:hover, .batch-link:hover { background: var(--w-color-surface-2); color: var(--w-color-text); }
.batch-trigger:focus-visible, .call-trigger:focus-visible, .batch-link:focus-visible { outline: 1px solid var(--w-color-primary); outline-offset: -1px; }
.batch-chevron { margin-inline-start: auto; transition: transform .15s ease; }
.batch-chevron.expanded { transform: rotate(180deg); }
.batch-state { white-space: nowrap; }
.batch-state[data-status='running'], .batch-state[data-status='waiting_approval'] { color: var(--w-color-info); }
.batch-state[data-status='failed'], .batch-state[data-status='unknown'], .batch-state[data-status='needs_review'], .batch-state[data-status='not_executed'], .batch-state[data-status='denied'] { color: var(--w-color-danger); }
.batch-panel { margin-inline-start: var(--w-space-2); padding-inline-start: var(--w-space-2); border-inline-start: 1px solid var(--w-color-border); }
.batch-calls { list-style: none; padding: 0; margin: 0; }
.call-trigger { width: 100%; }
.call-name { min-width: 0; overflow-wrap: anywhere; }
.call-reason { min-width: 0; overflow-wrap: anywhere; color: var(--w-color-text-3); }
.call-duration { font-variant-numeric: tabular-nums; white-space: nowrap; }
.call-details { margin: var(--w-space-1) var(--w-space-2); padding: var(--w-space-2); border: 1px solid var(--w-color-border); border-radius: var(--w-radius-sm); }
.call-details pre { max-height: 210px; overflow: auto; padding: var(--w-space-1); font: inherit; font-family: var(--w-font-mono); white-space: pre; }
.call-details > div + div { margin-top: var(--w-space-2); }
.batch-link { min-height: 24px; padding: var(--w-space-1) var(--w-space-2); color: var(--w-color-primary); }
.batch-approvals { display: flex; flex-wrap: wrap; margin-inline-start: var(--w-space-2); }
.batch-running { animation: progress-pulse 1.5s ease-in-out infinite; }
@keyframes progress-pulse { 0%, 100% { opacity: .65; } 50% { opacity: 1; } }
@media (prefers-reduced-motion: reduce) {
  .batch-chevron { transition: none; }
  .batch-running { animation: none; }
}
</style>
