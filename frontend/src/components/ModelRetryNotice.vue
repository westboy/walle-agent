<template>
  <section v-if="entries.length" class="model-retry-notice" aria-label="模型请求重试">
    <div class="retry-summary" role="status">
      <Icon name="refresh" class="retry-icon" aria-hidden="true" />
      <span>已重试模型请求 {{ entries.length }} 次</span>
    </div>
    <details class="retry-details">
      <summary>重试前的错误</summary>
      <ol>
        <li v-for="entry in entries" :key="entry.id">
          <span class="retry-attempt">{{ entry.attempt }}.</span>
          <span class="retry-error">{{ entry.error }}</span>
        </li>
      </ol>
    </details>
  </section>
</template>

<script setup lang="ts">
import type { ModelRetryEntry } from '@/composables/modelRetry'
import Icon from './Icon.vue'

defineProps<{ entries: ModelRetryEntry[] }>()
</script>

<style scoped>
.model-retry-notice {
  display: grid;
  gap: var(--w-space-2);
  margin-bottom: var(--w-space-2);
  padding: var(--w-space-3);
  border: 1px solid var(--w-color-border);
  border-radius: var(--w-radius-sm);
  background: var(--w-color-surface-2);
  color: var(--w-color-text-2);
  font-size: var(--w-font-size-sm);
}
.retry-summary { display: flex; align-items: center; gap: var(--w-space-2); font-weight: 500; }
.retry-icon { flex-shrink: 0; color: var(--w-color-warning); font-size: 16px; }
.retry-details { min-width: 0; }
.retry-details summary { width: fit-content; color: var(--w-color-text-2); cursor: pointer; }
.retry-details summary:focus-visible { outline: 1px solid var(--w-color-primary); outline-offset: 2px; }
.retry-details ol { display: grid; gap: var(--w-space-1); margin: var(--w-space-2) 0 0; padding-left: var(--w-space-5); }
.retry-details li { display: list-item; min-width: 0; color: var(--w-color-text-2); line-height: 1.5; overflow-wrap: anywhere; }
.retry-attempt { margin-right: var(--w-space-1); color: var(--w-color-text-3); font-variant-numeric: tabular-nums; }
.retry-error { color: var(--w-color-text); }
</style>
