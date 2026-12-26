<template>
  <section
    class="task-decision-card"
    :class="{ embedded, 'is-inspect-failure': inspectFailure, 'is-expanded': expanded }"
    :data-task-id="task.id"
    tabindex="-1"
    aria-label="任务决策"
  >
    <button
      v-if="inspectFailure"
      type="button"
      class="decision-compact"
      :aria-expanded="expanded"
      :aria-controls="detailsId"
      @click="expanded = !expanded"
    >
      <TaskStatusBadge :task="task" />
      <span class="decision-compact-copy" :title="compactDescription">{{ compactDescription }}</span>
      <span class="decision-compact-toggle">{{ expanded ? '收起' : '查看详情' }}</span>
    </button>
    <div v-show="!inspectFailure || expanded" :id="detailsId" class="decision-details">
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
            :loading="submitting === task.id && (action === 'recheck' || action === 'retry_sync' || action === 'continue' || action === 'bind_workspace')"
            @click="runAction(task, action)"
          >{{ actionLabel(action) }}</n-button>
        </div>
      </div>
      <p v-if="description" class="decision-copy">{{ description }}</p>

      <template v-if="task.recovery.kind === 'review_operations'">
        <article
          v-for="operation in blockingOperations"
          :key="operation.id"
          class="operation-review"
        >
          <strong>{{ toolDisplayName(operation.tool) }}</strong>
          <p v-if="operation.tool === 'file_write' && operation.scope" class="operation-scope">{{ operation.scope }}</p>
          <p v-if="operation.conflictVersion" class="operation-evidence">
            {{ conflictLabel(operation.conflictVersion) }}
          </p>
          <p v-else-if="operation.status === 'verified_not_applied'" class="operation-evidence">已确认未生效，可授权智能体重试或标记无需重做。</p>
          <p v-else class="operation-evidence">{{ operation.resultSummary || '该操作的结果无法自动确认，请核对目标环境的实际结果。' }}</p>
          <div class="decision-actions">
            <n-button v-for="decision in operation.decisions" :key="decision" size="tiny" secondary
              :disabled="!!acting || !!submitting" @click="resolve(task, operation.id, decision)"
            >{{ decision === 'retry_authorized' && operation.conflictVersion ? '允许智能体重试一次' : decisionLabels[decision] }}</n-button>
          </div>
        </article>
        <div v-if="task.recovery.allowedActions.includes('view_run') || task.recovery.allowedActions.includes('end')" class="decision-actions">
          <n-button v-if="task.recovery.allowedActions.includes('view_run')" size="tiny" secondary :disabled="!!acting || !!submitting" @click="runAction(task, 'view_run')">查看执行</n-button>
          <n-button v-if="task.recovery.allowedActions.includes('end')" size="tiny" secondary :disabled="!!acting || !!submitting" @click="endTask">结束任务</n-button>
        </div>
      </template>
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed, ref, useId, watch } from 'vue'
import { useMessage } from 'naive-ui'
import type { ConversationTaskDTO, MessageDTO } from '@/api'
import { useConversationStore } from '@/stores/conversation'
import { useConversationTasksStore, type OperationResolution } from '@/stores/conversationTasks'
import { isTaskCircuitPause, operationReviewActions, runPauseReason, cleanUserFacingError, taskCompactDescription, taskContinueLabel, taskDecisionActions, taskDescription, type TaskAction } from '@/composables/taskPresentation'
import { toolDisplayName } from '@/composables/toolPresentation'
import TaskStatusBadge from './TaskStatusBadge.vue'

const props = defineProps<{ task: ConversationTaskDTO; source?: MessageDTO; submitting?: string }>()
const emit = defineEmits<{ (e: 'task-action', action: TaskAction, task: ConversationTaskDTO): void }>()
const store = useConversationTasksStore()
const conversation = useConversationStore()
const message = useMessage()
const acting = ref('')
const detailsId = useId()
const expanded = ref(false)
const inspectFailure = computed(() => isTaskCircuitPause(props.task))
const compactDescription = computed(() => taskCompactDescription(props.task))
const actions = computed(() => taskDecisionActions(props.task))
const embedded = computed(() => !inspectFailure.value && props.source?.status === 'error' && !runPauseReason(props.source.failureCode))
const description = computed(() => taskDescription(props.task))
watch([() => props.task.id, () => props.task.lastRunId], () => { expanded.value = false })
const decisionLabels = {
  verified_applied: '确认已生效', verified_not_applied: '确认未生效', accepted_failure: '接受本次失败', retry_authorized: '允许重试',
  no_retry_required: '无需重做',
} satisfies Partial<Record<OperationResolution, string>>
const blockingOperations = computed(() => (props.task.operations ?? []).map(operation => ({
  ...operation,
  decisions: operationReviewActions(operation).filter((action): action is keyof typeof decisionLabels =>
    Object.hasOwn(decisionLabels, action)),
})).filter(operation => operation.decisions.length))

function conflictLabel(version: string) {
  if (version === 'missing') return '冲突时文件不存在，重试前将再次检查。'
  if (version === 'unverified') return '无法核验冲突时的版本，请先检查目标文件。'
  return '文件当前版本已变化，写入未执行；重试前会再次核对文件版本。'
}

async function endTask() {
  if (acting.value || !ensureCurrent(props.task)) return
  if (typeof window !== 'undefined' && !window.confirm('结束任务后保留已有执行记录，是否继续？')) return
  acting.value = props.task.id
  try {
    await store.end(props.task)
  } catch (cause: unknown) {
    message.error(cleanUserFacingError(cause, '暂时无法结束任务，请稍后重试。'))
  } finally {
    acting.value = ''
  }
}

function actionLabel(action: TaskAction): string {
  if (action === 'continue') return taskContinueLabel(props.task)
  if (action === 'supplement') return '补充信息'
  if (action === 'view_run') return '查看执行'
  if (action === 'recheck') return '重新核对工作区'
  if (action === 'retry_sync') return '重试保存结果'
  if (action === 'bind_workspace') return '选择工作目录'
  if (action === 'open_settings') return props.task.recovery.reasonCode === 'capability_unavailable' ? '检查工具配置' : '检查模型配置'
  if (action === 'end') return '结束任务'
  return '查看任务'
}

function ensureCurrent(task: ConversationTaskDTO): boolean {
  if (store.currentRevision(task)) return true
  message.error('任务状态刚刚更新，请再次点击操作。')
  void store.refresh(task.conversationId)
  return false
}

function actionDisabled(action: TaskAction): boolean {
  return !!acting.value || !!props.submitting || ((action === 'continue' || action === 'bind_workspace') && conversation.busy)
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
    message.error(cleanUserFacingError(cause, '本次处理未能提交，任务状态可能已变化，请再次点击操作。'))
  } finally {
    acting.value = ''
  }
}

function resolutionEvidence(resolution: OperationResolution): string {
  if (resolution === 'verified_applied') return '用户确认操作已生效'
  if (resolution === 'verified_not_applied') return '用户确认操作未生效'
  if (resolution === 'accepted_failure') return '用户接受本次写入失败'
  if (resolution === 'no_retry_required') return '用户确认无需重做'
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
  padding: 0;
  border: 0;
  border-radius: 0;
  background: transparent;
}
.task-decision-card.is-inspect-failure {
  gap: 0;
  padding: 0;
  overflow: hidden;
  border-color: var(--w-color-border);
  background: var(--w-color-surface);
}
.decision-details {
  display: grid;
  gap: var(--w-space-2);
}
.task-decision-card.is-inspect-failure .decision-details {
  padding: var(--w-space-2) var(--w-space-3) var(--w-space-3);
  border-top: 1px solid var(--w-color-border);
}
.decision-compact {
  display: flex;
  align-items: center;
  gap: var(--w-space-2);
  width: 100%;
  min-width: 0;
  padding: var(--w-space-2) var(--w-space-3);
  border: 0;
  border-radius: inherit;
  background: transparent;
  color: inherit;
  font: inherit;
  text-align: left;
  cursor: pointer;
}
.decision-compact:hover { background: var(--w-color-surface-2); }
.decision-compact:focus-visible { outline: 1px solid var(--w-color-primary); outline-offset: -1px; }
.decision-compact-copy {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  color: var(--w-color-text-2);
  font-size: var(--w-font-size-sm);
  text-overflow: ellipsis;
  white-space: nowrap;
}
.decision-compact-toggle {
  flex-shrink: 0;
  color: var(--w-color-link);
  font-size: var(--w-font-size-xs);
}
.decision-heading { display: flex; align-items: center; flex-wrap: wrap; gap: var(--w-space-2); min-width: 0; }
.decision-title { flex: 1 1 140px; min-width: 0; overflow: hidden; white-space: nowrap; text-overflow: ellipsis; }
.decision-progress { font-size: var(--w-font-size-xs); color: var(--w-color-text-2); font-variant-numeric: tabular-nums; }
.decision-heading .decision-actions { margin-inline-start: auto; }
.decision-copy, .operation-scope, .operation-evidence { margin: 0; color: var(--w-color-text-2); font-size: var(--w-font-size-sm); overflow-wrap: anywhere; }
.operation-review { display: grid; gap: var(--w-space-1); padding: var(--w-space-2); border: 1px solid var(--w-color-border); border-radius: var(--w-radius-sm); }
.decision-actions { display: flex; flex-wrap: wrap; gap: var(--w-space-1); }
</style>
