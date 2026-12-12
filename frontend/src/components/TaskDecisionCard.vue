<template>
  <section
    v-for="task in decisionTasks"
    :key="task.id"
    class="task-decision-card"
    :data-task-id="task.id"
    tabindex="-1"
    aria-label="任务决策"
  >
    <header class="decision-heading">
      <div>
        <strong>{{ task.title }}</strong>
        <p v-if="task.objective" class="decision-objective">{{ task.objective }}</p>
      </div>
      <span class="decision-status">{{ taskDisplayStatus(task) }}</span>
    </header>

    <p v-if="description(task)" class="decision-copy">{{ description(task) }}</p>

    <template v-if="task.recovery.kind === 'review_operations'">
      <p v-if="!blockingOperations(task).length" class="decision-copy">没有待核验操作，请刷新任务状态。</p>
      <article
        v-for="operation in blockingOperations(task)"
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

    <div v-else class="decision-actions">
      <n-button
        v-for="action in decisionActions(task)"
        :key="action"
        size="tiny"
        :type="action === 'continue' ? 'primary' : undefined"
        :disabled="!!acting || !!submitting"
        :loading="submitting === task.id && action === 'recheck'"
        @click="runAction(task, action)"
      >{{ actionLabel(action) }}</n-button>
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { useMessage } from 'naive-ui'
import type { ConversationTaskDTO } from '@/api'
import { useConversationTasksStore, type OperationResolution } from '@/stores/conversationTasks'
import {
  taskDecisionActions,
  taskDescription,
  taskDisplayStatus,
  taskNeedsDecision,
  type TaskAction,
} from '@/composables/taskPresentation'
import { toolDisplayName } from '@/composables/toolPresentation'

const props = defineProps<{ conversationId: string | null; submitting?: string }>()
const emit = defineEmits<{ (e: 'task-action', action: TaskAction, task: ConversationTaskDTO): void }>()
const store = useConversationTasksStore()
const message = useMessage()
const acting = ref('')

const decisionTasks = computed(() =>
  (store.lists[props.conversationId ?? ''] ?? []).filter(taskNeedsDecision),
)

function description(task: ConversationTaskDTO): string {
  return taskDescription(task)
}

function blockingOperations(task: ConversationTaskDTO): ConversationTaskDTO['operations'][number][] {
  return (task.operations ?? []).filter((operation) =>
    operation.reviewRequired && ['unknown', 'pending'].includes(operation.status),
  )
}

function decisionActions(task: ConversationTaskDTO): TaskAction[] {
  return taskDecisionActions(task)
}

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

function runAction(task: ConversationTaskDTO, action: TaskAction): void {
  if (acting.value || props.submitting || !ensureCurrent(task)) return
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
  margin-bottom: var(--w-space-3);
  padding: var(--w-space-3);
  border: 1px solid var(--w-color-warning);
  border-radius: var(--w-radius-md);
  background: var(--w-color-surface);
}
.decision-heading { display: flex; align-items: flex-start; justify-content: space-between; gap: var(--w-space-3); }
.decision-heading strong { font-size: var(--w-font-size); }
.decision-objective, .decision-copy, .operation-scope, .operation-evidence { margin: 0; color: var(--w-color-text-2); font-size: var(--w-font-size-sm); overflow-wrap: anywhere; }
.decision-status { flex-shrink: 0; color: var(--w-color-warning); font-size: var(--w-font-size-sm); }
.operation-review { display: grid; gap: var(--w-space-1); padding: var(--w-space-2); border: 1px solid var(--w-color-border); border-radius: var(--w-radius-sm); }
.decision-actions { display: flex; flex-wrap: wrap; gap: var(--w-space-1); }
</style>
