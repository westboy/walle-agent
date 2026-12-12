<template>
  <section class="task-overview" aria-label="任务概览" :aria-busy="loading">
    <header class="overview-heading">
      <div class="overview-title">
        <strong>任务</strong>
        <span class="overview-count">{{ count }}</span>
      </div>
      <div v-if="currentTask" class="overview-meta">
        <span class="overview-status">{{ displayStatus }}</span>
        <span v-if="elapsedLabel" class="overview-elapsed" aria-live="off">{{ elapsedLabel }}</span>
      </div>
    </header>

    <p v-if="error" class="overview-error" role="alert">
      {{ error }}
      <n-button quaternary size="tiny" @click="reload">重试</n-button>
    </p>
    <template v-else-if="currentTask">
      <p v-if="currentActivity" class="task-current-activity" role="status" :title="currentActivity">
        <Icon name="activity" aria-hidden="true" />
        <span>{{ currentActivity }}</span>
      </p>
      <div v-if="currentTask.workItems?.length" class="task-list">
        <WorkItemsList :items="currentTask.workItems" compact :show-active-form="!currentActivity" />
      </div>
      <p v-else class="task-empty">尚未拆分工作项</p>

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
import { computed, ref, watch } from 'vue'
import { useConversationTasksStore } from '@/stores/conversationTasks'
import { useConversationStore } from '@/stores/conversation'
import { currentConversationTask, taskDisplayStatus } from '@/composables/taskPresentation'
import { taskOverviewCount, taskOverviewCurrentActivity, taskOverviewElapsedLabel, taskOverviewRunId, taskOverviewSubagents } from '@/composables/taskOverview'
import { isMeasured } from '@/composables/observabilityFormat'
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
const runId = computed(() => taskOverviewRunId(currentTask.value))
const metrics = computed(() => conversationStore.getRunMetrics(props.conversationId, runId.value))
const nowMs = ref(Date.now())
const elapsedLabel = computed(() => taskOverviewElapsedLabel(metrics.value, nowMs.value))
const subagents = computed(() => taskOverviewSubagents(
  conversationStore.messages[props.conversationId ?? ''] ?? [],
  conversationStore.subagents,
  runId.value,
))

watch(
  [() => props.active, runId, () => metrics.value?.running, () => metrics.value?.startedAtMs],
  ([active, , running, startedAt], _, onCleanup) => {
    nowMs.value = Date.now()
    if (!active || !running || !isMeasured(startedAt)) return
    const timer = window.setInterval(() => { nowMs.value = Date.now() }, 1_000)
    onCleanup(() => window.clearInterval(timer))
  },
  { immediate: true },
)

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
.overview-meta { display: grid; justify-items: end; gap: var(--w-space-2); line-height: 1.3; }
.overview-count, .overview-status { color: var(--w-color-text-2); font-size: var(--w-font-size-sm); font-variant-numeric: tabular-nums; }
.overview-elapsed { color: var(--w-color-text-3); font-size: var(--w-font-size-xs); font-variant-numeric: tabular-nums; }
.task-current-activity { display: flex; align-items: center; gap: var(--w-space-2); margin: var(--w-space-2) var(--w-space-3) 0; padding: var(--w-space-2); border: 1px solid var(--w-color-border); border-radius: var(--w-radius-sm); background: var(--w-color-surface-2); color: var(--w-color-text); font-size: var(--w-font-size-sm); line-height: 1.4; }
.task-current-activity .w-icon { flex-shrink: 0; color: var(--w-color-info); }
.task-current-activity span { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.task-list { max-height: min(360px, 50vh); overflow: auto; padding: var(--w-space-2) 0 var(--w-space-1); }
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
