<template>
  <n-popover
    v-if="goal"
    v-model:show="show"
    trigger="click"
    placement="top-start"
    :show-arrow="false"
    :content-style="{ padding: '0' }"
  >
    <template #trigger>
      <button
        type="button"
        class="goal-status-chip"
        :disabled="!task"
        :title="task ? '打开任务概览' : '任务概览尚未就绪'"
        :aria-label="task ? `${goalStatusLabel(goal.status)}，打开任务概览` : goalStatusLabel(goal.status)"
        :aria-expanded="show"
      >
        <Icon name="target" />
        <span>{{ goalStatusLabel(goal.status) }}</span>
        <span class="goal-status-count">第 {{ formatGoalUsage(goal.turn, goal.maxTurns) }} 轮</span>
      </button>
    </template>
    <TaskOverview :conversation-id="goal.conversationId" include-linked :active="show" />
  </n-popover>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import type { GoalDTO } from '@/api'
import { formatGoalUsage, goalStatusLabel } from '@/composables/goalPresentation'
import { useConversationTasksStore } from '@/stores/conversationTasks'
import Icon from './Icon.vue'
import TaskOverview from './TaskOverview.vue'

const props = defineProps<{ goal?: GoalDTO | null }>()
const taskStore = useConversationTasksStore()
const show = ref(false)
const task = computed(() => props.goal
  ? taskStore.lists[props.goal.conversationId]?.find((entry) => entry.goalId === props.goal?.id)
  : undefined)

watch(show, (open) => {
  if (!open || !props.goal || !task.value) return
  taskStore.select(props.goal.conversationId, task.value.id)
  void taskStore.refresh(props.goal.conversationId)
})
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
  font: inherit;
  font-size: var(--w-font-size-xs);
  cursor: pointer;
}
.goal-status-chip:hover:not(:disabled), .goal-status-chip[aria-expanded='true']:not(:disabled) { border-color: var(--w-color-primary); color: var(--w-color-selected-text); }
.goal-status-chip:focus-visible { outline: 2px solid var(--w-color-primary); outline-offset: 1px; }
.goal-status-chip:disabled { cursor: default; }
.goal-status-count { color: var(--w-color-text-3); font-variant-numeric: tabular-nums; }
</style>
