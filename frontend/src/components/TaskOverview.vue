<template>
  <section class="task-overview" aria-label="任务概览" :aria-busy="loading">
    <header class="overview-heading">
      <div class="overview-title">
        <strong>任务</strong>
        <span class="overview-count">{{ count }}</span>
      </div>
      <span v-if="currentTask" class="overview-status">{{ displayStatus }}</span>
    </header>

    <p v-if="error" class="overview-error" role="alert">
      {{ error }}
      <n-button quaternary size="tiny" @click="reload">重试</n-button>
    </p>
    <template v-else-if="currentTask">
      <p v-if="tasks.length > 1" class="task-current-title" :title="currentTask.title">{{ currentTask.title }}</p>
      <p v-if="currentActivity" class="task-current-activity" role="status">
        <Icon name="activity" aria-hidden="true" />
        <span>{{ currentActivity }}</span>
      </p>
      <div v-if="currentTask.workItems?.length" class="task-list">
        <WorkItemsList :items="currentTask.workItems" compact :show-active-form="!currentActivity" />
      </div>
      <p v-else class="task-empty">{{ currentTask.title }} 尚未拆分工作项</p>

      <TaskOverviewResults
        :conversation-id="props.conversationId ?? ''"
        :run-id="taskOverviewRunId(currentTask)"
        :active="active"
      />

      <section class="subagent-section" aria-label="子智能体">
        <h4>
          <span>子智能体</span>
          <span>{{ subagents.length || '暂无' }}</span>
        </h4>
        <ul v-if="subagents.length" class="subagent-list">
          <li v-for="subagent in subagents" :key="subagent.childRunId">
            <Icon name="git" />
            <span class="subagent-brief" :title="subagent.brief">{{ subagent.brief || '子任务' }}</span>
            <span class="subagent-state" :class="subagent.status">{{ subagent.status === 'done' ? '已完成' : '运行中' }}</span>
          </li>
        </ul>
      </section>
    </template>
    <p v-else class="task-empty" role="status">{{ loading ? '正在读取任务…' : '暂无任务' }}</p>
  </section>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useConversationTasksStore } from '@/stores/conversationTasks'
import { useConversationStore } from '@/stores/conversation'
import { currentConversationTask, taskDisplayStatus } from '@/composables/taskPresentation'
import { taskOverviewCount, taskOverviewCurrentActivity, taskOverviewRunId, taskOverviewSubagents } from '@/composables/taskOverview'
import Icon from './Icon.vue'
import TaskOverviewResults from './TaskOverviewResults.vue'
import WorkItemsList from './WorkItemsList.vue'

const props = withDefaults(defineProps<{ conversationId: string | null; includeLinked?: boolean; active?: boolean }>(), {
  active: true,
})
const store = useConversationTasksStore()
const conversationStore = useConversationStore()
const tasks = computed(() => (store.lists[props.conversationId ?? ''] ?? []).filter((task) =>
  props.includeLinked || (!task.planId && !task.goalId),
))
const loading = computed(() => store.loading[props.conversationId ?? ''])
const error = computed(() => store.errors[props.conversationId ?? ''])
const currentTask = computed(() => currentConversationTask(
  tasks.value,
  store.selectedByConversation[props.conversationId ?? ''],
))
const count = computed(() => taskOverviewCount(currentTask.value))
const currentActivity = computed(() => taskOverviewCurrentActivity(currentTask.value))
const displayStatus = computed(() => currentTask.value ? taskDisplayStatus(currentTask.value) : '')
const subagents = computed(() => taskOverviewSubagents(
  conversationStore.messages[props.conversationId ?? ''] ?? [],
  conversationStore.subagents,
  taskOverviewRunId(currentTask.value),
))

function reload(): void {
  if (props.conversationId) void store.refresh(props.conversationId)
}
</script>

<style scoped>
.task-overview {
  width: min(320px, calc(100vw - var(--w-space-8)));
  overflow: hidden;
  border: 1px solid var(--w-color-border);
  border-radius: var(--w-radius-md);
  background: var(--w-color-surface);
  color: var(--w-color-text);
}
.overview-heading {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--w-space-2);
  min-height: var(--w-page-header-height);
  padding: 0 var(--w-space-3);
  border-bottom: 1px solid var(--w-color-border);
}
.overview-title { display: flex; align-items: baseline; gap: var(--w-space-2); }
.overview-title strong { font-size: var(--w-font-size); font-weight: 600; }
.overview-count, .overview-status { color: var(--w-color-text-2); font-size: var(--w-font-size-sm); font-variant-numeric: tabular-nums; }
.task-current-title { margin: 0; padding: var(--w-space-2) var(--w-space-3) 0; overflow: hidden; color: var(--w-color-text-2); font-size: var(--w-font-size-sm); text-overflow: ellipsis; white-space: nowrap; }
.task-current-activity { display: flex; align-items: center; gap: var(--w-space-2); margin: 0; padding: var(--w-space-2) var(--w-space-3) 0; color: var(--w-color-info); font-size: var(--w-font-size-sm); }
.task-current-activity .w-icon { flex-shrink: 0; }
.task-list { max-height: min(360px, 50vh); overflow: auto; padding: var(--w-space-1) 0; }
.task-empty { margin: 0; padding: var(--w-space-4) var(--w-space-3); color: var(--w-color-text-2); font-size: var(--w-font-size-sm); }
.overview-error { display: flex; align-items: center; justify-content: space-between; gap: var(--w-space-2); margin: 0; padding: var(--w-space-3); color: var(--w-color-danger); font-size: var(--w-font-size-sm); }
.subagent-section { padding: var(--w-space-2) var(--w-space-3); border-top: 1px solid var(--w-color-border); }
.subagent-section h4 { display: flex; align-items: center; justify-content: space-between; gap: var(--w-space-2); margin: 0 0 var(--w-space-1); color: var(--w-color-text-2); font-size: var(--w-font-size-sm); font-weight: 500; }
.subagent-list { display: grid; gap: var(--w-space-1); max-height: 132px; margin: 0; padding: 0; overflow: auto; list-style: none; }
.subagent-list li { display: grid; grid-template-columns: auto minmax(0, 1fr) auto; align-items: center; gap: var(--w-space-2); min-width: 0; color: var(--w-color-text-2); font-size: var(--w-font-size-sm); }
.subagent-list li > .w-icon { color: var(--w-color-agent); }
.subagent-brief { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.subagent-state { flex-shrink: 0; color: var(--w-color-text-3); font-size: var(--w-font-size-xs); }
.subagent-state.running { color: var(--w-color-info); }
.subagent-state.done { color: var(--w-color-success); }
</style>
