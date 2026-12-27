<template>
  <section ref="panel" class="context-panel" aria-label="对话上下文" @scroll.passive="rememberScroll">
    <header class="context-heading">
      <div>
        <h2>上下文</h2>
        <p :title="conversationTitle">{{ conversationTitle }}</p>
      </div>
      <n-button size="tiny" quaternary :loading="loading" @click="refresh">刷新</n-button>
    </header>
    <p v-if="error" class="context-notice" role="alert">{{ error }}</p>
    <p v-else-if="loading && !data" class="context-notice" role="status">正在读取对话指标…</p>

    <section ref="contextSection" class="context-section" aria-label="当前上下文窗口">
      <h3 tabindex="-1">当前上下文窗口</h3>
      <template v-if="context">
        <div class="context-source">
          <strong>{{ providerLabel(context.providerId) }} · {{ context.model || '模型未知' }}</strong>
          <small>{{ metricTime(context.atMs) }}</small>
        </div>
        <p v-if="differentModel" class="context-note">这是最近一次实际请求的模型。当前所选模型暂无新的请求快照。</p>
        <p v-else-if="!context.requestId && isMeasured(context.windowTokens)" class="context-note">当前显示已配置的模型窗口。输入量从实际请求记录取得。</p>
        <div v-if="percentage !== undefined" class="context-occupancy">
          <span>{{ metricNumber(context.inputTokens) }} / {{ metricNumber(context.windowTokens) }} Token</span>
          <strong>{{ metricNumber(percentage) }}%</strong>
          <div class="context-meter" role="meter" aria-label="模型上下文占用" :aria-valuenow="Math.min(100, percentage)"
            :aria-valuetext="metricNumber(percentage) + '%'" aria-valuemin="0" aria-valuemax="100">
            <span :style="{ width: Math.min(100, percentage) + '%' }"></span>
          </div>
        </div>
        <dl class="context-fields">
          <div><dt>窗口上限</dt><dd>{{ metricNumber(context.windowTokens) }}</dd></div>
          <div v-if="isMeasured(context.inputLimitTokens)"><dt>独立输入上限</dt><dd>{{ metricNumber(context.inputLimitTokens) }}</dd></div>
          <div><dt>已用输入</dt><dd>{{ metricNumber(context.inputTokens) }}</dd></div>
          <div><dt>输入来源</dt><dd>{{ inputSource(context.source) }}</dd></div>
          <div><dt>上限来源</dt><dd>{{ windowSource(context.windowSource) }}</dd></div>
          <div v-if="isMeasured(context.estimatedInputTokens)"><dt>准备时估算</dt><dd>{{ metricNumber(context.estimatedInputTokens) }}</dd></div>
          <div v-if="isMeasured(context.reportedInputTokens)"><dt>已上报输入</dt><dd>{{ metricNumber(context.reportedInputTokens) }}</dd></div>
          <div><dt>预留输出</dt><dd>{{ metricNumber(context.reservedOutputTokens) }}</dd></div>
          <div><dt>可用余量</dt><dd>{{ metricNumber(context.remainingTokens) }}</dd></div>
          <div><dt>压缩</dt><dd>{{ compressionLabel(context.compression) }}</dd></div>
          <div v-if="context.requestId"><dt>请求状态</dt><dd>{{ responseStatus(context.status) }}</dd></div>
          <div v-if="context.requestId"><dt>请求</dt><dd class="context-id" :title="context.requestId">{{ shortId(context.requestId) }}</dd></div>
        </dl>
        <button v-if="context.runId" type="button" class="context-link" @click="openRun(context.runId)">查看来源执行</button>
      </template>
      <p v-else class="context-note">暂无实际模型请求的上下文记录。</p>
    </section>

    <section ref="sessionSection" class="context-section" aria-label="对话累计用量">
      <h3 tabindex="-1">对话累计用量</h3>
      <template v-if="session">
        <dl class="context-fields">
          <div><dt>Token 合计</dt><dd>{{ metricNumber(session.totalTokens) }}</dd></div>
          <div><dt>输入</dt><dd>{{ metricNumber(session.inputTokens) }}</dd></div>
          <div><dt>输出</dt><dd>{{ metricNumber(session.outputTokens) }}</dd></div>
          <div v-if="isMeasured(session.cachedReadTokens)"><dt>缓存读取</dt><dd>{{ metricNumber(session.cachedReadTokens) }}</dd></div>
          <div v-if="isMeasured(session.cacheWriteTokens)"><dt>缓存写入</dt><dd>{{ metricNumber(session.cacheWriteTokens) }}</dd></div>
          <div v-if="isMeasured(session.reasoningTokens)"><dt>推理</dt><dd>{{ metricNumber(session.reasoningTokens) }}</dd></div>
          <div v-if="isMeasured(session.cacheHitPercent)"><dt>缓存命中率</dt><dd>{{ metricNumber(session.cacheHitPercent) }}%</dd></div>
          <div><dt>已记录请求</dt><dd>{{ metricNumber(session.recordedRequests) }}</dd></div>
          <div v-if="session.incompleteRequests"><dt>用量不完整</dt><dd>{{ metricNumber(session.incompleteRequests) }}</dd></div>
          <div v-if="session.legacyRecords"><dt>纳入的旧记录</dt><dd>{{ metricNumber(session.legacyRecords) }}</dd></div>
          <div v-if="session.unpricedRequests"><dt>未计价请求</dt><dd>{{ metricNumber(session.unpricedRequests) }}</dd></div>
          <div v-for="cost in session.costs" :key="cost.currency"><dt>{{ cost.currency }} 费用估算</dt><dd>{{ metricCost(cost.amount, cost.currency) }}</dd></div>
          <div v-if="isMeasured(session.legacyCostUnknownCurrency)"><dt>旧费用估算（币种未知）</dt><dd>{{ metricCost(session.legacyCostUnknownCurrency, '') }}</dd></div>
          <div v-if="session.legacyCostUnknownCurrencyRecords"><dt>币种未知的旧计价记录</dt><dd>{{ metricNumber(session.legacyCostUnknownCurrencyRecords) }} 条</dd></div>
        </dl>
        <p v-if="session.incompleteRequests || session.legacyRecords || session.unpricedRequests" class="context-note">
          用量合计覆盖已记录字段。费用按各币种已计价部分估算。
        </p>
        <details v-if="session.sources?.length" class="context-sources">
          <summary>按来源和模型查看</summary>
          <ul>
            <li v-for="source in session.sources" :key="JSON.stringify([source.source, source.purpose, source.providerId, source.model])">
              <strong>{{ providerLabel(source.providerId) }} · {{ source.model || '模型未知' }}</strong>
              <span>{{ runSourceLabel(source.source, source.purpose) }} · {{ metricNumber(source.recordedRequests) }} 次请求</span>
              <span>输入 {{ metricNumber(source.inputTokens) }} · 输出 {{ metricNumber(source.outputTokens) }}</span>
            </li>
          </ul>
        </details>
      </template>
      <p v-else class="context-note">暂无已记录用量。</p>
    </section>

    <section class="context-section" aria-label="最近一次响应">
      <h3>最近一次响应</h3>
      <template v-if="recent">
        <div class="context-source">
          <strong>{{ providerLabel(recent.providerId) }} · {{ recent.model || '模型未知' }}</strong>
          <small>{{ metricTime(recent.atMs) }}</small>
        </div>
        <dl class="context-fields">
          <div><dt>状态</dt><dd>{{ responseStatus(recent.status) }}</dd></div>
          <div><dt>输入</dt><dd>{{ metricNumber(recent.inputTokens, '未上报') }}</dd></div>
          <div><dt>缓存读取</dt><dd>{{ metricNumber(recent.cachedReadTokens, '未上报') }}</dd></div>
          <div><dt>缓存写入</dt><dd>{{ metricNumber(recent.cacheWriteTokens, '未上报') }}</dd></div>
          <div><dt>输出</dt><dd>{{ metricNumber(recent.outputTokens, '未上报') }}</dd></div>
          <div><dt>其中推理</dt><dd>{{ metricNumber(recent.reasoningTokens, '未上报') }}</dd></div>
          <div><dt>缓存命中率</dt><dd>{{ isMeasured(recent.cacheHitPercent) ? metricNumber(recent.cacheHitPercent) + '%' : '未上报' }}</dd></div>
          <div v-if="recent.requestId"><dt>请求</dt><dd class="context-id" :title="recent.requestId">{{ shortId(recent.requestId) }}</dd></div>
        </dl>
        <button v-if="recent.runId" type="button" class="context-link" @click="openRun(recent.runId)">查看来源执行</button>
      </template>
      <p v-else class="context-note">尚无已收到的模型响应。</p>
    </section>

    <section class="context-section" aria-label="已记录消息">
      <h3>已记录消息</h3>
      <div class="context-filters" role="group" aria-label="筛选记录类型">
        <button v-for="filter in historyFilters" :key="filter.role" type="button" :aria-pressed="filter.role === historyRole"
          @click="setHistoryRole(filter.role)">
          {{ filter.label }}<span v-if="filter.role && history"> {{ historyCounts[filter.role] }}</span>
        </button>
      </div>
      <p v-if="historyError" class="context-notice" role="alert">{{ historyError }}</p>
      <p v-else-if="historyLoading" class="context-note" role="status">正在读取记录…</p>
      <p v-else-if="!history?.items.length" class="context-note">暂无该类型的记录。</p>
      <ul v-else class="context-history">
        <li v-for="item in history.items" :key="item.id">
          <div class="history-row">
            <strong>{{ historyRoleLabel(item.role) }}</strong>
            <small>{{ metricTime(item.createdAt) }}</small>
          </div>
          <p>{{ item.text }}</p>
          <button v-if="item.role !== 'tool' && item.messageId" type="button" class="context-link" @click="viewMessage(item.messageId)">查看消息</button>
          <button v-else-if="item.runId" type="button" class="context-link" @click="openRun(item.runId)">查看执行</button>
        </li>
      </ul>
      <div v-if="historyPage > 0 || (history?.total ?? 0) > pageSize" class="context-pagination" aria-label="历史分页">
        <n-button size="tiny" quaternary :disabled="historyLoading || historyPage === 0" @click="changePage(-1)">上一页</n-button>
        <span>第 {{ historyPage + 1 }} 页</span>
        <n-button size="tiny" quaternary :disabled="historyLoading || !canNext" @click="changePage(1)">下一页</n-button>
      </div>
    </section>
  </section>
</template>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue'
import { ChatService } from '@/api'
import { useMessageJump } from '@/composables/useMessageJump'
import { contextPercent, isMeasured, metricCost, metricNumber, metricTime } from '@/composables/observabilityFormat'
import { useConfigStore } from '@/stores/config'
import { useConversationStore } from '@/stores/conversation'
import { useConversationObservabilityStore, type ConversationContextPage } from '@/stores/conversationObservability'
import { useWorkspaceStore, type ContextHistoryRole } from '@/stores/workspace'

const props = defineProps<{ conversationId: string; visible: boolean }>()
const observability = useConversationObservabilityStore()
const conversations = useConversationStore()
const config = useConfigStore()
const workspace = useWorkspaceStore()
const { request: requestMessageJump } = useMessageJump()
const panel = ref<HTMLElement>()
const contextSection = ref<HTMLElement>()
const sessionSection = ref<HTMLElement>()
const pageSize = 20
const history = ref<ConversationContextPage>()
const historyLoading = ref(false)
const historyError = ref('')
let historyRequest = 0

const data = computed(() => observability.data?.conversationId === props.conversationId ? observability.data : undefined)
const context = computed(() => data.value?.context)
const session = computed(() => data.value?.session)
const recent = computed(() => data.value?.recent)
const loading = computed(() => observability.conversationId === props.conversationId && observability.loading)
const error = computed(() => observability.conversationId === props.conversationId ? observability.error : '')
const conversationTitle = computed(() => conversations.conversations.find((row) => row.id === props.conversationId)?.title || '对话')
const differentModel = computed(() => !!context.value?.modelRef && !!observability.selectedModelRef &&
  context.value.modelRef !== observability.selectedModelRef,
)
const percentage = computed(() => contextPercent(context.value))
const historyRole = computed(() => workspace.contextView.historyRole)
const historyPage = computed(() => workspace.contextView.historyPage)
const canNext = computed(() => (historyPage.value + 1) * pageSize < (history.value?.total ?? 0))
const historyCounts = computed(() => ({
  user: history.value?.userCount ?? 0,
  assistant: history.value?.assistantCount ?? 0,
  tool: history.value?.toolCount ?? 0,
}))
const historyFilters: { role: ContextHistoryRole; label: string }[] = [
  { role: '', label: '全部' }, { role: 'user', label: '用户' },
  { role: 'assistant', label: '助手' }, { role: 'tool', label: '工具' },
]

watch([() => props.conversationId, () => props.visible, historyRole, historyPage], () => {
  if (!props.visible) {
    historyRequest++
    return
  }
  void loadHistory()
}, { immediate: true })

watch([() => workspace.contextView.navigation, () => props.visible, () => props.conversationId], async ([navigation, visible, conversationId]) => {
  if (!visible) return
  await nextTick()
  if (!panel.value || !props.visible || props.conversationId !== conversationId || workspace.activeConversationId !== conversationId) return
  if (workspace.contextView.navigationApplied !== navigation) {
    workspace.contextView.navigationApplied = navigation
    const target = workspace.contextView.section === 'session' ? sessionSection.value : contextSection.value
    const delta = target && target.getBoundingClientRect().top - panel.value.getBoundingClientRect().top
    if (delta != null) panel.value.scrollTop += delta
    target?.querySelector('h3')?.focus({ preventScroll: true })
  } else {
    panel.value.scrollTop = workspace.contextView.scrollTop
  }
}, { immediate: true, flush: 'post' })

onBeforeUnmount(() => { historyRequest++ })

function rememberScroll(): void {
  if (props.visible && panel.value && workspace.activeConversationId === props.conversationId) {
    workspace.contextView.scrollTop = panel.value.scrollTop
  }
}

async function loadHistory(): Promise<void> {
  const { conversationId } = props
  const role = historyRole.value
  const page = historyPage.value
  const request = ++historyRequest
  const current = () => request === historyRequest && props.visible && props.conversationId === conversationId &&
    historyRole.value === role && historyPage.value === page
  history.value = undefined
  historyLoading.value = true
  historyError.value = ''
  try {
    const result = await ChatService.ListConversationContextEntries(conversationId, role, page * pageSize, pageSize)
    if (current()) history.value = result ?? undefined
  } catch (cause: unknown) {
    if (current()) historyError.value = cause instanceof Error ? cause.message : String(cause)
  } finally {
    if (current()) historyLoading.value = false
  }
}

function refresh(): void {
  void observability.refresh(true)
  if (props.visible) void loadHistory()
}

function setHistoryRole(role: ContextHistoryRole): void {
  if (workspace.activeConversationId !== props.conversationId) return
  workspace.contextView.historyRole = role
  workspace.contextView.historyPage = 0
}

function changePage(delta: number): void {
  if (workspace.activeConversationId !== props.conversationId || historyLoading.value) return
  if (delta > 0 && !canNext.value) return
  workspace.contextView.historyPage = Math.max(0, historyPage.value + delta)
}

function viewMessage(messageId: string): void {
  if (conversations.activeId !== props.conversationId || !messageId) return
  workspace.setMobilePane('chat')
  requestMessageJump(messageId)
}

function openRun(runId: string): void {
  if (conversations.activeId === props.conversationId) workspace.openRun(runId)
}

function providerLabel(providerId: string): string {
  return config.providers.find((provider) => provider.id === providerId)?.name || providerId || '供应商未知'
}

function shortId(id: string): string {
  return id.length > 14 ? id.slice(0, 8) + '…' + id.slice(-4) : id
}

function inputSource(source: string): string {
  if (source === 'reported') return '供应商上报'
  if (source === 'estimated') return '本地估算'
  return '未记录'
}

function windowSource(source: string): string {
  if (source === 'configured') return '模型配置'
  if (source === 'provider') return '供应商公布'
  return '未记录'
}

function compressionLabel(status: string): string {
  switch (status) {
    case 'applied':
    case 'compressed': return '已压缩'
    case 'disabled': return '已关闭'
    case 'not_needed': return '无需压缩'
    case 'failed': return '压缩失败'
    default: return '未记录'
  }
}

function runSourceLabel(source: string, purpose: string): string {
  if (purpose === 'history_summary') return '会话摘要'
  if (purpose === 'context_summary' || purpose === 'summary' || purpose === 'compression') return '上下文摘要'
  if (purpose === 'goal_judge' || purpose === 'goal_acceptance' || purpose === 'acceptance' || purpose === 'goal_review') return '目标验收'
  switch (source) {
    case 'chat': return '普通对话'
    case 'plan_generation': return '计划生成'
    case 'plan_implementation': return '计划实施'
    case 'goal': return '目标执行'
    case 'task': return '自动化'
    case 'compare': return '模型对比'
    case 'subagent': return '子任务'
    default: return '其他来源'
  }
}

function responseStatus(status: string): string {
  switch (status) {
    case 'prepared': return '待发送'
    case 'dispatched': return '已发送'
    case 'responded':
    case 'completed': return '已收到响应'
    case 'failed': return '失败'
    case 'cancelled': return '已停止'
    default: return '状态未知'
  }
}

function historyRoleLabel(role: string): string {
  return historyFilters.find((filter) => filter.role === role)?.label ?? '记录'
}
</script>

<style scoped>
.context-panel { height: 100%; min-width: 0; overflow: auto; padding: var(--w-space-4); scrollbar-width: thin; scrollbar-color: var(--w-scrollbar-thumb) transparent; }
.context-heading, .context-source, .context-occupancy, .history-row {
  display: flex; flex-wrap: wrap; align-items: baseline; justify-content: space-between; gap: var(--w-space-1) var(--w-space-2);
}
.context-heading { padding-bottom: var(--w-space-2); border-bottom: 1px solid var(--w-color-border); }
.context-heading h2 { font-size: var(--w-font-size-lg); }
.context-heading p, .context-note, .context-source small, .history-row small { color: var(--w-color-text-2); font-size: var(--w-font-size-sm); }
.context-heading > div, .context-source strong { min-width: 0; overflow-wrap: anywhere; }
.context-section { margin-top: var(--w-space-3); padding: var(--w-space-3) 0 0; border-top: 1px solid var(--w-color-border); }
.context-section h3 { margin-bottom: var(--w-space-2); font-size: var(--w-font-size); }
.context-section h3[tabindex] { width: fit-content; outline: none; border-radius: var(--w-radius-sm); }
.context-section h3:focus-visible { outline: 1px solid var(--w-color-primary); outline-offset: 2px; }
.context-notice { padding: var(--w-space-2) 0; color: var(--w-color-danger-text); font-size: var(--w-font-size-sm); }
.context-occupancy { margin-top: var(--w-space-2); font-variant-numeric: tabular-nums; }
.context-meter { flex-basis: 100%; height: 5px; overflow: hidden; border-radius: 999px; background: var(--w-color-surface-2); }
.context-meter span { display: block; height: 100%; background: var(--w-color-primary); }
.context-fields { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(130px, 100%), 1fr)); gap: var(--w-space-2); margin: var(--w-space-2) 0; }
.context-fields dt { color: var(--w-color-text-2); font-size: var(--w-font-size-sm); }
.context-fields dd { margin: 0; overflow-wrap: anywhere; font-variant-numeric: tabular-nums; }
.context-id { font-family: var(--w-font-mono); font-size: var(--w-font-size-sm); }
.context-sources { margin-top: var(--w-space-2); font-size: var(--w-font-size-sm); }
.context-sources summary { cursor: pointer; }
.context-sources ul { display: grid; gap: var(--w-space-2); margin-top: var(--w-space-2); list-style: none; }
.context-sources li { display: grid; gap: var(--w-space-1); overflow-wrap: anywhere; }
.context-sources li span { color: var(--w-color-text-2); }
.context-link, .context-filters button {
  min-height: 24px; padding: var(--w-space-1) var(--w-space-2); border: 0; border-radius: var(--w-radius-sm);
  background: transparent; color: var(--w-color-link); font: inherit; text-align: left; cursor: pointer;
}
.context-link:hover, .context-filters button:hover { background: var(--w-color-surface-2); }
.context-link:focus-visible, .context-filters button:focus-visible { outline: 1px solid var(--w-color-primary); outline-offset: -1px; }
.context-filters, .context-pagination { display: flex; flex-wrap: wrap; align-items: center; gap: var(--w-space-1); font-size: var(--w-font-size-sm); }
.context-filters button { color: var(--w-color-text-2); }
.context-filters button[aria-pressed='true'] { background: var(--w-color-primary-soft); color: var(--w-color-selected-text); }
.context-history { padding: 0; margin: var(--w-space-2) 0; list-style: none; }
.context-history li { padding: var(--w-space-2) 0; border-bottom: 1px solid var(--w-color-border); }
.context-history p { margin: var(--w-space-1) 0; display: -webkit-box; -webkit-line-clamp: 4; -webkit-box-orient: vertical; overflow: hidden; overflow-wrap: anywhere; white-space: pre-wrap; }
.context-pagination { justify-content: space-between; }
</style>
