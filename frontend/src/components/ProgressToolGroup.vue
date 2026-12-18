<template>
  <section class="progress-tools" :class="{ 'is-headless': !showHeader }" data-progress-anchor @keydown.esc="onEscape">
    <button
      v-if="showHeader"
      ref="trigger"
      type="button"
      class="batch-trigger"
      :aria-expanded="isExpanded"
      :aria-controls="isExpanded ? panelId : undefined"
      @click="toggleExpanded"
    >
      <span class="batch-disclosure">
        <Icon :name="isExpanded ? 'chevron-down' : 'chevron-right'" class="batch-chevron" />
      </span>
      <strong>{{ summary }}</strong>
      <span v-for="state in counts" :key="state.status" class="batch-state" :data-status="state.status">
        {{ state.count }} {{ statusLabel(state.status) }}
      </span>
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
    <div v-if="isExpanded" :id="panelId" class="batch-panel">
      <ul v-if="calls.length" class="batch-calls">
        <li v-for="row in calls.slice(0, shown)" :key="row.key" class="batch-call">
          <button
            type="button"
            class="call-trigger"
            :aria-expanded="detailTarget === row.key"
            @click="detailTarget = detailTarget === row.key ? '' : row.key"
          >
            <Icon :name="toolIconName(row.call.tool)" class="call-icon" />
            <span class="call-name">{{ toolDisplayName(row.call.tool) }}</span>
            <span v-if="callTarget(row.key)" class="call-target" :title="callTarget(row.key)">{{ callTarget(row.key) }}</span>
            <span v-if="reasonLabel(row.call.reason)" class="call-reason">{{ reasonLabel(row.call.reason) }}</span>
            <span class="batch-state" :data-status="displayStatus(row.call)">{{ statusLabel(displayStatus(row.call), row.call.tool) }}</span>
            <span v-if="row.call.durationMs != null" class="call-duration">{{ formatDurationMs(row.call.durationMs) }}</span>
            <Icon :name="detailTarget === row.key ? 'chevron-down' : 'chevron-right'" class="batch-chevron" />
          </button>
          <div v-if="detailTarget === row.key" class="call-details" :aria-busy="detailLoading">
            <p v-if="row.call.tool === 'unknown_tool'" class="call-details-empty">模型请求的工具不在本轮可用列表中，此项未执行。</p>
            <p v-else-if="detailLoading && !shownDetail" role="status">正在读取详情…</p>
            <template v-else-if="shownDetail">
              <div v-if="shownDetail.input && showDetailInput(opened)"><strong>参数</strong><pre>{{ shownDetail.input }}</pre></div>
              <div v-if="shownDetail.output"><strong>结果</strong><pre>{{ shownDetail.output }}</pre></div>
              <div v-if="shownDetail.error"><strong>错误</strong><pre>{{ shownDetail.error }}</pre></div>
            </template>
            <div v-else-if="detailError" role="alert">
              <p>未能读取工具详情。</p>
              <button type="button" class="batch-link" @click="retryCounter++">重试</button>
            </div>
            <p v-else class="call-details-empty">这次调用没有可查看的已保存详情。历史运行需开启“运行轨迹记录”；完全访问运行不会保存原始参数和结果。</p>
          </div>
        </li>
      </ul>
      <button v-if="shown < calls.length" type="button" class="batch-link" @click="shown += pageSize">
        显示更多调用
      </button>
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed, ref, useId, watch } from 'vue'
import { RunResultService, type ProgressCallDTO, type ProgressPartDTO, type ProgressToolDetailDTO } from '@/api'
import { progressExecutionSummary, uniqueProgressCalls, type ProgressCallRow } from '@/composables/progressTools'
import { formatDurationMs, liveToolCallFor, shortToolTarget, toolDisplayName, toolIconName, toolInputIsSummaryOnly, toolInputTarget } from '@/composables/toolPresentation'
import { useConversationStore, type ToolCallState } from '@/stores/conversation'
import Icon from './Icon.vue'

const props = withDefaults(defineProps<{
  batches: ProgressPartDTO[]
  conversationId: string
  runId: string
  messageId: string
  needsReview: boolean
  showHeader?: boolean
  expanded?: boolean
  toolCalls?: ToolCallState[]
  toolCallIndexes?: Record<string, number>
  allowLiveDetails?: boolean
}>(), {
  showHeader: true,
  allowLiveDetails: true,
})
const emit = defineEmits<{
  (e: 'toggle'): void
  (e: 'collapse'): void
}>()
const conversation = useConversationStore()
const panelId = useId()
const trigger = ref<HTMLButtonElement>()
const internalExpanded = ref(false)
const isExpanded = computed(() => props.expanded ?? internalExpanded.value)
const pageSize = 24
const shown = ref(pageSize)
const detailTarget = ref('')
const detail = ref<ProgressToolDetailDTO | undefined>()
const detailLoading = ref(false)
const detailError = ref(false)
const retryCounter = ref(0)
const detailsByBatch = new Map<string, { revision: number; rows: ProgressToolDetailDTO[] }>()

const calls = computed(() => uniqueProgressCalls(props.batches))
const liveCallByKey = computed(() => {
  const used = new Map<string, number>()
  const result = new Map<string, ToolCallState>()
  for (const row of calls.value) {
    const index = props.toolCallIndexes?.[row.key] ?? used.get(row.call.tool) ?? 0
    used.set(row.call.tool, index + 1)
    const live = liveToolCallFor(props.toolCalls, row.call.tool, index)
    if (live) result.set(row.key, live)
  }
  return result
})
const waitingApprovals = computed(() => conversation.pendingApprovals.filter((approval) =>
  approval.conversationId === props.conversationId && approval.runId === props.runId &&
  !!approval.progressBatchId && !!approval.progressCallId &&
  calls.value.some(({ batchId, call }) => batchId === approval.progressBatchId && call.id === approval.progressCallId),
))
const summary = computed(() => progressExecutionSummary(calls.value, false, false))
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
  return isExpanded.value && key ? calls.value.find((row) => row.key === key) : undefined
})
const shownDetail = computed<ProgressToolDetailDTO | undefined>(() => {
  const saved = detail.value
  const live = props.allowLiveDetails ? liveCallByKey.value.get(opened.value?.key ?? '') : undefined
  const input = saved?.input || formatLiveInput(live?.input)
  const rawOutput = saved?.output || live?.output || ''
  const rawError = saved?.error || live?.error || ''
  const wrappedFailure = rawOutput.includes('【工具调用失败】')
  const output = wrappedFailure ? '' : rawOutput
  const failure = rawError || (wrappedFailure ? rawOutput : '')
  const error = friendlyToolFailure(failure, toolInputTarget(live?.input))
  if (!input && !output && !error) return undefined
  return { callId: saved?.callId || live?.toolCallId || '', input, output, error }
})

watch([() => props.conversationId, () => props.runId, () => props.messageId], () => {
  internalExpanded.value = false
  detailTarget.value = ''
  shown.value = pageSize
  detailsByBatch.clear()
})

watch(isExpanded, (value) => {
  if (!value) {
    detailTarget.value = ''
    shown.value = pageSize
  }
})

watch([() => opened.value?.key, () => opened.value?.revision, retryCounter], async (_, _previous, onCleanup) => {
  const row = opened.value
  detail.value = undefined
  detailError.value = false
  detailLoading.value = false
  if (!row || row.call.tool === 'unknown_tool') return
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

function toggleExpanded(): void {
  if (props.expanded !== undefined) {
    emit('toggle')
    return
  }
  internalExpanded.value = !internalExpanded.value
}

function collapse(): void {
  if (props.expanded !== undefined) {
    emit('collapse')
    return
  }
  internalExpanded.value = false
  detailTarget.value = ''
  shown.value = pageSize
}

function onEscape(event: KeyboardEvent): void {
  if (!isExpanded.value || props.expanded !== undefined) return
  event.stopPropagation()
  collapse()
  trigger.value?.focus()
}

function formatLiveInput(input: unknown): string {
  if (input == null) return ''
  if (typeof input === 'string') return input
  try {
    return JSON.stringify(input, null, 2)
  } catch {
    return String(input)
  }
}

function friendlyToolFailure(text: string, target: string): string {
  if (!text) return ''
  if (text.includes('文件不存在') && target) return `文件不存在: ${target}`
  const marker = text.lastIndexOf('err=')
  if (marker >= 0) {
    const extracted = text.slice(marker + 4).split('\\n')[0].trim()
    if (extracted) return extracted
  }
  return text.replace(/^【工具调用失败】[^:]+:\s*/, '').trim()
}

function callTarget(key: string): string {
  const target = toolInputTarget(liveCallByKey.value.get(key)?.input)
  return target ? shortToolTarget(target) : ''
}

function showDetailInput(row?: ProgressCallRow): boolean {
  if (!row) return false
  const live = liveCallByKey.value.get(row.key)
  return !toolInputIsSummaryOnly(live?.input ?? shownDetail.value?.input)
}

function displayStatus(call: ProgressCallDTO): string {
  return call.status === 'unknown' && props.needsReview && 'reviewable' in call && call.reviewable === true
    ? 'needs_review'
    : call.status
}

function statusLabel(status: string, tool?: string): string {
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
    case 'unknown': return tool === 'shell_exec' ? '命令超时' : '结果未完成'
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
    case 'run_failed': return '执行失败前未启动'
    case 'run_ended': return '本轮结束前未启动'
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
.batch-trigger, .call-trigger { display: flex; flex-wrap: wrap; align-items: center; gap: var(--w-space-1) var(--w-space-2); width: 100%; max-width: 100%; min-height: 28px; padding: 0; }
.batch-trigger { min-height: 32px; }
.batch-link:hover { color: var(--w-color-link); }
.batch-trigger:focus-visible, .call-trigger:focus-visible, .batch-link:focus-visible { outline: 1px solid var(--w-color-primary); outline-offset: -1px; }
.batch-trigger strong { font-size: var(--w-font-size); }
.batch-disclosure { display: inline-flex; align-items: center; justify-content: center; width: 20px; height: 20px; flex-shrink: 0; }
.batch-chevron { font-size: 14px; flex-shrink: 0; }
.call-trigger .batch-chevron { margin-inline-start: 0; }
.call-trigger .batch-state { margin-inline-start: auto; }
.call-icon { flex-shrink: 0; font-size: 16px; color: var(--w-color-text-3); }
.batch-state { white-space: nowrap; }
.batch-state[data-status='running'] { color: var(--w-color-info-text); }
.batch-state[data-status='waiting_approval'] { color: var(--w-color-warning-text); }
.batch-state[data-status='failed'], .batch-state[data-status='not_executed'], .batch-state[data-status='denied'] { color: var(--w-color-danger-text); }
.batch-state[data-status='unknown'], .batch-state[data-status='needs_review'] { color: var(--w-color-warning-text); }
.batch-panel { margin-inline-start: var(--w-space-6); }
.progress-tools.is-headless .batch-panel,
.progress-tools.is-headless .batch-approvals { margin-inline-start: 0; }
.batch-calls { list-style: none; padding: 0; margin: 0; }
.call-trigger { width: 100%; min-height: 32px; padding: var(--w-space-1) 0; }
.call-name { min-width: 0; overflow-wrap: anywhere; font-size: var(--w-font-size); font-weight: 500; }
.call-target { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; color: var(--w-color-text-3); }
.call-reason { min-width: 0; overflow-wrap: anywhere; color: var(--w-color-text-3); }
.call-duration { font-variant-numeric: tabular-nums; white-space: nowrap; }
.call-details { margin: var(--w-space-1) 0 var(--w-space-2); padding: var(--w-space-2); border: 1px solid var(--w-color-border); border-radius: var(--w-radius-sm); }
.call-details pre { max-height: 240px; overflow: auto; padding: var(--w-space-1); font: inherit; font-family: var(--w-font-mono); white-space: pre; }
.call-details-empty { margin: 0; color: var(--w-color-text-2); line-height: 1.6; }
.call-details > div + div { margin-top: var(--w-space-2); }
.batch-link { min-height: 24px; padding: var(--w-space-1) 0; color: var(--w-color-link); }
.batch-approvals { display: flex; flex-wrap: wrap; margin-inline-start: var(--w-space-6); }
</style>
