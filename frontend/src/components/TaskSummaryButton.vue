<template>
  <n-popover
    v-if="conversationId"
    v-model:show="show"
    trigger="click"
    placement="bottom-end"
    :show-arrow="false"
    :content-style="{ padding: '0' }"
  >
    <template #trigger>
      <button
        ref="trigger"
        type="button"
        class="task-summary-trigger"
        title="任务概览"
        :aria-label="triggerLabel"
        :aria-expanded="show"
        @keydown.esc.stop="close"
      >
        <Icon name="clipboard-list" />
      </button>
    </template>
    <div class="task-summary-content" @keydown.esc.stop="close">
      <TaskOverview :conversation-id="conversationId" include-linked :active="show" />
    </div>
  </n-popover>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useConversationTasksStore } from '@/stores/conversationTasks'
import Icon from './Icon.vue'
import TaskOverview from './TaskOverview.vue'

const props = defineProps<{ conversationId: string | null }>()
const store = useConversationTasksStore()
const trigger = ref<HTMLButtonElement>()
const show = ref(false)
const triggerLabel = computed(() => show.value ? '关闭任务概览' : '打开任务概览')

watch(() => props.conversationId, () => { show.value = false })
watch(show, (open) => {
  if (open && props.conversationId) void store.refresh(props.conversationId)
})
watch(() => store.overviewRequest, (request) => {
  if (!request || request.conversationId !== props.conversationId) return
  store.select(request.conversationId, request.taskId)
  show.value = true
})

function open(): void {
  if (props.conversationId) show.value = true
}

function close(): void {
  show.value = false
  trigger.value?.focus()
}

defineExpose({ open, close })
</script>

<style scoped>
.task-summary-trigger {
  width: 28px;
  height: 28px;
  display: grid;
  place-items: center;
  padding: 0;
  border: 0;
  border-radius: var(--w-radius-sm);
  background: transparent;
  color: var(--w-color-text-2);
  font: inherit;
  cursor: pointer;
}
.task-summary-trigger:hover, .task-summary-trigger[aria-expanded='true'] {
  background: var(--w-color-surface-2);
  color: var(--w-color-text);
}
.task-summary-trigger:focus-visible { outline: 1px solid var(--w-color-primary); }
.task-summary-trigger .w-icon { width: 16px; height: 16px; }
.task-summary-content { overflow: hidden; }
</style>
