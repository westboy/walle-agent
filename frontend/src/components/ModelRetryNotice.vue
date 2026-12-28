<template>
  <details v-if="entries.length" class="model-retry-notice" aria-label="模型请求重试">
    <summary class="retry-summary">
      <Icon name="refresh" class="retry-summary-icon" aria-hidden="true" />
      <span class="retry-summary-copy">过程记录 · 已自动重试模型请求 {{ entries.length }} 次</span>
      <Icon name="chevron-down" class="retry-chevron" aria-hidden="true" />
    </summary>
    <div class="retry-details">
      <ol class="retry-list">
        <li
          v-for="group in groupedEntries"
          :key="group.key"
          :title="`第 ${group.attempts.join('、')} 次`"
        >
          <span class="retry-reason">{{ group.reason }}</span>
          <span class="retry-count">×{{ group.count }}</span>
        </li>
      </ol>
    </div>
  </details>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { cleanUserFacingError, taskFailureDescription } from '@/composables/taskPresentation'
import type { ModelRetryEntry } from '@/composables/modelRetry'
import Icon from './Icon.vue'

const props = defineProps<{ entries: ModelRetryEntry[] }>()

interface RetryGroup {
  key: string
  reason: string
  count: number
  attempts: number[]
}

function retryReason(entry: ModelRetryEntry): string {
  return taskFailureDescription(entry.code) || cleanUserFacingError(entry.error, '模型请求暂时失败，已自动重试。')
}

// 相同原因只展示一行，避免连续超时把消息区撑成重复日志；原始次数保留在计数与悬停明细中。
const groupedEntries = computed<RetryGroup[]>(() => {
  const groups = new Map<string, RetryGroup>()
  for (const entry of props.entries) {
    const reason = retryReason(entry)
    const key = `${entry.code}\u0000${reason}`
    const group = groups.get(key)
    if (group) {
      group.count += 1
      group.attempts.push(entry.attempt)
    } else {
      groups.set(key, { key, reason, count: 1, attempts: [entry.attempt] })
    }
  }
  return [...groups.values()]
})
</script>

<style scoped>
.model-retry-notice {
  margin: var(--w-space-2) 0;
  overflow: hidden;
  border: 1px solid var(--w-color-border);
  border-radius: var(--w-radius-sm);
  background: color-mix(in srgb, var(--w-color-surface-2) 62%, transparent);
  color: var(--w-color-text-2);
  font-size: var(--w-font-size-xs);
}
.retry-summary {
  display: flex;
  align-items: center;
  gap: var(--w-space-2);
  min-height: 32px;
  padding: var(--w-space-1) var(--w-space-2);
  cursor: pointer;
  list-style: none;
}
.retry-summary::-webkit-details-marker { display: none; }
.retry-summary:hover { background: var(--w-color-surface-2); color: var(--w-color-text); }
.retry-summary:focus-visible { outline: 1px solid var(--w-color-primary); outline-offset: -2px; }
.retry-summary-icon { display: inline-flex; flex-shrink: 0; color: var(--w-color-text-3); font-size: var(--w-font-size-sm); }
.retry-summary-copy { flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.retry-chevron { flex-shrink: 0; color: var(--w-color-text-3); font-size: var(--w-font-size-xs); transition: transform 0.15s ease; }
.model-retry-notice[open] .retry-chevron { transform: rotate(180deg); }
.retry-details { border-top: 1px solid var(--w-color-border); }
.retry-list {
  display: grid;
  gap: var(--w-space-1);
  max-height: min(180px, 30vh);
  overflow-y: auto;
  margin: 0;
  padding: var(--w-space-2) var(--w-space-2) var(--w-space-2) var(--w-space-6);
  list-style: none;
}
.retry-list li { display: flex; align-items: baseline; gap: var(--w-space-2); min-width: 0; color: var(--w-color-text-2); line-height: 1.5; }
.retry-reason { flex: 1; min-width: 0; overflow-wrap: anywhere; }
.retry-count { flex-shrink: 0; color: var(--w-color-text-3); font-weight: var(--w-font-weight-semibold); font-variant-numeric: tabular-nums; }
@media (prefers-reduced-motion: reduce) {
  .retry-chevron { transition: none; }
}
</style>
