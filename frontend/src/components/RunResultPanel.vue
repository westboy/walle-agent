<template>
  <section class="run-result-panel" aria-label="执行详情">
    <header class="run-header">
      <div>
        <strong>执行详情</strong>
        <span class="run-id">{{ runId }}</span>
      </div>
      <n-tag size="small" :bordered="false" :type="statusType">{{ statusLabel }}</n-tag>
    </header>

    <p v-if="error" class="run-error" role="alert">{{ error }}</p>
    <p v-if="loading" class="run-state">正在读取 Run 结果…</p>
    <template v-else-if="detail">
      <p v-if="detail.failureReason" class="run-failure">{{ detail.failureReason }}</p>
      <div class="run-meta">
        <span>来源：{{ detail.source }}</span>
        <span v-if="detail.planId">计划：{{ detail.planId }} · v{{ detail.planVersion }}</span>
        <span v-if="detail.finishedAt">结束：{{ detail.finishedAt }}</span>
      </div>

      <section class="run-section">
        <h3>执行验证</h3>
        <p v-if="!detail.validations.length" class="run-empty">该 Run 没有关联的验证项。</p>
        <ul v-else class="validation-list">
          <li v-for="item in detail.validations" :key="item.id">
            <div class="validation-head">
              <strong>{{ item.itemId }}</strong>
              <n-tag size="tiny" :bordered="false" :type="validationType(item.status)">{{ validationLabel(item.status) }}</n-tag>
            </div>
            <p class="validation-action">{{ item.action }}</p>
            <p v-if="item.summary" class="validation-summary">{{ item.summary }}</p>
            <p v-if="item.exitCode != null" class="validation-exit">退出码：{{ item.exitCode }}</p>
          </li>
        </ul>
      </section>

      <section class="run-section">
        <h3>相关文件</h3>
        <p v-if="!detail.files.length" class="run-empty">该 Run 没有登记相关文件。</p>
        <ul v-else class="file-list">
          <li v-for="file in detail.files" :key="`${file.workspacePath}:${file.relativePath}:${file.source}`">
            <button type="button" @click="openFile(file.relativePath)">
              <Icon name="file-text" />
              <span>{{ file.relativePath }}</span>
              <small>当前文件</small>
            </button>
          </li>
        </ul>
      </section>

      <section class="run-section">
        <h3>产物版本</h3>
        <p v-if="!detail.artifacts.length" class="run-empty">该 Run 没有关联的产物版本。</p>
        <ul v-else class="artifact-list">
          <li v-for="artifact in detail.artifacts" :key="`${artifact.artifactId}:${artifact.version}`">
            <button type="button" @click="openArtifact(artifact.artifactId, artifact.version)">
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
import { RunResultService, type RunDetailDTO } from '@/api'
import { useWorkspaceStore } from '@/stores/workspace'
import Icon from './Icon.vue'
import TrajectoryDrawer from './TrajectoryDrawer.vue'

const props = defineProps<{ conversationId: string | null; runId: string }>()
const workspaceStore = useWorkspaceStore()
const detail = ref<RunDetailDTO | null>(null)
const loading = ref(false)
const error = ref('')
const showTrajectory = ref(false)
let requestId = 0

const statusLabel = computed(() => {
  switch (detail.value?.status) {
    case 'done': return '已完成'
    case 'failed': return detail.value.failurePhase === 'implementation_not_started' ? '实施未启动' : '失败'
    case 'cancelled': return '已取消'
    case 'interrupted': return '已中断'
    case 'running': return '实施中'
    case 'pending': return '待启动'
    default: return '未知'
  }
})
const statusType = computed(() => {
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

async function load(): Promise<void> {
  const conversationId = props.conversationId
  const runId = props.runId
  const request = ++requestId
  detail.value = null
  loading.value = !!conversationId && !!runId
  error.value = ''
  if (!conversationId || !runId) return
  try {
    const result = await RunResultService.GetRunDetail(conversationId, runId)
    if (request === requestId && conversationId === props.conversationId && runId === props.runId) detail.value = result
  } catch (cause: unknown) {
    if (request === requestId && conversationId === props.conversationId && runId === props.runId) {
      error.value = cause instanceof Error ? cause.message : String(cause)
    }
  } finally {
    if (request === requestId) loading.value = false
  }
}

function openFile(path: string): void { workspaceStore.openFile(path) }
function openArtifact(artifactId: string, version: number): void { workspaceStore.openArtifact(artifactId, version) }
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
.run-result-panel { display: flex; flex-direction: column; height: 100%; min-height: 0; overflow: auto; padding: var(--w-space-3); }
.run-header { display: flex; align-items: center; justify-content: space-between; gap: var(--w-space-2); padding-bottom: var(--w-space-2); border-bottom: 1px solid var(--w-color-border); }
.run-header > div { display: flex; flex-direction: column; min-width: 0; }
.run-id { color: var(--w-color-text-3); font-family: var(--w-font-mono); font-size: 11px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.run-error, .run-failure { margin: var(--w-space-2) 0; padding: var(--w-space-2); border-radius: var(--w-radius-sm); background: var(--w-color-surface-2); color: var(--w-color-danger); font-size: var(--w-font-size-sm); }
.run-state, .run-empty { color: var(--w-color-text-3); font-size: var(--w-font-size-sm); }
.run-meta { display: flex; flex-wrap: wrap; gap: var(--w-space-1) var(--w-space-3); margin-top: var(--w-space-2); color: var(--w-color-text-3); font-size: var(--w-font-size-sm); }
.run-section { margin-top: var(--w-space-4); }
.run-section h3 { margin: 0 0 var(--w-space-2); font-size: var(--w-font-size); font-weight: 600; }
.validation-list, .file-list, .artifact-list { list-style: none; margin: 0; padding: 0; }
.validation-list li { padding: var(--w-space-2); border-bottom: 1px solid var(--w-color-border); }
.validation-head { display: flex; align-items: center; justify-content: space-between; gap: var(--w-space-2); }
.validation-action, .validation-summary, .validation-exit { margin: var(--w-space-1) 0 0; color: var(--w-color-text-2); font-size: var(--w-font-size-sm); }
.file-list button, .artifact-list button { display: flex; align-items: center; gap: var(--w-space-2); width: 100%; padding: var(--w-space-2); border: 0; border-radius: var(--w-radius-sm); background: transparent; color: var(--w-color-text-2); font: inherit; text-align: left; cursor: pointer; }
.file-list button:hover, .artifact-list button:hover { background: var(--w-color-surface-2); color: var(--w-color-primary); }
.file-list span, .artifact-list span { flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.file-list small, .artifact-list small { color: var(--w-color-text-3); font-size: 11px; }
.diagnostics { padding-top: var(--w-space-3); border-top: 1px solid var(--w-color-border); }
.diagnostics-toggle { display: flex; align-items: center; gap: var(--w-space-2); width: 100%; padding: var(--w-space-2); border: 0; border-radius: var(--w-radius-sm); background: transparent; color: var(--w-color-text-2); font: inherit; cursor: pointer; }
.diagnostics-toggle:hover { background: var(--w-color-surface-2); }
</style>
