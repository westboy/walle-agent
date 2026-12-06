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
        <span v-if="total" class="tasks-count">{{ completed }}/{{ total }}</span>
      </button>
    </template>

    <section class="tasks-panel" aria-label="会话任务" :aria-busy="loading" @keydown.esc.stop="close">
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
            aria-label="选择会话任务"
            @update:value="selectTask"
          />
          <div class="task-overview">
            <strong>{{ currentTask.title }}</strong>
            <span>{{ conversationTaskStatus(currentTask.status) }}</span>
          </div>
          <p v-if="currentTask.stopReason" class="task-context">{{ stopReasonLabel(currentTask.stopReason) }}</p>
          <WorkItemsList :items="currentTask.workItems ?? []" />
          <div v-if="reviewOperations.length" class="task-operations">
            <h3>操作核验</h3>
            <div v-for="operation in reviewOperations" :key="operation.id" class="task-operation">
              <div>
                <strong>{{ operation.tool }}</strong>
                <span>{{ operation.id }}</span>
                <p v-if="operation.status === 'verified_not_applied'">已确认未生效</p>
                <p v-if="operation.scope">{{ operation.scope }}</p>
              </div>
              <n-button size="tiny" secondary :disabled="acting" @click="startReview(operation.id)">
                {{ operation.status === 'verified_not_applied' ? '允许重试' : '核验' }}
              </n-button>
            </div>
          </div>
          <form v-if="review" class="task-review" @submit.prevent="saveReview">
            <strong>{{ review.retryOnly ? '允许重试' : '核验' }} {{ review.operationId }}</strong>
            <n-select v-if="!review.retryOnly" v-model:value="resolution" size="small" :options="resolutions" :disabled="acting" aria-label="核验结论" />
            <n-input
              v-model:value="evidence"
              :disabled="acting"
              type="textarea"
              :autosize="{ minRows: 2, maxRows: 4 }"
              :placeholder="reviewDecision === 'retry_authorized' ? '写明你确认允许重新执行的具体操作' : '填写能够确认实际结果的依据'"
              aria-label="核验依据"
            />
            <p v-if="reviewDecision === 'retry_authorized'" class="task-context">确认会保存重试授权。你继续任务时，操作仍按当时的审批规则执行。</p>
            <div class="task-actions">
              <n-button size="tiny" quaternary :disabled="acting" @click="review = null">取消</n-button>
              <n-button size="tiny" type="primary" attr-type="submit" :loading="acting" :disabled="!evidence.trim()">
                {{ reviewDecision === 'retry_authorized' ? '确认允许重试' : '确认核验' }}
              </n-button>
            </div>
          </form>
          <div class="task-actions">
            <n-button v-if="currentRunId" size="tiny" quaternary @click="openRun(currentRunId)">查看执行详情</n-button>
            <n-button
              v-if="currentTask.status === 'needs_review' && currentTask.stopReason === 'scope_changed'"
              size="tiny"
              secondary
              :loading="acting"
              @click="recheckWorkspace"
            >重新核对工作区</n-button>
            <n-button v-if="conversationTaskContinuable(currentTask)" size="tiny" type="primary" :disabled="acting" @click="continueCurrent">
              {{ currentTask.planId ? '查看计划' : currentTask.goalId ? '查看目标' : '继续任务' }}
            </n-button>
            <n-button v-if="canEnd && !endTarget" size="tiny" quaternary type="error" :disabled="acting" @click="endTarget = currentTask">结束任务</n-button>
          </div>
          <div v-if="endTarget" class="task-review">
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
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useMessage } from 'naive-ui'
import type { ConversationTaskDTO } from '@/api'
import { fullAccessStopReason } from '@/composables/approvalLabels'
import {
  conversationTaskActive, conversationTaskContinuable, conversationTaskStatus,
  useConversationTasksStore, type OperationResolution,
} from '@/stores/conversationTasks'
import Icon from './Icon.vue'
import WorkItemsList from './WorkItemsList.vue'

const props = defineProps<{ conversationId: string | null }>()
const emit = defineEmits<{
  (e: 'continue-task', task: ConversationTaskDTO): void
  (e: 'view-run', runId: string): void
}>()

const store = useConversationTasksStore()
const message = useMessage()
const trigger = ref<HTMLButtonElement>()
const show = ref(false)
const acting = ref(false)
const endTarget = ref<ConversationTaskDTO | null>(null)
const review = ref<{ task: ConversationTaskDTO; operationId: string; retryOnly: boolean } | null>(null)
const evidence = ref('')
const resolution = ref<OperationResolution>('verified_applied')
const reviewDecision = computed(() => review.value?.retryOnly ? 'retry_authorized' : resolution.value)
const resolutions = [
  { label: '确认已生效', value: 'verified_applied' },
  { label: '确认未生效', value: 'verified_not_applied' },
  { label: '确认允许重试', value: 'retry_authorized' },
]

const tasks = computed(() => store.lists[props.conversationId ?? ''] ?? [])
const loading = computed(() => store.loading[props.conversationId ?? ''])
const error = computed(() => store.errors[props.conversationId ?? ''])
const options = computed(() => tasks.value.map((task) => ({ label: task.title, value: task.id })))
const currentTask = computed(() => {
  const selectedId = store.selectedByConversation[props.conversationId ?? '']
  return tasks.value.find((task) => task.id === selectedId) ??
    tasks.value.find(conversationTaskActive) ?? tasks.value.find(conversationTaskContinuable) ?? tasks.value[0]
})
const currentRunId = computed(() => currentTask.value?.activeRunId || currentTask.value?.lastRunId)
const total = computed(() => currentTask.value?.workItems?.length ?? 0)
const completed = computed(() => currentTask.value?.workItems?.filter((item) =>
  item.status === 'completed' && !('needsReview' in item && item.needsReview),
).length ?? 0)
const triggerLabel = computed(() => !currentTask.value ? '会话任务' :
  currentTask.value.title + '，' + conversationTaskStatus(currentTask.value.status) + '，已完成 ' + completed.value + ' 项，共 ' + total.value + ' 项',
)
const reviewOperations = computed(() => {
  const task = currentTask.value
  if (!task || task.activeRunId || ['completed', 'ended'].includes(task.status)) return []
  return (task.operations ?? []).filter((operation) =>
    operation.status === 'verified_not_applied' ||
    (task.status === 'needs_review' && ['unknown', 'pending'].includes(operation.status)),
  )
})
const canEnd = computed(() => {
  const task = currentTask.value
  return task && !task.planId && !task.goalId && !conversationTaskActive(task) && !['completed', 'ended'].includes(task.status)
})

watch(() => props.conversationId, () => { show.value = false })
watch(() => currentTask.value?.id, clearActions)
watch(show, (open) => { if (open) reload() })
watch(() => store.overviewRequest, (request) => {
  if (request?.conversationId !== props.conversationId) return
  show.value = true
})

function clearActions(): void {
  review.value = null
  endTarget.value = null
}

function reload(): void {
  if (props.conversationId) void store.refresh(props.conversationId)
}

function selectTask(taskId: string): void {
  if (props.conversationId) store.select(props.conversationId, taskId)
}

function close(): void {
  show.value = false
  clearActions()
  trigger.value?.focus()
}

function openRun(runId: string): void {
  close()
  emit('view-run', runId)
}

function continueCurrent(): void {
  const task = currentTask.value
  if (!task) return
  close()
  emit('continue-task', task)
}

function startReview(operationId: string): void {
  const task = currentTask.value
  const operation = reviewOperations.value.find((item) => item.id === operationId)
  if (!task || !operation) return
  review.value = { task, operationId, retryOnly: operation.status === 'verified_not_applied' }
  resolution.value = 'verified_applied'
  evidence.value = ''
}

async function saveReview(): Promise<void> {
  const selection = review.value
  if (!selection || acting.value || !evidence.value.trim()) return
  if (currentTask.value?.revision !== selection.task.revision || !store.currentRevision(selection.task)) {
    message.error('任务状态已更新，请重新打开这项操作后核验。')
    return
  }
  acting.value = true
  try {
    await store.resolveOperation(selection.task, selection.operationId, reviewDecision.value, evidence.value.trim())
    if (review.value === selection) review.value = null
  } catch (cause: unknown) {
    message.error(cause instanceof Error ? cause.message : String(cause))
  } finally {
    acting.value = false
  }
}

async function endCurrent(): Promise<void> {
  const task = endTarget.value
  if (!task || acting.value || !canEnd.value || task.id !== currentTask.value?.id) return
  if (currentTask.value.revision !== task.revision || !store.currentRevision(task)) {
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

async function recheckWorkspace(): Promise<void> {
  const task = currentTask.value
  if (!task || acting.value || task.status !== 'needs_review' || task.stopReason !== 'scope_changed') return
  acting.value = true
  try {
    await store.recheckWorkspace(task)
  } catch (cause: unknown) {
    message.error(cause instanceof Error ? cause.message : String(cause))
  } finally {
    acting.value = false
  }
}

function stopReasonLabel(reason: string): string {
  switch (reason) {
    case 'interrupted': return '上次执行中断'
    case 'cancelled':
    case 'user_stopped': return '用户停止了上次执行'
    case 'iteration_limit': return '上次执行达到迭代上限'
    case 'result_unknown':
    case 'unknown_effect': return '有操作的实际结果待核验'
    case 'scope_changed': return '工作区状态有变化，请核对已有结果。'
    default: return fullAccessStopReason(reason) || reason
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
.tasks-count { color: var(--w-color-text); font-variant-numeric: tabular-nums; }
.tasks-panel {
  width: min(360px, calc(100vw - var(--w-space-8)));
  overflow: hidden;
  border: 1px solid var(--w-color-border);
  border-radius: var(--w-radius-md);
  background: var(--w-color-surface);
  color: var(--w-color-text);
}
.tasks-heading, .task-overview, .task-actions, .task-operation { display: flex; align-items: center; gap: var(--w-space-2); }
.tasks-heading, .task-overview { justify-content: space-between; }
.tasks-heading { min-height: var(--w-page-header-height); padding: 0 var(--w-space-3); border-bottom: 1px solid var(--w-color-border); }
.tasks-content { display: grid; gap: var(--w-space-2); max-height: min(460px, 58vh); overflow: auto; padding: var(--w-space-3); }
.task-overview strong, .task-operation > div { min-width: 0; overflow-wrap: anywhere; }
.task-overview span { flex-shrink: 0; color: var(--w-color-text-2); font-size: var(--w-font-size-sm); }
.task-context, .task-operation p, .task-operation span { color: var(--w-color-text-2); font-size: var(--w-font-size-sm); overflow-wrap: anywhere; }
.task-actions { flex-wrap: wrap; justify-content: flex-end; }
.task-operations, .task-review { display: grid; gap: var(--w-space-2); }
.task-operations h3 { font-size: var(--w-font-size); }
.task-operation { justify-content: space-between; padding: var(--w-space-1) 0; border-bottom: 1px solid var(--w-color-border); }
.task-operation span { display: block; font-family: var(--w-font-mono); }
.task-review { padding: var(--w-space-2); border: 1px solid var(--w-color-border); border-radius: var(--w-radius-sm); }
.task-review strong { overflow-wrap: anywhere; }
</style>
