<template>
  <n-popover
    v-if="conversationId && composerLabel"
    v-model:show="show"
    trigger="click"
    placement="top-start"
    :show-arrow="false"
    :content-style="{ padding: '0' }"
  >
    <template #trigger>
      <button
        ref="trigger"
        type="button"
        class="task-status-chip"
        :aria-label="triggerLabel"
        :aria-expanded="show"
        @keydown.esc.stop="close"
      >
        <Icon name="activity" class="task-activity-icon" />
        <span class="task-status-label">{{ composerLabel }}</span>
      </button>
    </template>
    <TaskOverview :conversation-id="conversationId" :active="show" />
  </n-popover>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useConversationTasksStore } from '@/stores/conversationTasks'
import { taskOverviewComposerLabel } from '@/composables/taskOverview'
import Icon from './Icon.vue'
import TaskOverview from './TaskOverview.vue'

const props = defineProps<{ conversationId: string | null }>()
const store = useConversationTasksStore()
const trigger = ref<HTMLButtonElement>()
const show = ref(false)
const tasks = computed(() =>
  (store.lists[props.conversationId ?? ''] ?? []).filter((task) => !task.planId && !task.goalId),
)
const currentTask = computed(() => tasks.value.find((task) => !!taskOverviewComposerLabel(task)))
const composerLabel = computed(() => taskOverviewComposerLabel(currentTask.value))
const triggerLabel = computed(() => `${composerLabel.value}，打开任务概览`)

watch(() => props.conversationId, () => { show.value = false })
watch(show, (open) => {
  if (!open || !props.conversationId) return
  if (currentTask.value) store.select(props.conversationId, currentTask.value.id)
  void store.refresh(props.conversationId)
})

function close(): void {
  show.value = false
  trigger.value?.focus()
}
</script>

<style scoped>
.task-status-chip {
  display: inline-flex;
  align-items: center;
  gap: var(--w-space-2);
  max-width: 100%;
  min-height: 28px;
  padding: var(--w-space-1) var(--w-space-2);
  border: 1px solid var(--w-color-border);
  border-radius: var(--w-radius-sm);
  background: var(--w-color-surface-2);
  color: var(--w-color-text-2);
  font: inherit;
  font-size: var(--w-font-size-xs);
  cursor: pointer;
}
.task-status-chip:hover, .task-status-chip[aria-expanded='true'] { border-color: var(--w-color-primary); color: var(--w-color-selected-text); }
.task-status-chip:focus-visible { outline: 2px solid var(--w-color-primary); outline-offset: 1px; }
.task-activity-icon { color: var(--w-color-info); transform-origin: 50% 50%; }
.task-status-chip:hover .task-activity-icon, .task-status-chip[aria-expanded='true'] .task-activity-icon { color: var(--w-color-primary); }
.task-status-label { min-width: 0; overflow: hidden; color: inherit; text-overflow: ellipsis; white-space: nowrap; }

@media (prefers-reduced-motion: no-preference) {
  .task-activity-icon { animation: task-activity-pulse 1.4s ease-in-out infinite; }
}

@keyframes task-activity-pulse {
  0%, 100% { opacity: 0.45; transform: scale(0.88); }
  50% { opacity: 1; transform: scale(1.08); }
}
</style>
