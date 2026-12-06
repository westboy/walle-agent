<template>
  <n-popover
    v-if="items.length"
    :show="detailsOpen"
    trigger="manual"
    placement="top"
    :content-style="{ padding: '0' }"
    @clickoutside="closeDetails"
  >
    <template #trigger>
      <button
        ref="triggerEl"
        type="button"
        class="run-metrics"
        :aria-label="summaryLabel"
        :aria-expanded="detailsOpen"
        :aria-controls="detailsOpen ? detailsId : undefined"
        @mouseenter="openDetails"
        @mouseleave="scheduleClose"
        @focus="focusDetails"
        @blur="blurDetails"
        @click="activateDetails"
      >
        <span v-for="item in items" :key="item.key" class="run-metric">
          <span v-if="item.shortLabel !== ''">{{ item.shortLabel ?? item.label }}</span>
          <span class="metric-value">{{ item.value }}</span>
        </span>
      </button>
    </template>
    <section
      :id="detailsId"
      ref="detailsEl"
      class="metric-details"
      aria-label="本轮运行指标"
      tabindex="-1"
      @mouseenter="openDetails"
      @mouseleave="scheduleClose"
      @focus="openDetails"
      @blur="blurDetails"
    >
      <dl>
        <div v-for="item in items" :key="item.key" class="metric-detail">
          <dt>{{ item.label }} <span class="metric-value">{{ item.value }}</span></dt>
          <dd>{{ item.definition }}</dd>
          <dd v-if="item.breakdown" class="metric-breakdown">{{ item.breakdown }}</dd>
        </div>
      </dl>
    </section>
  </n-popover>
</template>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, useId, watch } from 'vue'
import type { RunMetricsSnapshot } from '@/stores/runMetrics'

interface MetricItem {
  key: string
  label: string
  shortLabel?: string
  value: string
  definition: string
  breakdown?: string
}

const props = defineProps<{ metrics: RunMetricsSnapshot | null }>()
const detailsId = useId()
const detailsOpen = ref(false)
const triggerEl = ref<HTMLButtonElement>()
const detailsEl = ref<HTMLElement>()
let restoringFocus = false
let closeTimer: number | undefined
const now = ref(Date.now())
const elapsedMilliseconds = computed(() => {
  const metrics = props.metrics
  if (metrics?.running && isMeasured(metrics.startedAtMs)) {
    const measuredElapsed = isMeasured(metrics.elapsedMs) ? metrics.elapsedMs : 0
    return Math.max(measuredElapsed, now.value - metrics.startedAtMs)
  }
  return metrics?.elapsedMs
})
const numbers = new Intl.NumberFormat('zh-CN', { maximumFractionDigits: 1 })

function isMeasured(value: number | null | undefined): value is number {
  return typeof value === 'number' && Number.isFinite(value) && value >= 0
}

function duration(ms: number): string {
  if (ms < 1_000) return `${Math.round(ms)} ms`
  const seconds = ms / 1_000
  if (seconds < 60) return `${numbers.format(seconds)} 秒`
  return `${Math.floor(seconds / 60)} 分 ${Math.floor(seconds % 60)} 秒`
}

const items = computed<MetricItem[]>(() => {
  const metrics = props.metrics
  if (!metrics) return []

  const result: MetricItem[] = []
  if (isMeasured(metrics.firstReplyMs)) {
    result.push({
      key: 'first-reply', label: '首响', value: duration(metrics.firstReplyMs),
      definition: '从本轮启动到首段可见回答，包含前置推理和工具执行。',
    })
  }
  if (isMeasured(metrics.outputTokensPerSecond)) {
    result.push({
      key: 'speed', label: '输出速率', shortLabel: '', value: `${numbers.format(metrics.outputTokensPerSecond)} tok/s`,
      definition: '最近一次可测的纯文本流。用输出 Token 除以首末正文分片的接收间隔。',
    })
  }
  if (isMeasured(metrics.totalTokens)) {
    const breakdown = []
    if (isMeasured(metrics.inputTokens)) breakdown.push(`输入 ${numbers.format(metrics.inputTokens)}`)
    if (isMeasured(metrics.outputTokens)) breakdown.push(`输出 ${numbers.format(metrics.outputTokens)}`)
    result.push({
      key: 'total', label: '本轮 Token', shortLabel: 'Token', value: numbers.format(metrics.totalTokens),
      definition: '本轮各次模型调用上报的 Token 用量合计。',
      breakdown: breakdown.join(' · '),
    })
  }
  if (isMeasured(metrics.cacheHitTokens)) {
    result.push({
      key: 'cache', label: '缓存', value: numbers.format(metrics.cacheHitTokens),
      definition: '本轮累计命中的输入 Token 数。',
    })
  }
  if (isMeasured(elapsedMilliseconds.value)) {
    result.push({
      key: 'elapsed', label: '耗时', value: duration(elapsedMilliseconds.value),
      definition: '从本轮启动开始计时，结束后保留实际耗时。',
    })
  }
  return result
})
const summaryLabel = computed(() => '本轮运行指标，' + items.value.map((item) => item.label + ' ' + item.value).join('，'))

function clearCloseTimer(): void {
  if (closeTimer === undefined) return
  window.clearTimeout(closeTimer)
  closeTimer = undefined
}

function openDetails(): void {
  clearCloseTimer()
  detailsOpen.value = true
}

function closeDetails(): void {
  clearCloseTimer()
  detailsOpen.value = false
}

function scheduleClose(): void {
  if (isWithinDetails(document.activeElement)) return
  clearCloseTimer()
  closeTimer = window.setTimeout(closeDetails, 160)
}

function isWithinDetails(target: EventTarget | null): boolean {
  return target === triggerEl.value || !!(target && detailsEl.value?.contains(target as Node))
}

function focusDetails(): void {
  if (!restoringFocus) openDetails()
}

function blurDetails(event: FocusEvent): void {
  if (!isWithinDetails(event.relatedTarget)) closeDetails()
}

async function activateDetails(): Promise<void> {
  openDetails()
  await nextTick()
  if (detailsOpen.value) detailsEl.value?.focus()
}

function dismissWithEscape(event: KeyboardEvent): void {
  if (event.key !== 'Escape') return
  if (detailsEl.value?.contains(document.activeElement)) {
    restoringFocus = true
    triggerEl.value?.focus()
    restoringFocus = false
  }
  closeDetails()
}

watch(detailsOpen, (open, _, onCleanup) => {
  if (!open) return
  document.addEventListener('keydown', dismissWithEscape)
  onCleanup(() => document.removeEventListener('keydown', dismissWithEscape))
})
watch(() => props.metrics?.startedAtMs, closeDetails)
onBeforeUnmount(clearCloseTimer)

watch([() => props.metrics?.running, () => props.metrics?.startedAtMs], ([running, startedAt], _, onCleanup) => {
  now.value = Date.now()
  if (!running || !isMeasured(startedAt)) return

  const timer = window.setInterval(() => { now.value = Date.now() }, 250)
  onCleanup(() => window.clearInterval(timer))
}, { immediate: true })
</script>

<style scoped>
.run-metrics {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: center;
  gap: 2px var(--w-space-3);
  max-width: min(var(--w-chat-max-width), calc(100% - 2 * var(--w-space-6)));
  min-width: 0;
  min-height: 24px;
  margin: var(--w-space-1) auto 0;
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

.run-metrics:hover,
.run-metrics[aria-expanded="true"] { background: var(--w-color-surface-2); }
.run-metrics:focus-visible { outline: 1px solid var(--w-color-primary); outline-offset: 1px; }

.run-metric {
  display: inline-flex;
  flex-wrap: wrap;
  align-items: baseline;
  justify-content: center;
  gap: var(--w-space-1);
  min-width: 0;
  max-width: 100%;
}

.metric-value {
  color: var(--w-color-text);
  font-family: var(--w-font-mono);
  font-variant-numeric: tabular-nums;
  overflow-wrap: anywhere;
}

.metric-details {
  width: min(336px, calc(100vw - var(--w-space-8)));
  max-height: min(400px, 55vh);
  overflow: auto;
  padding: var(--w-space-3);
  color: var(--w-color-text-2);
  font-size: var(--w-font-size-sm);
  line-height: 1.5;
}

.metric-details dl { display: grid; gap: var(--w-space-2); margin: 0; }
.metric-detail + .metric-detail { padding-top: var(--w-space-2); border-top: 1px solid var(--w-color-border); }
.metric-detail dt { display: flex; justify-content: space-between; gap: var(--w-space-2); color: var(--w-color-text); font-weight: 600; }
.metric-detail dd { margin: var(--w-space-1) 0 0; }
.metric-breakdown { font-variant-numeric: tabular-nums; }
</style>
