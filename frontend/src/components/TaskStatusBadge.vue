<template>
  <span class="task-status-badge" :class="[`is-${status.type}`, { 'is-active': active && status.active }]" role="status">
    <span class="status-dot" aria-hidden="true"></span>
    {{ status.label }}
  </span>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import type { ConversationTaskDTO } from '@/api'
import { taskHeaderStatus } from '@/composables/taskPresentation'

const props = defineProps<{ task: ConversationTaskDTO; active?: boolean }>()
const status = computed(() => taskHeaderStatus(props.task))
</script>

<style scoped>
.task-status-badge {
  font-size: var(--w-font-size-xs);
  line-height: 1.3;
  white-space: nowrap;
  --tone: var(--w-color-text-3);
  display: inline-flex;
  align-items: center;
  gap: 6px;
  padding: var(--w-space-1) var(--w-space-2);
  border-radius: 999px;
  background: color-mix(in srgb, var(--tone) 10%, var(--w-color-surface));
  color: color-mix(in srgb, var(--tone) 65%, var(--w-color-text));
  font-weight: var(--w-font-weight-medium);
}
.task-status-badge.is-info { --tone: var(--w-color-info); }
.task-status-badge.is-warning { --tone: var(--w-color-warning); }
.task-status-badge.is-success { --tone: var(--w-color-success); }
.task-status-badge.is-error { --tone: var(--w-color-danger); }
.status-dot { width: 6px; height: 6px; border-radius: 50%; background: var(--tone); }
@media (prefers-reduced-motion: no-preference) {
  .task-status-badge.is-active .status-dot { animation: status-pulse 1.2s ease-in-out infinite; }
}
@keyframes status-pulse { 50% { opacity: .35; } }
</style>
