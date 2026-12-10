<template>
  <n-popover
    v-if="conversationId && (currentTask || loading || error)"
    v-model:show="show"
    trigger="click"
    placement="bottom-end"
    :show-arrow="false"
    :content-style="{ padding: '0' }"
  >
    <template #trigger>
      <button ref="trigger" class="tasks-trigger" type="button" :aria-label="triggerLabel" :aria-expanded="show" @keydown.esc.stop="close">
        <Icon name="list" />
        <span>任务</span>
        <span v-if="currentTask" class="tasks-count">{{ headerLabel }}</span>
      </button>
    </template>

    <section class="tasks-panel" aria-label="对话任务" :aria-busy="loading" @keydown.esc.stop="close">
      <header class="tasks-heading">
        <strong>任务</strong>
        <n-button quaternary size="tiny" aria-label="关闭任务清单" @click="close"><Icon name="close" /></n-button>
      </header>
      <div class="tasks-content">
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
          <div class="task-overview">
            <strong>{{ currentTask.title }}</strong>
            <span>{{ displayStatus }}</span>
          </div>
          <p v-if="currentTask.objective" class="task-context">{{ currentTask.objective }}</p>
          <p v-if="currentTask.completionCriteria" class="task-context">完成条件：{{ currentTask.completionCriteria }}</p>
          <p v-if="!isRunning && taskDescription(currentTask)" class="task-context task-description">{{ taskDescription(currentTask) }}</p>
          <WorkItemsList :items="currentTask.workItems ?? []" />

          <div v-if="blockingOperation" class="task-blocked" role="alert">
            <strong>需要确认</strong>
            <p>{{ toolDisplayName(blockingOperation.tool) }}的结果无法确认。</p>
            <div class="blocked-actions">
              <n-button size="tiny" secondary :disabled="acting" @click="resolveBlocking('verified_applied')">已生效</n-button>
              <n-button size="tiny" secondary :disabled="acting" @click="resolveBlocking('verified_not_applied')">未生效</n-button>
              <n-button size="tiny" secondary :disabled="acting" @click="resolveBlocking('retry_authorized')">允许重试</n-button>
            </div>
          </div>

          <div class="task-actions">
            <n-button v-if="currentRunId" size="tiny" quaternary @click="openRunDetails">查看执行记录</n-button>
            <n-button
              v-if="showPrimaryAction && !blockingOperation && !isRunning"
              size="tiny"
              type="primary"
              :disabled="acting"
              @click="runPrimaryAction"
            >{{ taskPrimaryLabel(currentTask) }}</n-button>
            <n-button v-if="canEnd && !endTarget" size="tiny" quaternary type="error" :disabled="acting" @click="endTarget = currentTask">结束任务</n-button>
          </div>
          <div v-if="endTarget" class="task-end">
            <p>结束「{{ endTarget.title }}」？已有的执行记录和结果会保留。</p>
            <div class="task-actions">
              <n-button size="tiny" quaternary :disabled="acting" @click="endTarget = null">取消</n-button>
              <n-button size="tiny" type="error" :loading="acting" @click="endCurrent">确认结束</n-button>
            </div>
          </div>
        </template>
      </div>
    </section>
  </n-popover>
  <n-drawer
    v-model:show="showRunDetails"
    placement="right"
    width="min(560px, 100vw)"
    :show-mask="true"
    :content-style="{ padding: '0' }"
  >
    <div class="run-drawer-body">
      <RunResultPanel v-if="conversationId && currentRunId" :conversation-id="conversationId" :run-id="currentRunId" />
    </div>
  </n-drawer>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useMessage } from 'naive-ui'
import type { ConversationTaskDTO } from '@/api'
import { toolDisplayName } from '@/composables/toolPresentation'
import {
  taskCanContinue,
  taskDescription,
  taskDisplayStatus,
  taskHeaderLabel,
  taskPrimaryLabel,
  type TaskAction,
} from '@/composables/taskPresentation'
import {
  conversationTaskActive,
  useConversationTasksStore,
  type OperationResolution,
} from '@/stores/conversationTasks'
import Icon from './Icon.vue'
import RunResultPanel from './RunResultPanel.vue'
import WorkItemsList from './WorkItemsList.vue'

const props = defineProps<{ conversationId: string | null }>()
const emit = defineEmits<{
  (e: 'task-action', action: TaskAction, task: ConversationTaskDTO): void
}>()

const store = useConversationTasksStore()
const message = useMessage()
const trigger = ref<HTMLButtonElement>()
const show = ref(false)
const showRunDetails = ref(false)
const acting = ref(false)
const endTarget = ref<ConversationTaskDTO | null>(null)

const tasks = computed(() => store.lists[props.conversationId ?? ''] ?? [])
const loading = computed(() => store.loading[props.conversationId ?? ''])
const error = computed(() => store.errors[props.conversationId ?? ''])
const options = computed(() => tasks.value.map((task) => ({ label: task.title, value: task.id })))
const currentTask = computed(() => {
  const selectedId = store.selectedByConversation[props.conversationId ?? '']
  return tasks.value.find((task) => task.id === selectedId) ??
    tasks.value.find(conversationTaskActive) ?? tasks.value.find(taskCanContinue) ?? tasks.value[0]
})
const currentRunId = computed(() => currentTask.value?.activeRunId || currentTask.value?.lastRunId)
const isRunning = computed(() => {
  const task = currentTask.value
  return !!task && (conversationTaskActive(task) || store.starting[task.id])
})
const displayStatus = computed(() => isRunning.value ? '运行中' : currentTask.value ? taskDisplayStatus(currentTask.value) : '')
const headerLabel = computed(() => {
  const task = currentTask.value
  if (!task) return ''
  if (!isRunning.value) return taskHeaderLabel(task)
  const total = task.progress?.total ?? task.workItems?.length ?? 0
  return total > 0 ? `运行中 · ${task.progress?.completed ?? 0}/${total}` : '运行中'
})
const triggerLabel = computed(() => !currentTask.value ? '对话任务' :
  currentTask.value.title + '，' + headerLabel.value,
)
const blockingOperation = computed(() => {
  const task = currentTask.value
  if (!task || task.recovery.kind !== 'review_operations') return undefined
  return task.operations?.find((operation) =>
    operation.reviewRequired && ['unknown', 'pending'].includes(operation.status),
  )
})
const canEnd = computed(() => {
  const task = currentTask.value
  return task && !task.planId && !task.goalId && !conversationTaskActive(task) && !isRunning.value && !['completed', 'ended'].includes(task.status)
})
const showPrimaryAction = computed(() => {
  const action = currentTask.value?.recovery.primaryAction
  return !!action && action !== 'continue' && action !== 'view_run'
})

watch(() => props.conversationId, () => { show.value = false; showRunDetails.value = false })
watch(() => currentTask.value?.id, () => { endTarget.value = null })
watch(show, (open) => { if (open) reload() })
watch(() => store.overviewRequest, (request) => {
  if (request?.conversationId !== props.conversationId) return
  show.value = true
})

function reload(): void {
  if (props.conversationId) void store.refresh(props.conversationId)
}

function selectTask(taskId: string): void {
  if (props.conversationId) store.select(props.conversationId, taskId)
}

function close(): void {
  show.value = false
  endTarget.value = null
  trigger.value?.focus()
}

function openRunDetails(): void {
  if (!currentRunId.value) return
  show.value = false
  showRunDetails.value = true
}

function runPrimaryAction(): void {
  const task = currentTask.value
  if (!task?.recovery.primaryAction || blockingOperation.value) return
  close()
  emit('task-action', task.recovery.primaryAction as TaskAction, task)
}

async function resolveBlocking(resolution: OperationResolution): Promise<void> {
  const task = currentTask.value
  const operation = blockingOperation.value
  if (!task || !operation || acting.value) return
  if (!store.currentRevision(task)) {
    message.error('任务状态已更新，请刷新后重试。')
    return
  }
  acting.value = true
  try {
    await store.resolveOperation(task, operation.id, resolution, resolutionEvidence(resolution))
  } catch (cause: unknown) {
    message.error(cause instanceof Error ? cause.message : String(cause))
  } finally {
    acting.value = false
  }
}

async function endCurrent(): Promise<void> {
  const task = endTarget.value
  if (!task || acting.value || !canEnd.value || task.id !== currentTask.value?.id) return
  if (!store.currentRevision(task)) {
    message.error('任务状态已更新，请重新选择后再结束。')
    endTarget.value = null
    return
  }
  acting.value = true
  try {
    await store.end(task)
    if (endTarget.value === task) endTarget.value = null
  } catch (cause: unknown) {
    message.error(cause instanceof Error ? cause.message : String(cause))
  } finally {
    acting.value = false
  }
}

function resolutionEvidence(resolution: OperationResolution): string {
  switch (resolution) {
    case 'verified_applied': return '用户确认操作已生效'
    case 'verified_not_applied': return '用户确认操作未生效'
    case 'retry_authorized': return '用户确认允许重试'
    case 'accepted_failure': return '用户接受失败并继续'
    case 'superseded': return '用户确认已被后续步骤替代'
  }
}
</script>

<style scoped>
.tasks-trigger {
  display: inline-flex;
  align-items: center;
  gap: var(--w-space-1);
  min-height: 28px;
  padding: 0 var(--w-space-2);
  border: 0;
  border-radius: var(--w-radius-sm);
  background: transparent;
  color: var(--w-color-text-2);
  font: inherit;
  font-size: var(--w-font-size-sm);
  white-space: nowrap;
  cursor: pointer;
}
.tasks-trigger:hover, .tasks-trigger[aria-expanded='true'] { background: var(--w-color-surface-2); color: var(--w-color-text); }
.tasks-trigger:focus-visible { outline: 2px solid var(--w-color-primary); outline-offset: 1px; }
.tasks-count { color: var(--w-color-text); font-variant-numeric: tabular-nums; white-space: nowrap; }
.tasks-panel {
  width: min(360px, calc(100vw - var(--w-space-8)));
  overflow: hidden;
  border: 1px solid var(--w-color-border);
  border-radius: var(--w-radius-md);
  background: var(--w-color-surface);
  color: var(--w-color-text);
}
.tasks-heading, .task-overview, .task-actions { display: flex; align-items: center; gap: var(--w-space-2); }
.tasks-heading, .task-overview { justify-content: space-between; }
.tasks-heading { min-height: var(--w-page-header-height); padding: 0 var(--w-space-3); border-bottom: 1px solid var(--w-color-border); }
.tasks-content { display: grid; gap: var(--w-space-2); max-height: min(460px, 58vh); overflow: auto; padding: var(--w-space-3); }
.task-overview strong { min-width: 0; overflow-wrap: anywhere; }
.task-overview span { flex-shrink: 0; color: var(--w-color-text-2); font-size: var(--w-font-size-sm); }
.task-context { margin: 0; color: var(--w-color-text-2); font-size: var(--w-font-size-sm); overflow-wrap: anywhere; }
.task-description { color: var(--w-color-text); }
.task-actions { flex-wrap: wrap; justify-content: flex-end; }
.task-blocked { display: grid; gap: var(--w-space-2); padding: var(--w-space-3); border: 1px solid var(--w-color-warning); border-radius: var(--w-radius-sm); }
.task-blocked p { margin: 0; color: var(--w-color-text-2); font-size: var(--w-font-size-sm); }
.blocked-actions { display: flex; flex-wrap: wrap; gap: var(--w-space-1); }
.task-end { display: grid; gap: var(--w-space-2); padding: var(--w-space-2); border: 1px solid var(--w-color-border); border-radius: var(--w-radius-sm); }
.task-end p { margin: 0; color: var(--w-color-text-2); font-size: var(--w-font-size-sm); }
.run-drawer-body { height: 100%; min-height: 0; }
</style>
