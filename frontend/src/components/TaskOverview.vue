<template>
  <section class="task-overview" aria-label="任务概览" :aria-busy="loading">
    <header class="overview-heading">
      <strong>任务概览</strong>
      <span>{{ displayStatus }}</span>
    </header>
    <p v-if="error" role="alert">
      {{ error }}
      <n-button quaternary size="tiny" @click="reload">重试</n-button>
    </p>
    <p v-else-if="!currentTask" role="status">{{ loading ? '正在读取任务…' : '暂无任务' }}</p>
    <template v-if="currentTask">
      <n-select
        v-if="tasks.length > 1"
        size="small"
        :value="currentTask.id"
        :options="options"
        aria-label="选择对话任务"
        @update:value="selectTask"
      />
      <h3 class="task-title">{{ currentTask.title }}</h3>
      <p v-if="currentTask.objective" class="task-copy">{{ currentTask.objective }}</p>
      <p v-if="currentTask.completionCriteria" class="task-copy">完成条件：{{ currentTask.completionCriteria }}</p>
      <p v-if="currentTask.checkpointSummary" class="task-copy task-checkpoint">{{ currentTask.checkpointSummary }}</p>
      <p v-if="currentTask.lastAttempt?.failureReason" class="task-failure">{{ currentTask.lastAttempt.failureReason }}</p>

      <section class="overview-section" aria-label="工作项">
        <h4>工作项 / 子任务</h4>
        <WorkItemsList :items="currentTask.workItems ?? []" />
      </section>

      <section v-if="currentTask.operations?.length" class="overview-section" aria-label="操作结果">
        <h4>操作结果</h4>
        <ul class="operation-list">
          <li v-for="operation in currentTask.operations" :key="operation.id">
            <strong>{{ toolDisplayName(operation.tool) }}</strong>
            <span>{{ operationStatusLabel(operation.status) }}</span>
            <p v-if="operation.scope">{{ operation.scope }}</p>
            <p v-if="operation.evidence">{{ operation.evidence }}</p>
          </li>
        </ul>
      </section>
    </template>
  </section>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useConversationTasksStore } from '@/stores/conversationTasks'
import { currentConversationTask, taskHeaderLabel } from '@/composables/taskPresentation'
import { toolDisplayName } from '@/composables/toolPresentation'
import WorkItemsList from './WorkItemsList.vue'

const props = defineProps<{ conversationId: string | null }>()
const store = useConversationTasksStore()
const tasks = computed(() => (store.lists[props.conversationId ?? ''] ?? []).filter((task) => !task.planId && !task.goalId))
const loading = computed(() => store.loading[props.conversationId ?? ''])
const error = computed(() => store.errors[props.conversationId ?? ''])
const options = computed(() => tasks.value.map((task) => ({ label: task.title, value: task.id })))
const currentTask = computed(() => currentConversationTask(
  tasks.value,
  store.selectedByConversation[props.conversationId ?? ''],
))
const displayStatus = computed(() => currentTask.value ? taskHeaderLabel(currentTask.value) : '')

function reload(): void {
  if (props.conversationId) void store.refresh(props.conversationId)
}

function selectTask(taskId: string): void {
  if (props.conversationId) store.select(props.conversationId, taskId)
}

function operationStatusLabel(status: string): string {
  if (status === 'applied') return '已生效'
  if (status === 'failed') return '失败'
  if (status === 'unknown') return '待核验'
  if (status === 'pending') return '待处理'
  return status
}
</script>

<style scoped>
.task-overview { display: grid; gap: var(--w-space-2); width: min(360px, calc(100vw - var(--w-space-8))); padding: var(--w-space-3); }
.overview-heading, .task-title { display: flex; align-items: center; justify-content: space-between; gap: var(--w-space-2); }
.overview-heading { color: var(--w-color-text-2); font-size: var(--w-font-size-sm); }
.task-title { margin: 0; font-size: var(--w-font-size); overflow-wrap: anywhere; }
.task-copy, .task-failure { margin: 0; color: var(--w-color-text-2); font-size: var(--w-font-size-sm); overflow-wrap: anywhere; }
.task-checkpoint { color: var(--w-color-text); }
.task-failure { color: var(--w-color-danger); }
.overview-section { display: grid; gap: var(--w-space-1); padding-top: var(--w-space-2); border-top: 1px solid var(--w-color-border); }
.overview-section h4 { margin: 0; color: var(--w-color-text-2); font-size: var(--w-font-size-sm); font-weight: 500; }
.operation-list { display: grid; gap: var(--w-space-2); margin: 0; padding: 0; list-style: none; }
.operation-list li { display: grid; grid-template-columns: minmax(0, 1fr) auto; gap: var(--w-space-1); font-size: var(--w-font-size-sm); }
.operation-list p { grid-column: 1 / -1; margin: 0; color: var(--w-color-text-2); overflow-wrap: anywhere; }
</style>
