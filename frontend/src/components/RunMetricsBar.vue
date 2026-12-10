<template>
  <div v-if="items.length || conversation" class="metrics-strip">
    <RunMetricPopover
      v-for="item in visibleItems" :key="item.key" :open="activeDetail === item.key"
      :label="item.label" :short-label="item.shortLabel" :value="item.value"
      :definition="item.definition" :breakdown="item.breakdown" :scope="scopeLabel"
      :icon="item.key === 'first-reply' ? 'clock' : item.key === 'speed' ? 'zap' : undefined"
      @update:open="(open) => updateDetail(item.key, open)"
    />
    <n-tooltip v-if="conversation" v-model:show="sessionHelpOpen" trigger="hover" placement="top">
      <template #trigger>
        <button type="button" class="run-metrics metric-entry"
          :aria-label="isMeasured(sessionTokens) ? '查看对话累计用量，' + metricNumber(sessionTokens) + ' Token' : '查看对话累计用量，暂无数据'"
          @focus="sessionHelpOpen = true" @blur="sessionHelpOpen = false" @keydown.esc.stop="sessionHelpOpen = false"
          @click="openContext('session')">
          <span class="run-metric"><Icon name="database" /><span class="metric-value">{{ isMeasured(sessionTokens) ? compactTokens(sessionTokens) : '—' }}</span></span>
        </button>
      </template>
      {{ isMeasured(sessionTokens) ? '对话累计 ' + metricNumber(sessionTokens) + ' Token' : '对话累计暂无数据' }}
    </n-tooltip>
    <n-tooltip v-if="conversation" v-model:show="cacheHelpOpen" trigger="hover" placement="top">
      <template #trigger>
        <button type="button" class="run-metrics metric-entry"
          :aria-label="isMeasured(cachePercent) ? '查看对话缓存命中率，' + metricNumber(cachePercent) + '%' : '查看对话缓存命中率，暂无数据'"
          @focus="cacheHelpOpen = true" @blur="cacheHelpOpen = false" @keydown.esc.stop="cacheHelpOpen = false"
          @click="openContext('session')">
          <span class="run-metric"><Icon name="layers" /><span class="metric-value">{{ isMeasured(cachePercent) ? metricNumber(cachePercent) + '%' : '—' }}</span></span>
        </button>
      </template>
      {{ isMeasured(cachePercent) ? '对话缓存命中率 ' + metricNumber(cachePercent) + '%' : '对话缓存命中率暂无数据' }}
    </n-tooltip>
    <n-tooltip v-if="conversation" v-model:show="contextHelpOpen" trigger="hover" placement="top">
      <template #trigger>
        <button type="button" class="run-metrics metric-entry context-entry"
          :aria-label="'查看对话上下文，' + contextHint"
          @focus="contextHelpOpen = true"
          @blur="contextHelpOpen = false"
          @keydown.esc.stop="contextHelpOpen = false"
          @click="openContext('context')"
        >
          <svg class="context-ring" viewBox="0 0 18 18" fill="none" aria-hidden="true">
            <circle cx="9" cy="9" r="6" stroke="currentColor" stroke-width="1.6" opacity=".55" />
            <circle v-if="isMeasured(contextUsedPercent) && contextUsedPercent > 0"
              cx="9" cy="9" r="6" stroke="currentColor" stroke-width="1.8" stroke-linecap="round"
              pathLength="100" :stroke-dasharray="Math.min(100, contextUsedPercent) + ' 100'" transform="rotate(-90 9 9)" />
          </svg>
        </button>
      </template>
      {{ contextHint }}
    </n-tooltip>
  </div>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { compactTokens, isMeasured, metricNumber } from '@/composables/observabilityFormat'
import type { ObservabilityRun } from '@/stores/conversationObservability'
import type { RunMetricsSnapshot } from '@/stores/runMetrics'
import type { ContextSection } from '@/stores/workspace'
import Icon from './Icon.vue'
import RunMetricPopover from './RunMetricPopover.vue'

interface MetricItem {
  key: string
  label: string
  shortLabel?: string
  value: string
  definition: string
  breakdown?: string[]
}

const props = defineProps<{
  metrics: RunMetricsSnapshot | null
  observedRun?: ObservabilityRun
  conversation?: boolean
  sessionTokens?: number | null
  cachePercent?: number | null
  contextUsedPercent?: number | null
  contextInputTokens?: number | null
  contextWindowTokens?: number | null
}>()
const emit = defineEmits<{ (e: 'open-context', section: ContextSection): void }>()
const activeDetail = ref('')
const contextHelpOpen = ref(false)
const sessionHelpOpen = ref(false)
const cacheHelpOpen = ref(false)
const now = ref(Date.now())
const elapsedMilliseconds = computed(() => {
  const metrics = props.metrics
  const run = props.observedRun
  if (run && !run.running && isMeasured(run.elapsedMs)) return run.elapsedMs
  if (metrics?.running && isMeasured(metrics.startedAtMs)) {
    const measuredElapsed = run?.elapsedMs ?? metrics.elapsedMs ?? 0
    return Math.max(measuredElapsed, now.value - metrics.startedAtMs)
  }
  return run?.elapsedMs ?? metrics?.elapsedMs
})
const numbers = new Intl.NumberFormat('zh-CN', { maximumFractionDigits: 1 })

function duration(ms: number, showMinutes = true): string {
  if (ms < 1_000) return `${Math.round(ms)}ms`
  const seconds = ms / 1_000
  if (!showMinutes || seconds < 60) return `${numbers.format(seconds)}s`
  return `${Math.floor(seconds / 60)}m ${Math.floor(seconds % 60)}s`
}

const items = computed<MetricItem[]>(() => {
  const metrics = props.metrics
  const run = props.observedRun

  const result: MetricItem[] = []
  const firstReply = run?.firstReplyMs ?? metrics?.firstReplyMs
  if (isMeasured(firstReply)) {
    result.push({
      key: 'first-reply', label: 'TTFT', value: duration(firstReply, false),
      definition: '首响时间，从该 Run 启动到首段可见助手正文，包含此前的推理和工具执行。',
    })
  } else if (props.conversation) {
    result.push({
      key: 'first-reply', label: 'TTFT', value: '—',
      definition: '尚无首响数据。开始执行后，这里显示从 Run 启动到首段可见助手正文的时间。',
    })
  }
  const observedSpeed = run?.outputTokensPerSecond
  const sampledSpeed = observedSpeed ?? metrics?.outputTokensPerSecond
  const endToEndSpeed = run?.endToEndTokensPerSecond ??
    (isMeasured(metrics?.outputTokens) && metrics.outputTokens > 0 && isMeasured(elapsedMilliseconds.value) && elapsedMilliseconds.value > 0
      ? metrics.outputTokens * 1000 / elapsedMilliseconds.value
      : undefined)
  const speed = sampledSpeed ?? endToEndSpeed
  if (isMeasured(speed)) {
    const breakdown: string[] = []
    if (run) {
      if (isMeasured(run.sampleCount) && isMeasured(run.requestCount)) breakdown.push(`有效测速 ${metricNumber(run.sampleCount)} / ${metricNumber(run.requestCount)} 次请求`)
      if (isMeasured(run.sampleOutputTokens)) breakdown.push(`计入输出 ${metricNumber(run.sampleOutputTokens)} Token`)
      if (isMeasured(run.sampleDurationMs)) breakdown.push(`计入时长 ${duration(run.sampleDurationMs)}`)
      if (isMeasured(run.endToEndTokensPerSecond)) breakdown.push(`端到端平均 ${metricNumber(run.endToEndTokensPerSecond)} tok/s`)
    }
    if (!isMeasured(sampledSpeed) && isMeasured(metrics?.outputTokens)) breakdown.push(`本轮输出 ${metricNumber(metrics.outputTokens)} Token`)
    if (isMeasured(elapsedMilliseconds.value)) breakdown.push(`本轮总耗时 ${duration(elapsedMilliseconds.value)}`)
    result.push({
      key: 'speed', label: 'TPS', shortLabel: '', value: `${metricNumber(speed)} tok/s`,
      definition: !isMeasured(sampledSpeed)
        ? '本轮输出 Token 除以总耗时；包含推理、工具执行和审批，不是纯解码速度。'
        : isMeasured(observedSpeed)
          ? `有效样本的输出 Token 除以对应时长之和。${speedSource(run?.speedSource)}`
          : '最近一次可测的纯文本流，以正文分片接收间隔估算。',
      breakdown,
    })
  } else if (props.conversation) {
    result.push({
      key: 'speed', label: 'TPS', shortLabel: '', value: '—',
      definition: '尚无输出速度数据。开始执行后，这里显示真实测速样本；没有样本时回退为端到端平均。',
    })
  }
  if (isMeasured(metrics?.totalTokens)) {
    const breakdown: string[] = []
    if (isMeasured(metrics.inputTokens)) breakdown.push(`输入 ${numbers.format(metrics.inputTokens)}`)
    if (isMeasured(metrics.outputTokens)) breakdown.push(`输出 ${numbers.format(metrics.outputTokens)}`)
    result.push({
      key: 'total', label: 'Tokens', value: numbers.format(metrics.totalTokens),
      definition: '本轮各次模型调用上报的 Token 用量合计。',
      breakdown: breakdown.length ? [breakdown.join(' · ')] : undefined,
    })
  }
  if (isMeasured(metrics?.cacheHitTokens)) {
    result.push({
      key: 'cache', label: 'Cache', value: numbers.format(metrics.cacheHitTokens),
      definition: '本轮累计命中的输入 Token 数。',
    })
  }
  if (isMeasured(elapsedMilliseconds.value)) {
    result.push({
      key: 'elapsed', label: 'Elapsed', value: duration(elapsedMilliseconds.value),
      definition: '从本轮启动开始计时，结束后保留实际耗时。',
    })
  }
  return result
})
const visibleItems = computed(() => {
  if (!props.conversation) return items.value
  return items.value.filter((item) => item.key === 'first-reply' || item.key === 'speed')
})
const contextHint = computed(() => {
  if (!isMeasured(props.contextUsedPercent)) return '上下文占用暂无数据'
  const parts = ['上下文已用 ' + metricNumber(props.contextUsedPercent) + '%']
  if (isMeasured(props.contextInputTokens) && isMeasured(props.contextWindowTokens)) {
    parts.push(metricNumber(props.contextInputTokens) + ' / ' + metricNumber(props.contextWindowTokens) + ' Token')
  }
  return parts.join(' · ')
})
const scopeLabel = computed(() => (props.observedRun?.running ?? props.metrics?.running) ? '本轮' : '上一轮')

function speedSource(source?: string): string {
  if (source === 'provider') return '计时来自供应商。'
  if (source === 'stream' || source === 'reception') return '以流式接收间隔估算。'
  return '详细计时来源未记录。'
}

function openContext(section: ContextSection): void {
  activeDetail.value = ''
  contextHelpOpen.value = false
  sessionHelpOpen.value = false
  cacheHelpOpen.value = false
  emit('open-context', section)
}

function updateDetail(key: string, open: boolean): void {
  if (open) activeDetail.value = key
  else if (activeDetail.value === key) activeDetail.value = ''
}

watch([() => props.observedRun?.runId, () => props.metrics?.startedAtMs, () => props.conversation], () => {
  activeDetail.value = ''
})

watch([() => props.metrics?.running, () => props.metrics?.startedAtMs], ([running, startedAt], _, onCleanup) => {
  now.value = Date.now()
  if (!running || !isMeasured(startedAt)) return

  const timer = window.setInterval(() => { now.value = Date.now() }, 250)
  onCleanup(() => window.clearInterval(timer))
}, { immediate: true })
</script>

<style scoped>
.metrics-strip {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: center;
  gap: 0 var(--w-space-1);
  max-width: min(var(--w-chat-max-width), calc(100% - 2 * var(--w-space-6)));
  min-width: 0;
  margin: var(--w-space-1) auto 0;
}
.metrics-strip :deep(.run-metrics) {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: center;
  gap: 2px var(--w-space-3);
  max-width: 100%;
  min-width: 0;
  min-height: 24px;
  padding: var(--w-space-1) var(--w-space-2);
  border: 0;
  border-radius: var(--w-radius-sm);
  background: transparent;
  color: var(--w-color-text-2);
  font: inherit;
  font-size: var(--w-font-size-sm);
  line-height: 1.35;
  cursor: pointer;
  pointer-events: auto;
}

.metrics-strip :deep(.run-metrics:hover),
.metrics-strip :deep(.run-metrics[aria-expanded="true"]) { background: var(--w-color-surface-2); }
.metrics-strip :deep(.run-metrics:focus-visible) { outline: 1px solid var(--w-color-primary); outline-offset: 1px; }
.metric-entry { min-width: 24px; gap: 0; }
.context-entry { padding-inline: var(--w-space-1); }
.context-ring { display: block; width: 15px; height: 15px; flex-shrink: 0; }

.metrics-strip :deep(.run-metric) {
  display: inline-flex;
  align-items: baseline;
  justify-content: center;
  gap: var(--w-space-1);
  min-width: 0;
  max-width: 100%;
  white-space: nowrap;
}

.metrics-strip :deep(.metric-value) {
  color: inherit;
  font-family: var(--w-font-mono);
  font-variant-numeric: tabular-nums;
  overflow-wrap: anywhere;
}

</style>
