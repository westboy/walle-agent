<template>
  <section class="plan-card" :data-plan-id="plan.id" tabindex="-1" :aria-label="planCardLabel">
    <header class="plan-head">
      <div class="plan-title">
        <Icon name="file-text" class="plan-icon" />
        <strong>{{ planCardLabel }}</strong>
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

      <section v-if="structured.questions.length" class="plan-section unresolved">
        <h3>必须回答 · {{ structured.questions.length }} 项</h3>
        <ol><li v-for="(item, i) in structured.questions" :key="i">{{ item }}</li></ol>
        <p v-if="viewingCurrent && canRefine">在输入区补充答案，生成新版本后再确认。</p>
      </section>
      <section v-if="structured.suggestions.length" class="plan-section">
        <h3>可选建议</h3>
        <ul><li v-for="(item, i) in structured.suggestions" :key="i">{{ item }}</li></ul>
      </section>
      <details v-if="previous" :key="displayVersion.version" class="plan-section">
        <summary>与 v{{ previous.version }} 对比 · {{ changes.length }} 处内容调整</summary>
        <ul v-if="changes.length"><li v-for="(item, i) in changes" :key="i">{{ item }}</li></ul>
        <p v-else>计划内容未变化，请核对当前版本的实施配置。</p>
      </details>

      <details v-if="structured.dependencies?.length" class="plan-section">
        <summary>参考文件 · {{ structured.dependencies.length }} 项</summary>
        <ul class="path-list">
          <li v-for="path in structured.dependencies" :key="path"><code>{{ path }}</code></li>
        </ul>
      </details>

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
        <h3>{{ finished ? '验证结果' : '验证方式' }}</h3>
        <n-button v-if="checkError" size="tiny" @click="retry">重新读取验证结果</n-button>
        <ul class="validation-list">
          <li v-for="item in structured.validations" :key="item.id">
            <n-tag v-if="finished && !checkError" size="tiny" :bordered="false">{{ checkLabel(item.id) }}</n-tag>
            <span class="validation-name">{{ item.name }}</span>
            <span class="validation-action">{{ item.action }}</span>
            <span class="validation-expected">预期：{{ item.expected }}</span>
          </li>
        </ul>
      </section>
    </template>

    <footer v-if="showActions" class="plan-actions">
      <n-button v-if="canRetryGeneration" size="tiny" type="primary" :disabled="busy" @click="retryGeneration">
        {{ retryGenerationLabel }}
      </n-button>
      <n-button v-if="canRefine" :type="mustAnswer ? 'primary' : 'default'" size="tiny" :disabled="busy" @click="refine">
        {{ refineLabel }}
      </n-button>
      <n-button v-if="canConfirm" size="tiny" type="primary" :disabled="busy" @click="confirm">确认并实施</n-button>
      <n-button v-if="implementationRun && canCancelImplementation" size="tiny" type="error" quaternary :disabled="busy" @click="cancel">取消实施</n-button>
      <n-button v-else-if="canCancel" size="tiny" quaternary :disabled="busy" @click="cancel">取消计划</n-button>
    </footer>
  </section>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { RunResultService, type PlanDTO } from '@/api'
import { validationStatusPresentation } from '@/composables/taskOverview'
import { planChanges, planNeedsAnswers, planReview, planSummary, usePlanChecks } from '@/composables/planReview'
import { approvalModeLabel } from '@/composables/approvalLabels'
import { planFailureReasonLabel, planGenerationFailed, planGenerationFailure, planGenerationFailureLabel, planGenerationRetryable } from '@/composables/planPresentation'
import Icon from './Icon.vue'

const props = defineProps<{ plan: PlanDTO; busy?: boolean }>()
const emit = defineEmits<{
  (e: 'refine', target: { planId: string; version: number }): void
  (e: 'retry', target: { planId: string; version: number }): void
  (e: 'confirm', planId: string, version: number): void
  (e: 'cancel', planId: string, version: number): void
  (e: 'cancel-run', runId: string): void
}>()

const selectedVersion = ref(props.plan.currentVersion)
watch([() => props.plan.id, () => props.plan.currentVersion], ([id, version], [previousId, previousVersion]) => {
  if (id !== previousId || selectedVersion.value === previousVersion) {
    selectedVersion.value = version
  }
})

const displayVersion = computed(() => props.plan.versions.find((entry) => entry.version === selectedVersion.value) ?? null)
const viewingCurrent = computed(() => selectedVersion.value === props.plan.currentVersion)
const structured = computed(() => planReview(displayVersion.value?.structured))
const mustAnswer = computed(() => planNeedsAnswers(props.plan))
const previous = computed(() => props.plan.versions.find(v => v.version === selectedVersion.value - 1))
const changes = computed(() => planChanges(planReview(previous.value?.structured), structured.value))
const config = computed(() => parseRaw(displayVersion.value?.config))
const implementationRun = computed(() =>
  props.plan.runs.find((run) => run.source === 'plan_implementation' && run.planVersion === selectedVersion.value) ?? null,
)
const generationRun = computed(() =>
  props.plan.runs.find((run) => run.id === props.plan.generationRunId) ?? null,
)
const generationFailure = computed(() => planGenerationFailed(props.plan))
const generationFailureRun = computed(() => planGenerationFailure(props.plan))
const planCardLabel = computed(() =>
  generationFailure.value && props.plan.currentVersion === 0 ? '计划' : '实施计划',
)
const retryGenerationLabel = computed(() => props.plan.currentVersion === 0 ? '重新生成' : '重试细化')

const finished = computed(() => implementationRun.value?.status === 'done')
const { statuses, error: checkError, retry } = usePlanChecks(implementationRun,
  () => props.plan.conversationId, () => props.plan.id, RunResultService.GetRunDetail)
const summary = computed(() => planSummary((structured.value.validations ?? [])
  .map(item => statuses.value.get(item.id) ?? 'not_run')))
function checkLabel(id: string) {
  if (!statuses.value.size) return '读取中'
  return validationStatusPresentation(statuses.value.get(id) ?? 'not_run').label
}

const statusType = computed(() => {
  if (!viewingCurrent.value) return 'default'
  switch (props.plan.status) {
    case 'awaiting': return 'warning'
    case 'confirmed': return 'info'
    case 'done': return checkError.value ? 'warning' : summary.value.tone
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
    case 'awaiting': return mustAnswer.value ? '待补充' : '待确认'
    case 'confirmed': return implementationRun.value?.status === 'pending' ? '待启动' : '实施中'
    case 'needs_update': return generationFailure.value ? (props.plan.currentVersion === 0 ? '生成失败' : '细化失败') : '需要更新'
    case 'interrupted': return '已中断'
    case 'done': return checkError.value ? '已实施 · 结果读取失败' : summary.value.label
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
      return generationRun.value?.status === 'failed' ? planGenerationFailureLabel(props.plan, generationRun.value) : '正在只读分析工作区并生成计划，请稍候。'
    case 'confirmed':
      if (run?.status === 'failed') return planFailureReasonLabel(run.failureReason)
      if (run?.status === 'interrupted') return '实施已中断，已有结果保留。'
      if (run?.status === 'cancelled') return '实施已取消。'
      if (run?.status === 'done') return '实施流程已完成，可在右侧工作区查看变更与结果。'
      return run?.status === 'pending' ? '版本已确认，等待工作者认领。' : '正在按已确认的计划实施。'
    case 'needs_update':
      if (generationFailure.value) return planGenerationFailureLabel(props.plan, generationFailureRun.value)
      if (run?.failurePhase === 'implementation_not_started') {
        return planFailureReasonLabel(run?.failureReason)
      }
      return planFailureReasonLabel(run?.failureReason, '工作区基线或实施配置已变化，请更新计划后重新确认。')
    case 'interrupted':
      return generationRun.value?.status === 'interrupted' ? '计划生成被中断，请基于当前工作区重新规划。' : '实施被中断，请基于当前工作区重新规划。'
    case 'done':
      return ''
    case 'cancelled':
      return '计划已取消，原对话已恢复普通发送。'
    default:
      return ''
  }
})
const canConfirm = computed(() => viewingCurrent.value && displayVersion.value !== null && !mustAnswer.value && props.plan.status === 'awaiting')
const canRetryGeneration = computed(() => viewingCurrent.value && planGenerationRetryable(props.plan))
const canRefine = computed(() =>
  viewingCurrent.value &&
  !generationFailure.value &&
  (displayVersion.value !== null || selectedVersion.value === 0) &&
  ['awaiting', 'needs_update', 'interrupted'].includes(props.plan.status),
)
const canCancel = computed(() => viewingCurrent.value && !['done', 'cancelled'].includes(props.plan.status))
const canCancelImplementation = computed(() =>
  viewingCurrent.value && props.plan.status === 'confirmed' && ['pending', 'running'].includes(implementationRun.value?.status ?? ''),
)
const showActions = computed(() => canRetryGeneration.value || canConfirm.value || canRefine.value || canCancel.value || canCancelImplementation.value)
const refineLabel = computed(() => {
  if (props.plan.status === 'needs_update') return '更新计划'
  if (props.plan.status === 'interrupted') return '重新规划并继续'
  return mustAnswer.value ? '补充答案' : '继续细化'
})

function confirm(): void {
  const version = displayVersion.value
  if (props.busy || !canConfirm.value || !version) return
  emit('confirm', props.plan.id, version.version)
}

function retryGeneration(): void {
  if (props.busy || !canRetryGeneration.value) return
  emit('retry', { planId: props.plan.id, version: selectedVersion.value })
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
.plan-card { min-width: 0; overflow-wrap: anywhere; }
.plan-head, .plan-actions, .plan-head-actions { flex-wrap: wrap; }
.plan-section summary { cursor: pointer; color: var(--w-color-link); }
.plan-section ul:not(.validation-list), .plan-section ol { padding-left: var(--w-space-6); }
.unresolved { border-left: 3px solid var(--w-color-warning); padding-left: var(--w-space-3); }
.plan-head { display: flex; align-items: center; justify-content: space-between; gap: var(--w-space-3); }
.plan-title { display: flex; align-items: center; gap: var(--w-space-2); min-width: 0; }
.plan-title strong { font-size: var(--w-font-size-lg); }
.plan-icon { color: var(--w-color-primary); font-size: 16px; }
.plan-version { color: var(--w-color-text-3); font-family: var(--w-font-mono); font-size: var(--w-font-size-sm); }
.plan-head-actions { display: flex; align-items: center; gap: var(--w-space-2); flex-shrink: 0; }
.version-select { width: 72px; }
.plan-status { margin: var(--w-space-3) 0 0; color: var(--w-color-text-2); font-size: var(--w-font-size-sm); }
.plan-status.is-error { color: var(--w-color-danger-text); }
.plan-status.is-warning { color: var(--w-color-warning-text); }
.plan-status.is-success { color: var(--w-color-success-text); }
.plan-meta { display: flex; flex-wrap: wrap; gap: var(--w-space-1) var(--w-space-3); margin-top: var(--w-space-2); color: var(--w-color-text-3); font-size: var(--w-font-size-sm); }
.plan-workspace { max-width: 100%; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-family: var(--w-font-mono); }
.plan-config { font-family: var(--w-font-mono); }
.plan-section { margin-top: var(--w-space-4); }
.plan-section h3 { margin: 0 0 var(--w-space-1); font-size: var(--w-font-size); font-weight: 600; color: var(--w-color-text); }
.plan-section p { margin: 0; color: var(--w-color-text-2); line-height: var(--w-line-height); }
.path-list, .step-list, .validation-list { margin: 0; padding-left: var(--w-space-6); color: var(--w-color-text-2); }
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
