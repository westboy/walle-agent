<template>
  <details v-if="entries.length" class="model-retry-notice" aria-label="模型请求重试">
    <summary class="retry-summary">过程记录 · 已自动重试模型请求 {{ entries.length }} 次</summary>
    <ol class="retry-list">
      <li v-for="entry in entries" :key="entry.id">
        <span class="retry-attempt">{{ entry.attempt }}.</span>
        <span class="retry-error">{{ retryReason(entry) }}</span>
      </li>
    </ol>
  </details>
</template>

<script setup lang="ts">
import { cleanUserFacingError, taskFailureDescription } from '@/composables/taskPresentation'
import type { ModelRetryEntry } from '@/composables/modelRetry'

defineProps<{ entries: ModelRetryEntry[] }>()

function retryReason(entry: ModelRetryEntry): string {
  return taskFailureDescription(entry.code) || cleanUserFacingError(entry.error, '模型请求暂时失败，已自动重试。')
}
</script>

<style scoped>
.model-retry-notice {
  margin: var(--w-space-2) 0;
  padding: var(--w-space-1) var(--w-space-2);
  border-radius: var(--w-radius-sm);
  color: var(--w-color-text-3);
  font-size: var(--w-font-size-xs);
}
.retry-summary {
  width: fit-content;
  color: var(--w-color-text-3);
  cursor: pointer;
  list-style-position: inside;
}
.retry-summary:hover { color: var(--w-color-text-2); }
.retry-summary:focus-visible { outline: 1px solid var(--w-color-primary); outline-offset: 2px; }
.retry-list { display: grid; gap: var(--w-space-1); margin: var(--w-space-2) 0 var(--w-space-1); padding-left: var(--w-space-5); }
.retry-list li { display: list-item; min-width: 0; color: var(--w-color-text-2); line-height: 1.5; overflow-wrap: anywhere; }
.retry-attempt { margin-right: var(--w-space-1); color: var(--w-color-text-3); font-variant-numeric: tabular-nums; }
.retry-error { color: var(--w-color-text-2); }
</style>
