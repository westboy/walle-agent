<template>
  <section class="run-result-panel" aria-label="执行详情">
    <header class="run-header">
      <div>
        <strong>执行详情</strong>
      </div>
      <n-tag size="small" :bordered="false" :type="statusType">{{ statusLabel }}</n-tag>
    </header>

    <p v-if="error" class="run-error" role="alert">{{ error }}</p>
    <p v-if="loading" class="run-state">正在读取 Run 结果…</p>
    <template v-else-if="detail">
      <p v-if="bannerText" :class="isFailureBanner ? 'run-failure' : 'run-stop-note'">{{ bannerText }}</p>
      <div class="run-meta">
        <span>来源：{{ runSourceLabel(detail.source) }}</span>
        <span v-if="modelLabel" :title="detail.modelRef">模型：{{ modelLabel }}</span>
        <span v-if="detail.createdAt">开始：{{ outputTimeLabel(detail.createdAt) }}</span>
        <span v-if="detail.planId" :title="detail.planId">计划 v{{ detail.planVersion }}</span>
        <span v-if="detail.finishedAt">结束：{{ outputTimeLabel(detail.finishedAt) }}</span>
        <button v-if="detail.continuationOfRunId" type="button" class="run-link" @click="workspaceStore.openRun(detail.continuationOfRunId)">上次执行</button>
        <button v-if="laterRunId" type="button" class="run-link" @click="workspaceStore.openRun(laterRunId)">最近执行</button>
      </div>

      <section v-if="workItems.length || workItemsError" class="run-section">
        <h3>本次工作项</h3>
        <p v-if="detail.taskId" class="run-task-source" :title="detail.taskId">{{ linkedTask?.title ? `来源任务 ${linkedTask.title}` : '来源任务：未找到任务摘要' }}</p>
        <p v-if="workItemsError" class="run-error" role="alert">
          {{ workItemsError }}
          <n-button quaternary size="tiny" @click="load(true)">重试</n-button>
        </p>
        <WorkItemsList v-else :items="workItems" />
      </section>

      <section v-if="detail.fullAccess" class="run-section">
        <h3>完全访问权限</h3>
        <dl class="access-evidence">
          <div><dt>状态</dt><dd>{{ accessStateLabel(detail.fullAccess.state, detail.fullAccess.reason) }}<template v-if="detail.fullAccess.reason"> · {{ accessReasonLabel(detail.fullAccess.reason) }}</template></dd></div>
          <div><dt>结果</dt><dd>{{ accessOutcomeLabel(detail.fullAccess.outcome) }}</dd></div>
          <div><dt>授权时间</dt><dd>{{ accessTime(detail.fullAccess.confirmedAt) }}</dd></div>
          <template v-if="detail.fullAccess.expiresAt">
            <div><dt>到期时间</dt><dd>{{ accessTime(detail.fullAccess.expiresAt) }}</dd></div>
          </template>
          <div v-else><dt>授权范围</dt><dd>会话授权</dd></div>
          <div v-if="detail.fullAccess.revokedAt"><dt>收回时间</dt><dd>{{ accessTime(detail.fullAccess.revokedAt) }}</dd></div>
          <div v-if="detail.fullAccess.finishedAt"><dt>结束时间</dt><dd>{{ accessTime(detail.fullAccess.finishedAt) }}</dd></div>
          <div><dt>模型端点</dt><dd>{{ detail.fullAccess.modelRef }} · {{ detail.fullAccess.endpoint }}</dd></div>
          <div><dt>获准工具</dt><dd>{{ detail.fullAccess.tools.map(toolDisplayName).join('、') }}</dd></div>
        </dl>
      </section>

      <section v-if="detail.validations.length" class="run-section">
        <h3>执行验证</h3>
        <ul class="validation-list">
          <li v-for="(item, index) in detail.validations" :key="item.id">
            <div class="validation-head">
              <strong :title="item.itemId || undefined">验证项 {{ index + 1 }}</strong>
              <n-tag size="tiny" :bordered="false" :type="validationType(item.status)">{{ validationLabel(item.status) }}</n-tag>
            </div>
            <p class="validation-action">{{ item.action }}</p>
            <p v-if="item.summary" class="validation-summary">{{ item.summary }}</p>
            <p v-if="item.exitCode != null" class="validation-exit">退出码：{{ item.exitCode }}</p>
          </li>
        </ul>
      </section>

      <section v-if="detail.files.length" class="run-section">
        <h3>相关文件</h3>
        <ul class="file-list">
          <li v-for="file in detail.files" :key="`${file.workspacePath}:${file.relativePath}:${file.source}`">
            <div v-if="file.outsideWorkspace" class="outside-file">
              <Icon name="file-text" />
              <span>{{ file.relativePath }}</span>
              <small>项目外</small>
            </div>
            <button v-else type="button" @click="openFile(file.relativePath)">
              <Icon name="file-text" />
              <span>{{ file.relativePath }}</span>
              <small>当前文件</small>
            </button>
          </li>
        </ul>
      </section>

      <section v-if="detail.artifacts.length" class="run-section">
        <h3>产物版本</h3>
        <ul class="artifact-list">
          <li v-for="artifact in detail.artifacts" :key="`${artifact.artifactId}:${artifact.version}`">
            <button type="button" @click="openArtifact(artifact.artifactId, artifact.version, artifact.title, artifact.type)">
              <Icon name="layers" />
              <span>{{ artifact.title }}</span>
              <small>v{{ artifact.version }}</small>
            </button>
          </li>
        </ul>
      </section>

      <section class="run-section diagnostics">
        <button type="button" class="diagnostics-toggle" :aria-expanded="showTrajectory" @click="showTrajectory = !showTrajectory">
          <Icon name="activity" />
          诊断轨迹
          <Icon :name="showTrajectory ? 'chevron-down' : 'chevron-down'" />
        </button>
        <TrajectoryDrawer v-if="showTrajectory" :conversation-id="conversationId" :run-id="runId" />
      </section>
    </template>
  </section>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { RunResultService, type RunDetailDTO, type RunWorkItemDTO } from '@/api'
import { fullAccessStopReason } from '@/composables/approvalLabels'
import { outputTimeLabel } from '@/composables/messageOutputs'
import { runModelLabel, runSourceLabel } from '@/composables/runPresentation'
import { toolDisplayName } from '@/composables/toolPresentation'
import { useConfigStore } from '@/stores/config'
import {
  runPauseReason,
  taskFailureDescription,
  taskStopReasonLabel,
} from '@/composables/taskPresentation'
import { useConversationTasksStore } from '@/stores/conversationTasks'
import { useFullAccessStore } from '@/stores/fullAccess'
import { useWorkspaceStore } from '@/stores/workspace'
import Icon from './Icon.vue'
import TrajectoryDrawer from './TrajectoryDrawer.vue'
import WorkItemsList from './WorkItemsList.vue'

const props = defineProps<{ conversationId: string | null; runId: string }>()
const workspaceStore = useWorkspaceStore()
const fullAccessStore = useFullAccessStore()
const taskStore = useConversationTasksStore()
const configStore = useConfigStore()
const detail = ref<RunDetailDTO | null>(null)
const workItems = ref<RunWorkItemDTO[]>([])
const workItemsError = ref('')
const loading = ref(false)
const error = ref('')
const showTrajectory = ref(false)
let requestId = 0
const stopReason = computed(() => {
  const current = detail.value
  if (!current) return ''
  if (current.fullAccess?.reason === 'scope_changed') return '授权范围变化，本轮已由系统停止。'
  return fullAccessStopReason(current.stopReason) ||
    taskFailureDescription(current.failureCode ?? '') ||
    (current.stopReason ? taskStopReasonLabel(current.stopReason) : '')
})
const isFailureBanner = computed(() =>
  !!detail.value && detail.value.status === 'failed' && !runPauseReason(detail.value.failureCode),
)
const bannerText = computed(() => {
  const current = detail.value
  if (!current) return ''
  const reason = stopReason.value
  if (reason && (isFailureBanner.value || /[\u3400-\u9fff]/.test(reason))) return reason
  if (current.status === 'failed') return current.failureReason || '执行失败'
  return ''
})
const linkedTask = computed(() =>
  taskStore.lists[props.conversationId ?? '']?.find((task) => task.id === detail.value?.taskId),
)
const laterRunId = computed(() => {
  const id = linkedTask.value?.activeRunId || linkedTask.value?.lastRunId
  return id && id !== props.runId && id !== detail.value?.continuationOfRunId ? id : ''
})

const modelLabel = computed(() => runModelLabel(detail.value, configStore.providers))

const statusLabel = computed(() => {
  if (runPauseReason(detail.value?.failureCode)) return '已停止'
  switch (detail.value?.status) {
    case 'done': return '已完成'
    case 'failed': return detail.value.failurePhase === 'implementation_not_started' ? '实施未启动' : '失败'
    case 'cancelled': return '已取消'
    case 'interrupted': return '已中断'
    case 'running': return detail.value.source === 'plan_implementation' ? '实施中' : '运行中'
    case 'pending': return '待启动'
    default: return '未知'
  }
})
const statusType = computed(() => {
  if (runPauseReason(detail.value?.failureCode)) return 'default'
  switch (detail.value?.status) {
    case 'done': return 'success'
    case 'failed':
    case 'interrupted': return 'error'
    case 'running':
    case 'pending': return 'info'
    default: return 'default'
  }
})

watch([() => props.conversationId, () => props.runId], () => {
  showTrajectory.value = false
  void load()
}, { immediate: true })
watch(() => fullAccessStore.lastChanged, (change) => {
  if (change?.conversationId === props.conversationId && change?.runId === props.runId) {
    void load(!!detail.value)
  }
})
watch(() => taskStore.lastChanged, (change) => {
  if (change?.conversationId === props.conversationId && change?.runId === props.runId) {
    void load(!!detail.value)
  }
})

async function load(keepDetails = false): Promise<void> {
  const conversationId = props.conversationId
  const runId = props.runId
  const request = ++requestId
  if (!keepDetails) {
    detail.value = null
    workItems.value = []
    workItemsError.value = ''
  }
  loading.value = !keepDetails && !!conversationId && !!runId
  error.value = ''
  if (!conversationId || !runId) return
  try {
    const [result, items] = await Promise.allSettled([
      RunResultService.GetRunDetail(conversationId, runId),
      RunResultService.GetRunWorkItems(conversationId, runId),
    ])
    if (request !== requestId || conversationId !== props.conversationId || runId !== props.runId) return
    if (result.status === 'rejected') throw result.reason
    detail.value = result.value
    if (items.status === 'fulfilled') {
      workItems.value = items.value ?? []
      workItemsError.value = ''
    } else {
      const cause: unknown = items.reason
      workItemsError.value = cause instanceof Error ? cause.message : '未能读取本次工作项。'
    }
  } catch (cause: unknown) {
    if (request === requestId && conversationId === props.conversationId && runId === props.runId) {
      error.value = cause instanceof Error ? cause.message : String(cause)
    }
  } finally {
    if (request === requestId) loading.value = false
  }
}

function openFile(path: string): void { workspaceStore.openPrimaryFile(path) }
function openArtifact(artifactId: string, version: number, title: string, type: string): void {
  workspaceStore.openArtifact(artifactId, version, title, type)
}
function accessStateLabel(state: string, reason = ''): string {
  if (state === 'revoked' && reason === 'scope_changed') return '已失效'
  switch (state) {
    case 'active': return '授权有效'
    case 'revoked': return '已收回'
    case 'expired': return '已到期'
    case 'ended': return '已结束'
    default: return '状态未知'
  }
}
function accessOutcomeLabel(outcome: string): string {
  switch (outcome) {
    case 'pending': return '等待运行结束'
    case 'checked': return '运行结果已记录'
    case 'needs_review': return '待确认'
    default: return '结果未知'
  }
}
function accessReasonLabel(reason: string): string {
  switch (reason) {
    case 'user_revoked': return '用户撤回'
    case 'deadline': return '授权到期'
    case 'scope_changed': return '授权范围变化，系统自动停止'
    case 'project_closed': return '项目已关闭'
    case 'shutdown': return '应用退出'
    case 'cancelled': return '运行取消'
    case 'run_finished': return '运行结束'
    case 'interrupted': return '运行中断'
    default: return '未知原因'
  }
}
function accessTime(value: string): string {
  return outputTimeLabel(value)
}
function validationType(status: string): string {
  if (status === 'passed') return 'success'
  if (status === 'failed') return 'error'
  if (status === 'not_run') return 'default'
  return 'warning'
}
function validationLabel(status: string): string {
  if (status === 'passed') return '通过'
  if (status === 'failed') return '失败'
  if (status === 'not_run') return '未执行'
  if (status === 'cancelled') return '已取消'
  if (status === 'unknown') return '结果未知'
  return '未知状态'
}
</script>

<style scoped>
.run-result-panel { display: flex; flex-direction: column; height: 100%; min-height: 0; overflow: auto; padding: var(--w-space-4); scrollbar-width: thin; scrollbar-color: var(--w-scrollbar-thumb) transparent; }
.run-header { display: flex; align-items: center; justify-content: space-between; gap: var(--w-space-2); min-height: 32px; padding-bottom: var(--w-space-2); border-bottom: 1px solid var(--w-color-border); }
.run-header > div { display: flex; flex-direction: column; min-width: 0; }
.run-id { color: var(--w-color-text-3); font-family: var(--w-font-mono); font-size: var(--w-font-size-sm); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.run-error, .run-failure { margin: var(--w-space-2) 0; padding: var(--w-space-2); border-radius: var(--w-radius-sm); background: var(--w-color-surface-2); color: var(--w-color-danger-text); font-size: var(--w-font-size-sm); }
.run-stop-note { margin: var(--w-space-2) 0; padding: var(--w-space-2); border-radius: var(--w-radius-sm); background: var(--w-color-surface-2); color: var(--w-color-text-2); font-size: var(--w-font-size-sm); }
.run-state, .run-empty { color: var(--w-color-text-3); font-size: var(--w-font-size-sm); }
.run-meta { display: flex; flex-wrap: wrap; gap: var(--w-space-1) var(--w-space-3); margin-top: var(--w-space-2); color: var(--w-color-text-3); font-size: var(--w-font-size-sm); }
.run-link { padding: 0; border: 0; background: transparent; color: var(--w-color-link); font: inherit; cursor: pointer; }
.run-link:hover { text-decoration: underline; }
.run-section { margin-top: var(--w-space-4); }
.run-section h3 { margin: 0 0 var(--w-space-2); font-size: var(--w-font-size); font-weight: 600; }
.run-task-source { color: var(--w-color-text-2); font-size: var(--w-font-size-sm); overflow-wrap: anywhere; }
.access-evidence { display: grid; gap: var(--w-space-1); font-size: var(--w-font-size-sm); }
.access-evidence > div { display: grid; grid-template-columns: 64px minmax(0, 1fr); gap: var(--w-space-2); }
.access-evidence dt { color: var(--w-color-text-3); }
.access-evidence dd { margin: 0; overflow-wrap: anywhere; }
.validation-list, .file-list, .artifact-list { list-style: none; margin: 0; padding: 0; }
.validation-list li { padding: var(--w-space-2); border-bottom: 1px solid var(--w-color-border); }
.validation-head { display: flex; align-items: center; justify-content: space-between; gap: var(--w-space-2); }
.validation-action, .validation-summary, .validation-exit { margin: var(--w-space-1) 0 0; color: var(--w-color-text-2); font-size: var(--w-font-size-sm); }
.file-list button, .artifact-list button, .outside-file { display: flex; align-items: center; gap: var(--w-space-2); width: 100%; padding: var(--w-space-2); border: 0; border-radius: var(--w-radius-sm); background: transparent; color: var(--w-color-text-2); font: inherit; text-align: left; }
.file-list button, .artifact-list button { cursor: pointer; }
.file-list button:hover, .artifact-list button:hover { background: var(--w-color-surface-2); color: var(--w-color-link); }
.file-list span, .artifact-list span { flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.file-list small, .artifact-list small { color: var(--w-color-text-3); font-size: var(--w-font-size-sm); }
.outside-file span { overflow-wrap: anywhere; white-space: normal; }
.outside-file small { flex-shrink: 0; }
.diagnostics { padding-top: var(--w-space-3); border-top: 1px solid var(--w-color-border); }
.diagnostics-toggle { display: flex; align-items: center; gap: var(--w-space-2); width: 100%; padding: var(--w-space-2); border: 0; border-radius: var(--w-radius-sm); background: transparent; color: var(--w-color-text-2); font: inherit; cursor: pointer; }
.diagnostics-toggle:hover { background: var(--w-color-surface-2); }
</style>
