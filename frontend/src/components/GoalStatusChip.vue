<template>
  <div v-if="goal" class="goal-status-chip" role="status">
    <Icon name="target" />
    <span>{{ goalStatusLabel(goal.status) }}</span>
    <span class="goal-status-count">{{ goal.turn }} / {{ goal.maxTurns }}</span>
  </div>
</template>

<script setup lang="ts">
import type { GoalDTO } from '@/api'
import { goalStatusLabel } from '@/composables/goalPresentation'
import Icon from './Icon.vue'

defineProps<{ goal?: GoalDTO | null }>()
</script>

<style scoped>
.goal-status-chip {
  display: inline-flex;
  align-items: center;
  gap: var(--w-space-2);
  max-width: 100%;
  padding: var(--w-space-1) var(--w-space-2);
  border: 1px solid var(--w-color-border);
  border-radius: var(--w-radius-sm);
  background: var(--w-color-surface-2);
  color: var(--w-color-text-2);
  font-size: var(--w-font-size-xs);
}
.goal-status-count { color: var(--w-color-text-3); font-variant-numeric: tabular-nums; }
</style>
