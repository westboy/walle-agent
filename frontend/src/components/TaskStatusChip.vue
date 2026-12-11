<template>
  <n-popover
    v-if="conversationId && (currentTask || loading || error)"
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
        <Icon name="list" />
        <span class="task-status-title">{{ currentTask?.title || '任务' }}</span>
        <span class="task-status-label">{{ headerLabel }}</span>
      </button>
    </template>
    <TaskOverview :conversation-id="conversationId" />
  </n-popover>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useConversationTasksStore } from '@/stores/conversationTasks'
import { currentConversationTask, taskHeaderLabel } from '@/composables/taskPresentation'
import Icon from './Icon.vue'
import TaskOverview from './TaskOverview.vue'

const props = defineProps<{ conversationId: string | null }>()
const store = useConversationTasksStore()
const trigger = ref<HTMLButtonElement>()
const show = ref(false)
const tasks = computed(() =>
  (store.lists[props.conversationId ?? ''] ?? []).filter((task) => !task.planId && !task.goalId),
)
const loading = computed(() => store.loading[props.conversationId ?? ''])
const error = computed(() => store.errors[props.conversationId ?? ''])
const currentTask = computed(() => currentConversationTask(
  tasks.value,
  store.selectedByConversation[props.conversationId ?? ''],
))
const headerLabel = computed(() => currentTask.value ? taskHeaderLabel(currentTask.value) : '')
const triggerLabel = computed(() => currentTask.value
  ? `${currentTask.value.title}，${headerLabel.value}，打开任务概览`
  : '打开任务概览')

watch(() => props.conversationId, () => { show.value = false })
watch(show, (open) => { if (open && props.conversationId) void store.refresh(props.conversationId) })
watch(() => store.overviewRequest, (request) => {
  if (!request || request.conversationId !== props.conversationId) return
  store.select(request.conversationId, request.taskId)
  show.value = true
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
.task-status-chip:hover, .task-status-chip[aria-expanded='true'] { border-color: var(--w-color-primary); color: var(--w-color-primary); }
.task-status-chip:focus-visible { outline: 2px solid var(--w-color-primary); outline-offset: 1px; }
.task-status-title { max-width: 24ch; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.task-status-label { flex-shrink: 0; color: var(--w-color-text-3); font-variant-numeric: tabular-nums; }
</style>
