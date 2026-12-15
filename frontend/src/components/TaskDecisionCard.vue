<template>
  <section
    class="task-decision-card"
    :class="{ embedded }"
    :data-task-id="task.id"
    tabindex="-1"
    aria-label="任务决策"
  >
    <div class="decision-heading">
      <TaskStatusBadge :task="task" />
      <span v-if="!source" class="decision-title" :title="task.title">{{ task.title || '历史任务' }}</span>
      <span v-if="task.progress?.total" class="decision-progress">已完成 {{ task.progress.completed }}/{{ task.progress.total }} 项</span>
      <div v-if="task.recovery.kind !== 'review_operations'" class="decision-actions">
        <n-button
          v-for="action in actions"
          :key="action"
          size="small"
          secondary
          :type="action === 'continue' ? 'primary' : undefined"
          :disabled="actionDisabled(action)"
          :loading="submitting === task.id && (action === 'recheck' || action === 'continue')"
          @click="runAction(task, action)"
        >{{ actionLabel(action) }}</n-button>
      </div>
    </div>
    <p v-if="description" class="decision-copy">{{ description }}</p>
    <TaskWorkspaceNotice :task="task" />
    <ul v-if="staleOperations.length" class="stale-operations" aria-label="历史回执">
      <li v-for="operation in staleOperations" :key="operation.id">
        <span class="stale-label">历史回执已过期</span>
        <strong>{{ toolDisplayName(operation.tool) }}</strong>
        <code v-if="operation.scope">{{ operation.scope }}</code>
      </li>
    </ul>

    <template v-if="task.recovery.kind === 'review_operations'">
      <article
        v-for="operation in blockingOperations"
        :key="operation.id"
        class="operation-review"
      >
        <strong>{{ toolDisplayName(operation.tool) }}</strong>
        <p v-if="operation.scope" class="operation-scope">{{ operation.scope }}</p>
        <p v-if="operation.evidence" class="operation-evidence">{{ operation.evidence }}</p>
        <div class="decision-actions">
          <n-button size="tiny" secondary :disabled="!!acting" @click="resolve(task, operation.id, 'verified_applied')">已生效</n-button>
          <n-button size="tiny" secondary :disabled="!!acting" @click="resolve(task, operation.id, 'verified_not_applied')">未生效</n-button>
          <n-button size="tiny" secondary :disabled="!!acting" @click="resolve(task, operation.id, 'retry_authorized')">允许重试</n-button>
        </div>
      </article>
    </template>
  </section>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { useMessage } from 'naive-ui'
import type { ConversationTaskDTO, MessageDTO } from '@/api'
import { useConversationStore } from '@/stores/conversation'
import { useConversationTasksStore, type OperationResolution } from '@/stores/conversationTasks'
import { runPauseReason, taskDecisionActions, taskDescription, taskFailureDescription, type TaskAction } from '@/composables/taskPresentation'
import { toolDisplayName } from '@/composables/toolPresentation'
import TaskStatusBadge from './TaskStatusBadge.vue'
import TaskWorkspaceNotice from './TaskWorkspaceNotice.vue'

const props = defineProps<{ task: ConversationTaskDTO; source?: MessageDTO; submitting?: string }>()
const emit = defineEmits<{ (e: 'task-action', action: TaskAction, task: ConversationTaskDTO): void }>()
const store = useConversationTasksStore()
const conversation = useConversationStore()
const message = useMessage()
const acting = ref('')
const actions = computed(() => taskDecisionActions(props.task))
const embedded = computed(() => props.source?.status === 'error' && !runPauseReason(props.source.failureCode))
const description = computed(() => {
  const text = taskDescription(props.task)
  if (embedded.value && text === taskFailureDescription(props.source?.failureCode ?? '')) return ''
  return text
})
const blockingOperations = computed(() => (props.task.operations ?? []).filter(operation =>
  operation.reviewRequired && ['unknown', 'pending'].includes(operation.status),
))
const staleOperations = computed(() => (props.task.operations ?? []).filter(operation => operation.evidenceStale))

function actionLabel(action: TaskAction): string {
  if (action === 'continue') return '继续执行'
  if (action === 'recheck') return '重新核对工作区'
  if (action === 'open_settings') return '检查模型配置'
  return '查看任务'
}

function ensureCurrent(task: ConversationTaskDTO): boolean {
  if (store.currentRevision(task)) return true
  message.error('任务状态已更新，请刷新后重试。')
  void store.refresh(task.conversationId)
  return false
}

function actionDisabled(action: TaskAction): boolean {
  return !!acting.value || !!props.submitting || (action === 'continue' && conversation.busy)
}

function runAction(task: ConversationTaskDTO, action: TaskAction): void {
  if (actionDisabled(action) || !ensureCurrent(task)) return
  emit('task-action', action, task)
}

async function resolve(task: ConversationTaskDTO, operationId: string, resolution: OperationResolution): Promise<void> {
  if (acting.value || !ensureCurrent(task)) return
  acting.value = `${task.id}:${operationId}`
  try {
    await store.resolveOperation(task, operationId, resolution, resolutionEvidence(resolution))
  } catch (cause: unknown) {
    message.error(cause instanceof Error ? cause.message : String(cause))
  } finally {
    acting.value = ''
  }
}

function resolutionEvidence(resolution: OperationResolution): string {
  if (resolution === 'verified_applied') return '用户确认操作已生效'
  if (resolution === 'verified_not_applied') return '用户确认操作未生效'
  return '用户确认允许重试'
}
</script>

<style scoped>
.task-decision-card {
  display: grid;
  gap: var(--w-space-2);
  margin-top: var(--w-space-2);
  padding: var(--w-space-2) var(--w-space-3);
  border: 1px solid var(--w-color-border);
  border-radius: var(--w-radius-md);
  background: var(--w-color-surface);
}
.task-decision-card.embedded {
  padding: var(--w-space-2) 0 0;
  border: 0;
  border-top: 1px solid var(--w-color-danger-border);
  border-radius: 0;
  background: transparent;
}
.decision-heading { display: flex; align-items: center; flex-wrap: wrap; gap: var(--w-space-2); min-width: 0; }
.decision-title { flex: 1 1 140px; min-width: 0; overflow: hidden; white-space: nowrap; text-overflow: ellipsis; }
.decision-progress { font-size: var(--w-font-size-xs); color: var(--w-color-text-2); font-variant-numeric: tabular-nums; }
.decision-heading .decision-actions { margin-inline-start: auto; }
.decision-copy, .operation-scope, .operation-evidence { margin: 0; color: var(--w-color-text-2); font-size: var(--w-font-size-sm); overflow-wrap: anywhere; }
.operation-review { display: grid; gap: var(--w-space-1); padding: var(--w-space-2); border: 1px solid var(--w-color-border); border-radius: var(--w-radius-sm); }
.stale-operations { display: grid; gap: var(--w-space-1); margin: 0; padding: var(--w-space-2); list-style: none; border: 1px solid var(--w-color-border); border-radius: var(--w-radius-sm); color: var(--w-color-text-2); font-size: var(--w-font-size-sm); }
.stale-operations li { display: flex; flex-wrap: wrap; align-items: center; gap: var(--w-space-2); }
.stale-label { color: var(--w-color-text-1); }
.stale-operations code { overflow-wrap: anywhere; }
.decision-actions { display: flex; flex-wrap: wrap; gap: var(--w-space-1); }
</style>
