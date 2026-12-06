<template>
  <section class="plan-card" :data-plan-id="plan.id" tabindex="-1" aria-label="实施计划">
    <header class="plan-head">
      <div class="plan-title">
        <Icon name="file-text" class="plan-icon" />
        <strong>实施计划</strong>
        <span v-if="displayVersion" class="plan-version">v{{ displayVersion.version }}</span>
      </div>
      <div class="plan-head-actions">
        <n-select
          v-if="plan.versions.length > 1"
          v-model:value="selectedVersion"
          :options="plan.versions.map((entry) => ({ label: `v${entry.version}`, value: entry.version }))"
          size="tiny"
          class="version-select"
          aria-label="查看计划版本"
        />
        <n-tag size="small" :bordered="false" :type="statusType">{{ statusLabel }}</n-tag>
      </div>
    </header>

    <p v-if="statusMessage" class="plan-status" :class="`is-${statusType}`">{{ statusMessage }}</p>

    <template v-if="displayVersion">
      <div class="plan-meta">
        <span class="plan-workspace" :title="displayVersion.workspacePath">{{ displayVersion.workspacePath }}</span>
        <span v-if="config.modelRef" class="plan-config">
          {{ config.modelRef }} · {{ config.presetId }} · {{ approvalModeLabel(config.permissionMode) }}
        </span>
      </div>

      <section v-if="structured.goal" class="plan-section">
        <h3>目标</h3>
        <p>{{ structured.goal }}</p>
      </section>

      <section v-if="structured.writePaths?.length" class="plan-section">
        <h3>拟改范围</h3>
        <ul class="path-list">
          <li v-for="path in structured.writePaths" :key="path"><code>{{ path }}</code></li>
        </ul>
      </section>

      <section v-if="structured.renames?.length" class="plan-section">
        <h3>重命名</h3>
        <ul class="path-list">
          <li v-for="rename in structured.renames" :key="`${rename.from}-${rename.to}`">
            <code>{{ rename.from }}</code><span aria-hidden="true"> → </span><code>{{ rename.to }}</code>
          </li>
        </ul>
      </section>

      <section v-if="structured.steps?.length" class="plan-section">
        <h3>实施步骤</h3>
        <ol class="step-list">
          <li v-for="(step, index) in structured.steps" :key="index">
            <strong>{{ step.title }}</strong>
            <p v-if="step.description">{{ step.description }}</p>
          </li>
        </ol>
      </section>

      <section v-if="structured.validations?.length" class="plan-section">
        <h3>验证方式</h3>
        <ul class="validation-list">
          <li v-for="item in structured.validations" :key="item.id">
            <span class="validation-name">{{ item.name }}</span>
            <span class="validation-action">{{ item.action }}</span>
            <span class="validation-expected">预期：{{ item.expected }}</span>
          </li>
        </ul>
      </section>
    </template>

    <footer v-if="showActions" class="plan-actions">
      <n-button v-if="canRefine" size="tiny" :disabled="busy" @click="refine">
        {{ refineLabel }}
      </n-button>
      <n-button v-if="canConfirm" size="tiny" type="primary" :disabled="busy" @click="confirm">确认并实施</n-button>
      <n-button v-if="implementationRun" size="tiny" :disabled="busy" @click="$emit('view-run', implementationRun.id)">查看执行详情</n-button>
      <n-button v-if="implementationRun && canCancelImplementation" size="tiny" type="error" quaternary :disabled="busy" @click="cancel">取消实施</n-button>
      <n-button v-else-if="canCancel" size="tiny" quaternary :disabled="busy" @click="cancel">取消计划</n-button>
    </footer>
  </section>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import type { PlanDTO } from '@/api'
import { approvalModeLabel } from '@/composables/approvalLabels'
import Icon from './Icon.vue'

const props = defineProps<{ plan: PlanDTO; busy?: boolean }>()
const emit = defineEmits<{
  (e: 'refine', target: { planId: string; version: number }): void
  (e: 'confirm', planId: string, version: number): void
  (e: 'cancel', planId: string, version: number): void
  (e: 'cancel-run', runId: string): void
  (e: 'view-run', runId: string): void
}>()

const selectedVersion = ref(props.plan.currentVersion)
watch([() => props.plan.id, () => props.plan.currentVersion], ([id, version], [previousId, previousVersion]) => {
  if (id !== previousId || selectedVersion.value === previousVersion) {
    selectedVersion.value = version
  }
})

const displayVersion = computed(() => props.plan.versions.find((entry) => entry.version === selectedVersion.value) ?? null)
const viewingCurrent = computed(() => selectedVersion.value === props.plan.currentVersion)
const structured = computed(() => parseRaw(displayVersion.value?.structured))
const config = computed(() => parseRaw(displayVersion.value?.config))
const implementationRun = computed(() =>
  props.plan.runs.find((run) => run.source === 'plan_implementation' && run.planVersion === selectedVersion.value) ?? null,
)
const generationRun = computed(() =>
  props.plan.runs.find((run) => run.id === props.plan.generationRunId) ?? null,
)

const statusType = computed(() => {
  if (!viewingCurrent.value) return 'default'
  switch (props.plan.status) {
    case 'awaiting': return 'warning'
    case 'confirmed': return 'info'
    case 'done': return 'success'
    case 'needs_update':
    case 'interrupted': return 'error'
    case 'cancelled': return 'default'
    default: return 'info'
  }
})
const statusLabel = computed(() => {
  if (!viewingCurrent.value) return '历史版本'
  switch (props.plan.status) {
    case 'draft': return '生成中'
    case 'refining': return '细化中'
    case 'awaiting': return '待确认'
    case 'confirmed': return implementationRun.value?.status === 'pending' ? '待启动' : '实施中'
    case 'needs_update': return '需要更新'
    case 'interrupted': return '已中断'
    case 'done': return '已完成'
    case 'cancelled': return '已取消'
    default: return props.plan.status
  }
})
const statusMessage = computed(() => {
  if (!viewingCurrent.value) return `当前版本为 v${props.plan.currentVersion}，可从版本菜单切回。`
  const run = implementationRun.value
  switch (props.plan.status) {
    case 'draft':
    case 'refining':
      return generationRun.value?.status === 'failed' ? '计划生成失败，请补充信息后重试。' : '正在只读分析工作区并生成计划，请稍候。'
    case 'confirmed':
      if (run?.status === 'failed') return `实施未启动：${run.failureReason || '启动复核失败'}`
      if (run?.status === 'interrupted') return '实施已中断，已有结果保留。'
      if (run?.status === 'cancelled') return '实施已取消。'
      if (run?.status === 'done') return '实施流程已完成，可在右侧工作区查看变更与结果。'
      return run?.status === 'pending' ? '版本已确认，等待工作者认领。' : '正在按已确认的计划实施。'
    case 'needs_update':
      if (run?.failurePhase === 'implementation_not_started') {
        return `实施未启动：${run.failureReason || '启动复核失败'}`
      }
      return run?.failureReason || '工作区基线或实施配置已变化，请更新计划后重新确认。'
    case 'interrupted':
      return generationRun.value?.status === 'interrupted' ? '计划生成被中断，请基于当前工作区重新规划。' : '实施被中断，请基于当前工作区重新规划。'
    case 'done':
      return '计划已实施完成。'
    case 'cancelled':
      return '计划已取消，原会话已恢复普通发送。'
    default:
      return ''
  }
})
const canConfirm = computed(() => viewingCurrent.value && displayVersion.value !== null && props.plan.status === 'awaiting')
const canRefine = computed(() =>
  viewingCurrent.value &&
  (displayVersion.value !== null || selectedVersion.value === 0) &&
  ['awaiting', 'needs_update', 'interrupted'].includes(props.plan.status),
)
const canCancel = computed(() => viewingCurrent.value && !['done', 'cancelled'].includes(props.plan.status))
const canCancelImplementation = computed(() =>
  viewingCurrent.value && props.plan.status === 'confirmed' && ['pending', 'running'].includes(implementationRun.value?.status ?? ''),
)
const showActions = computed(() => canConfirm.value || canRefine.value || canCancel.value || implementationRun.value !== null)
const refineLabel = computed(() => {
  if (props.plan.status === 'needs_update') return '更新计划'
  if (props.plan.status === 'interrupted') return '重新规划并继续'
  return '继续细化'
})

function confirm(): void {
  const version = displayVersion.value
  if (props.busy || !canConfirm.value || !version) return
  emit('confirm', props.plan.id, version.version)
}

function refine(): void {
  if (props.busy || !canRefine.value) return
  emit('refine', { planId: props.plan.id, version: selectedVersion.value })
}

function cancel(): void {
  if (props.busy || !canCancel.value) return
  const run = implementationRun.value
  if (run && canCancelImplementation.value) {
    emit('cancel-run', run.id)
  } else {
    emit('cancel', props.plan.id, selectedVersion.value)
  }
}

function parseRaw(value: any): any {
  if (!value) return {}
  if (typeof value === 'string') {
    try { return JSON.parse(value) } catch { return {} }
  }
  return value
}
</script>

<style scoped>
.plan-card {
  margin: var(--w-space-4) 0;
  padding: var(--w-space-4);
  background: var(--w-color-surface);
  border: 1px solid var(--w-color-border);
  border-radius: var(--w-radius-md);
}
.plan-head { display: flex; align-items: center; justify-content: space-between; gap: var(--w-space-3); }
.plan-title { display: flex; align-items: center; gap: var(--w-space-2); min-width: 0; }
.plan-title strong { font-size: var(--w-font-size-lg); }
.plan-icon { color: var(--w-color-primary); font-size: 16px; }
.plan-version { color: var(--w-color-text-3); font-family: var(--w-font-mono); font-size: var(--w-font-size-sm); }
.plan-head-actions { display: flex; align-items: center; gap: var(--w-space-2); flex-shrink: 0; }
.version-select { width: 72px; }
.plan-status { margin: var(--w-space-3) 0 0; color: var(--w-color-text-2); font-size: var(--w-font-size-sm); }
.plan-status.is-error { color: var(--w-color-danger); }
.plan-status.is-warning { color: var(--w-color-warning); }
.plan-status.is-success { color: var(--w-color-success); }
.plan-meta { display: flex; flex-wrap: wrap; gap: var(--w-space-1) var(--w-space-3); margin-top: var(--w-space-2); color: var(--w-color-text-3); font-size: var(--w-font-size-sm); }
.plan-workspace { max-width: 100%; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-family: var(--w-font-mono); }
.plan-config { font-family: var(--w-font-mono); }
.plan-section { margin-top: var(--w-space-4); }
.plan-section h3 { margin: 0 0 var(--w-space-1); font-size: var(--w-font-size); font-weight: 600; color: var(--w-color-text); }
.plan-section p { margin: 0; color: var(--w-color-text-2); line-height: var(--w-line-height); }
.path-list, .step-list, .validation-list { margin: 0; padding-left: var(--w-space-5); color: var(--w-color-text-2); }
.path-list li, .step-list li, .validation-list li { margin: var(--w-space-1) 0; }
.path-list code { font-family: var(--w-font-mono); font-size: var(--w-font-size-sm); }
.step-list strong { color: var(--w-color-text); }
.step-list p { margin-top: 2px; }
.validation-list { list-style: none; padding-left: 0; }
.validation-list li { display: flex; flex-wrap: wrap; gap: var(--w-space-1) var(--w-space-3); padding: var(--w-space-1) 0; border-bottom: 1px solid var(--w-color-border); }
.validation-list li:last-child { border-bottom: none; }
.validation-name { font-weight: 600; color: var(--w-color-text); }
.validation-action, .validation-expected { color: var(--w-color-text-2); font-size: var(--w-font-size-sm); }
.plan-actions { display: flex; justify-content: flex-end; gap: var(--w-space-2); margin-top: var(--w-space-4); padding-top: var(--w-space-3); border-top: 1px solid var(--w-color-border); }
</style>
