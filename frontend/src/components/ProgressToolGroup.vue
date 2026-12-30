<template>
  <section class="progress-tools" data-progress-anchor @keydown.esc="onEscape">
    <template v-if="expanded">
      <button
        v-if="grouped"
        type="button"
        class="call-group-trigger"
        :aria-expanded="groupExpanded"
        :aria-controls="groupExpanded ? panelId : undefined"
        @click="groupExpanded = !groupExpanded"
      >
        <Icon :name="toolIconName(groupTool)" class="call-icon" />
        <span class="call-name">{{ toolDisplayName(groupTool) }}</span>
        <span class="call-count">×{{ calls.length }}</span>
        <span v-for="state in counts" :key="state.key" class="batch-state" :data-status="state.status">
          {{ state.count }} 项{{ state.label || statusLabel(state.status, groupTool) }}
        </span>
        <Icon :name="groupExpanded ? 'chevron-down' : 'chevron-right'" class="batch-chevron" />
      </button>
      <div v-if="!grouped || groupExpanded" :id="panelId" class="batch-panel" :class="{ 'is-grouped': grouped }">
        <ul v-if="calls.length" class="batch-calls">
          <li v-for="row in calls.slice(0, shown)" :key="row.key" class="batch-call">
            <button
              type="button"
              class="call-trigger"
              :aria-expanded="detailTarget === row.key"
              :aria-label="grouped ? callAriaLabel(row) : undefined"
              @click="detailTarget = detailTarget === row.key ? '' : row.key"
            >
              <Icon :name="toolIconName(row.call.tool)" class="call-icon" />
              <span v-if="!grouped" class="call-name">{{ callDisplayName(row) }}</span>
              <span v-if="callTarget(row)" class="call-target" :title="callTarget(row)">{{ callTarget(row) }}</span>
              <span v-if="reasonLabel(row.call.reason)" class="call-reason">{{ reasonLabel(row.call.reason) }}</span>
              <span v-if="!reasonLabel(row.call.reason)" class="batch-state" :data-status="displayStatus(row.call)">{{ statusLabel(displayStatus(row.call), row.call.tool) }}</span>
              <span v-if="row.call.durationMs != null" class="call-duration">{{ formatDurationMs(row.call.durationMs) }}</span>
              <Icon :name="detailTarget === row.key ? 'chevron-down' : 'chevron-right'" class="batch-chevron" />
            </button>
            <div v-if="detailTarget === row.key" class="call-details" :class="{ 'is-file-diff': showFileDiff }" :aria-busy="detailLoading">
              <p v-if="row.call.tool === 'unknown_tool'" class="call-details-empty">模型请求的工具不在本轮可用列表中，此项未执行。</p>
              <p v-else-if="detailLoading && !shownDetail" role="status">{{ isSuccessfulFileWrite ? '正在读取差异…' : '正在读取详情…' }}</p>
              <template v-else-if="shownDetail">
                <div v-if="showFileDiff && fileDiff" class="call-file-diff">
                  <div class="diff-heading">
                    <strong>文件差异</strong>
                    <span :title="fileDiffPath">{{ fileDiffPath }}</span>
                  </div>
                  <DiffBody :key="fileDiffKey" :conversation-id="conversationId" :file="fileDiff" :run-id="runId" />
                </div>
                <template v-else>
                  <div v-if="shownDetail.error"><strong>错误</strong><LongTextPreview :text="shownDetail.error" /></div>
                  <p v-else-if="isSuccessfulFileWrite" class="call-details-empty">未能读取文件差异。</p>
                  <template v-else>
                    <div v-if="!isFileWriteCall && shownDetail.input && showDetailInput(opened)"><strong>参数</strong><LongTextPreview :text="shownDetail.input" /></div>
                    <div v-if="shownDetail.output"><strong>结果</strong><LongTextPreview :text="shownDetail.output" /></div>
                  </template>
                </template>
              </template>
              <div v-else-if="detailError" role="alert">
                <p>{{ isSuccessfulFileWrite ? '未能读取文件差异。' : '未能读取工具详情。' }}</p>
                <button type="button" class="batch-link" @click="retryCounter++">重试</button>
              </div>
              <p v-else-if="isSuccessfulFileWrite" class="call-details-empty">未能读取文件差异。</p>
              <p v-else class="call-details-empty">这次调用没有可查看的已保存详情。该记录可能已超过保留期，或本次调用未产生可保存的参数与结果。</p>
            </div>
          </li>
        </ul>
        <button v-if="shown < calls.length" type="button" class="batch-link" @click="shown += pageSize">
          显示更多调用
        </button>
      </div>
    </template>
  </section>
</template>

<script setup lang="ts">
import { computed, ref, useId, watch } from 'vue'
import { RunResultService, type ProgressCallDTO, type ProgressToolDetailDTO } from '@/api'
import type { ReviewFile } from '@/composables/reviewDiff'
import type { ProgressCallRow } from '@/composables/progressTools'
import { formatDurationMs, liveToolCallFor, toolCallTarget, toolDisplayName, toolIconName, toolInputIsSummaryOnly, toolInputTarget } from '@/composables/toolPresentation'
import type { ToolCallState } from '@/stores/conversation'
import DiffBody from './DiffBody.vue'
import Icon from './Icon.vue'
import LongTextPreview from './LongTextPreview.vue'
const props = withDefaults(defineProps<{
  rows: ProgressCallRow[]
  conversationId: string
  runId: string
  messageId: string
  needsReview: boolean
  expanded: boolean
  toolCalls?: ToolCallState[]
  toolCallIndexes?: Record<string, number>
  allowLiveDetails?: boolean
}>(), {
  allowLiveDetails: true,
})
const panelId = useId()
const groupExpanded = ref(false)
const pageSize = 24
const shown = ref(pageSize)
const detailTarget = ref('')
const detail = ref<ProgressToolDetailDTO | undefined>()
const detailLoading = ref(false)
const detailError = ref(false)
const retryCounter = ref(0)
const detailsByBatch = new Map<string, { revision: number; rows: ProgressToolDetailDTO[] }>()

const calls = computed(() => props.rows)
// 相邻同名调用已在布局层归并；只有两条及以上才收成计数行，单条调用保持原样。
const grouped = computed(() => {
  const tool = calls.value[0]?.call.tool
  return calls.value.length > 1 && !!tool && calls.value.every((row) => row.call.tool === tool)
})
const groupTool = computed(() => calls.value[0]?.call.tool ?? '')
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
interface GroupCount {
  key: string
  status: string
  label?: string
  count: number
}
const countOrder = [
  'waiting_approval', 'queued', 'running', 'failed', 'denied',
  'reason:rejected', 'reason:blocked', 'reason:invalid_request', 'reason:cancelled_before_start',
  'reason:interrupted', 'reason:unavailable', 'reason:run_failed', 'reason:run_ended', 'reason:not_started',
  'not_executed', 'stopped', 'needs_review', 'unknown',
]
const counts = computed<GroupCount[]>(() => {
  const buckets = new Map<string, GroupCount>()
  for (const { call } of calls.value) {
    let key = displayStatus(call)
    let status = key
    let label: string | undefined
    if (call.status === 'denied' || (call.status === 'not_executed' && reasonLabel(call.reason))) {
      const reason = call.reason || 'denied'
      label = reasonLabel(reason)
      key = reason === 'denied' ? 'denied' : `reason:${reason}`
      status = reason === 'denied' ? 'denied' : 'not_executed'
    }
    const bucket = buckets.get(key) ?? { key, status, label, count: 0 }
    bucket.count += 1
    buckets.set(key, bucket)
  }
  return [...buckets.values()].sort((a, b) => {
    const rankA = countOrder.indexOf(a.key)
    const rankB = countOrder.indexOf(b.key)
    return (rankA < 0 ? countOrder.length : rankA) - (rankB < 0 ? countOrder.length : rankB)
  })
})
const opened = computed(() => {
  const key = detailTarget.value
  return props.expanded && key ? calls.value.find((row) => row.key === key) : undefined
})
const shownDetail = computed<ProgressToolDetailDTO | undefined>(() => {
  const saved = detail.value
  const live = props.allowLiveDetails ? liveCallByKey.value.get(opened.value?.key ?? '') : undefined
  const input = saved?.input || formatLiveInput(live?.input)
  const rawOutput = saved?.output || live?.output || ''
  const rawError = saved?.error || live?.error || ''
  const wrappedFailure = rawOutput.includes('[工具调用失败]') || rawOutput.includes('【工具调用失败】')
  const output = wrappedFailure ? '' : rawOutput
  const failure = rawError || (wrappedFailure ? rawOutput : '')
  const error = friendlyToolFailure(failure, toolInputTarget(live?.input))
  if (!input && !output && !error) return undefined
  return { callId: saved?.callId || live?.toolCallId || '', input, output, error }
})

const fileWriteTools = new Set(['file_write', 'write_file', 'create_file', 'edit', 'apply_patch'])
const isFileWriteCall = computed(() => !!opened.value && fileWriteTools.has(opened.value.call.tool))
const isSuccessfulFileWrite = computed(() => !!opened.value && isFileWriteCall.value &&
  displayStatus(opened.value.call) === 'succeeded')
const fileDiffPath = computed(() => {
  if (!isSuccessfulFileWrite.value || !opened.value) return ''
  const live = liveCallByKey.value.get(opened.value.key)
  return toolInputTarget(live?.input) || toolInputTarget(shownDetail.value?.input)
})
const showFileDiff = computed(() => !!fileDiffPath.value)
const fileDiff = computed<ReviewFile | undefined>(() => fileDiffPath.value
  ? { path: fileDiffPath.value, category: 'snapshot', status: 'M' }
  : undefined)
const fileDiffKey = computed(() => `${props.conversationId}:${props.runId}:${opened.value?.key ?? ''}:${opened.value?.revision ?? 0}:${fileDiffPath.value}`)

watch([() => props.conversationId, () => props.runId, () => props.messageId], () => {
  groupExpanded.value = false
  detailTarget.value = ''
  shown.value = pageSize
  detailsByBatch.clear()
})

watch(() => props.expanded, (value) => {
  if (!value) {
    detailTarget.value = ''
    shown.value = pageSize
  }
})

watch(groupExpanded, (value) => {
  if (!value) detailTarget.value = ''
})

// 已打开的详情所在调用被后续同类调用收进计数行时保持可见，不把用户正在看的内容折起来。
watch(grouped, (value) => {
  if (value && detailTarget.value) groupExpanded.value = true
})

watch([() => opened.value?.key, () => opened.value?.revision, retryCounter], async (_, _previous, onCleanup) => {
  const row = opened.value
  detail.value = undefined
  detailError.value = false
  detailLoading.value = false
  if (!row || row.call.tool === 'unknown_tool') return
  if (isSuccessfulFileWrite.value && fileDiffPath.value) return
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

function onEscape(event: KeyboardEvent): void {
  if (!groupExpanded.value) return
  event.stopPropagation()
  groupExpanded.value = false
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
    const extracted = text.slice(marker + 4).split(/\r?\n/)[0].trim()
    if (extracted) return extracted
  }
  return text.replace(/^(?:\[工具调用失败\]|【工具调用失败】)\s*[^:]+:\s*/, '').trim()
}

function callAriaLabel(row: ProgressCallRow): string {
  const status = reasonLabel(row.call.reason) || statusLabel(displayStatus(row.call), row.call.tool)
  return [callDisplayName(row), callTarget(row), status].filter(Boolean).join('，')
}

function callDisplayName(row: ProgressCallRow): string {
  const live = liveCallByKey.value.get(row.key)
  const saved = opened.value?.key === row.key ? shownDetail.value?.input : undefined
  return toolDisplayName(row.call.tool, live?.input ?? saved)
}

function callTarget(row: ProgressCallRow): string {
  const live = liveCallByKey.value.get(row.key)
  return toolCallTarget(row.call.tool, live?.input, live?.output)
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
    case 'not_started': return '调用未开始'
    case 'rejected': return '写前被拒绝'
    default: return ''
  }
}
</script>

<style scoped>
.progress-tools, .batch-calls, .batch-panel, .call-details { min-width: 0; }
.progress-tools { font-size: var(--w-font-size-sm); color: var(--w-color-text-2); }
.call-group-trigger, .call-trigger, .batch-link {
  border: 0;
  border-radius: var(--w-radius-sm);
  background: transparent;
  color: inherit;
  font: inherit;
  text-align: left;
  cursor: pointer;
}
.call-group-trigger, .call-trigger { display: flex; flex-wrap: wrap; align-items: center; gap: var(--w-space-1) var(--w-space-2); width: 100%; max-width: 100%; min-height: 28px; padding: 0; }
.call-group-trigger { min-height: 32px; }
.batch-link:hover { color: var(--w-color-link); }
.call-group-trigger:focus-visible, .call-trigger:focus-visible, .batch-link:focus-visible { outline: 1px solid var(--w-color-primary); outline-offset: -1px; }
.call-count { font-variant-numeric: tabular-nums; color: var(--w-color-text-3); }
.batch-chevron { font-size: 14px; flex-shrink: 0; }
.call-trigger .batch-chevron { margin-inline-start: 0; }
.call-trigger .batch-state { margin-inline-start: auto; }
.call-group-trigger .batch-chevron { margin-inline-start: auto; }
.call-icon { flex-shrink: 0; font-size: 16px; color: var(--w-color-text-3); }
.batch-state { white-space: nowrap; }
.batch-state[data-status='running'] { color: var(--w-color-info-text); }
.batch-state[data-status='waiting_approval'] { color: var(--w-color-warning-text); }
.batch-state[data-status='failed'] { color: var(--w-color-danger-text); }
.batch-state[data-status='not_executed'], .batch-state[data-status='denied'] { color: var(--w-color-text-3); }
.batch-state[data-status='unknown'], .batch-state[data-status='needs_review'] { color: var(--w-color-warning-text); }
.batch-panel { margin-inline-start: 0; }
.batch-panel.is-grouped { margin-inline-start: var(--w-space-6); }
.batch-calls { list-style: none; padding: 0; margin: 0; }
.call-trigger { width: 100%; min-height: 32px; padding: var(--w-space-1) 0; }
.call-name { min-width: 0; overflow-wrap: anywhere; font-size: var(--w-font-size); font-weight: 500; }
.call-target { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; color: var(--w-color-text-3); }
.call-reason { min-width: 0; overflow-wrap: anywhere; color: var(--w-color-text-3); }
.call-duration { font-variant-numeric: tabular-nums; white-space: nowrap; }
.call-details { margin: var(--w-space-1) 0 var(--w-space-2); padding: var(--w-space-2); border: 1px solid var(--w-color-border); border-radius: var(--w-radius-sm); }
.call-details.is-file-diff { padding: 0; overflow: hidden; }
.diff-heading { display: flex; align-items: baseline; gap: var(--w-space-2); padding: var(--w-space-2) var(--w-space-3); border-bottom: 1px solid var(--w-color-border); background: var(--w-color-surface-2); }
.diff-heading strong { flex-shrink: 0; font-size: var(--w-font-size-sm); font-weight: 600; }
.diff-heading span { min-width: 0; overflow: hidden; color: var(--w-color-text-3); font-family: var(--w-font-mono); font-size: var(--w-font-size-xs); text-overflow: ellipsis; white-space: nowrap; }
.call-details.is-file-diff :deep(.code) { max-height: 320px; overflow: auto; border-bottom: 0; }
.call-details-empty { margin: 0; color: var(--w-color-text-2); line-height: 1.6; }
.call-details > div + div { margin-top: var(--w-space-2); }
.batch-link { min-height: 24px; padding: var(--w-space-1) 0; color: var(--w-color-link); }
</style>
