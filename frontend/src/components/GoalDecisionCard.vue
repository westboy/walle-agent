<template>
  <section
    v-if="goal"
    class="goal-decision-card"
    :class="{ 'is-docked': docked, 'is-collapsed': docked && !expanded }"
    :data-goal-id="goal.id"
    :tabindex="docked ? -1 : undefined"
    aria-label="目标验收决策卡片"
  >
    <header class="goal-decision-head">
      <div class="goal-main">
        <Icon v-if="docked" name="target" class="goal-leading-icon" />
        <n-tag size="small" :bordered="false" :type="statusType">{{ goalStatusLabel(goal.status) }}</n-tag>
        <strong class="goal-objective" :title="goal.objective">{{ goal.objective }}</strong>
        <span class="goal-stats">第 {{ formatGoalUsage(prog.turn, goal.maxTurns) }} 轮 · {{ formatGoalUsage(prog.inputTokens + prog.outputTokens, goal.maxTokens) }} Token</span>
        <span v-if="prog.detail" class="goal-detail" :title="prog.detail">{{ prog.detail }}</span>
      </div>
      <div class="goal-actions">
        <template v-if="docked">
          <n-button
            v-if="dockActionLabel"
            size="tiny"
            :type="primaryAction === 'confirm' || primaryAction === 'confirm_criteria' ? 'primary' : 'secondary'"
            :disabled="busy"
            @click="onDockAction"
          >{{ dockActionLabel }}</n-button>
          <n-button
            v-if="primaryAction !== 'resume' && goal.allowedActions.includes('resume')"
            size="tiny"
            :disabled="busy"
            @click="perform(goalStore.resume)"
          >{{ goal.status === 'awaiting_review' ? '继续完善' : '继续执行' }}</n-button>
          <button
            type="button"
            class="goal-panel-toggle"
            :aria-expanded="expanded"
            :aria-controls="expanded ? panelId : undefined"
            @click="expanded = !expanded"
          >
            <span>{{ expanded ? '收起' : '展开' }}</span>
            <Icon name="chevron-down" />
          </button>
        </template>
        <template v-else>
          <n-button v-if="primaryAction === 'confirm'" size="tiny" type="primary" :disabled="busy" @click="perform(goalStore.confirm)">确认完成</n-button>
          <n-button v-if="goal.allowedActions.includes('resume')" size="tiny" :disabled="busy" @click="perform(goalStore.resume)">{{ goal.status === 'awaiting_review' ? '继续完善' : '继续执行' }}</n-button>
          <template v-if="!ending">
            <n-button size="tiny" quaternary type="error" :disabled="busy" @click="ending = true">终止目标</n-button>
          </template>
          <template v-else>
            <span class="goal-end-confirm">终止后，walle 将停止推进此目标。确定终止吗？</span>
            <n-button size="tiny" quaternary :disabled="busy" @click="ending = false">取消</n-button>
            <n-button size="tiny" type="error" :loading="acting" @click="endGoal">终止目标</n-button>
          </template>
        </template>
      </div>
    </header>

    <div
      v-if="!docked || expanded"
      :id="docked ? panelId : undefined"
      class="goal-decision-body"
      :role="docked ? 'region' : undefined"
      :aria-label="docked ? '目标详情' : undefined"
    >
      <section class="goal-review" aria-label="目标完成标准与证据">
        <header class="goal-review-head">
          <strong>完成标准</strong>
          <span>{{ criterionSourceLabel(goal.criterionSource) }} · 标准第 {{ goal.criterionRevision }} 版</span>
        </header>
        <p v-if="primaryAction === 'review'" class="goal-judge-reason">请逐项核验，所有必需项满足后可确认完成。</p>
        <p v-if="goal.judgeReason" class="goal-judge-reason">验收意见 · {{ goal.judgeReason }}</p>
        <div v-for="criterion in goal.criteria" :key="criterion.id" class="goal-criterion">
          <div class="goal-criterion-main">
            <strong>{{ criterion.text }}</strong>
            <span class="goal-criterion-method">方式：{{ verificationLabel(criterion.verification) }}{{ criterion.required ? '' : ' · 可选' }}</span>
            <span class="goal-criterion-status" :class="criterion.status">{{ criterionStatusLabel(criterion.status) }}</span>
          </div>
          <p v-if="criterion.reason" class="goal-judge-reason">{{ criterion.reason }}</p>
          <div v-if="criterion.evidence.length" class="goal-evidence">
            <button
              v-for="evidence in criterion.evidence"
              :key="evidence.id"
              type="button"
              class="goal-evidence-item"
              @click="emit('open-evidence', evidence)"
            >
              {{ evidence.summary || evidenceKindLabel(evidence.kind) }}
            </button>
          </div>
          <n-button
            v-if="criterion.allowedActions.includes('confirm')"
            size="tiny"
            :disabled="busy"
            @click="confirmCriterion(criterion.id)"
          >确认此项</n-button>
        </div>
        <n-button
          v-if="primaryAction === 'confirm_criteria'"
          type="primary"
          size="tiny"
          secondary
          :disabled="busy"
          @click="confirmCriteria"
        >确认当前标准</n-button>
      </section>

      <section v-if="goal.schemaVersion === 2 && goal.allowedActions.length" class="goal-advanced" aria-label="目标高级设置">
        <details :open="needsInput" :key="goal.id + ':' + goal.revision">
          <summary>{{ primaryAction === 'clarify' ? '补充目标' : primaryAction === 'edit_criteria' ? '补充完成标准' : '高级设置' }}</summary>
          <div class="goal-meta">
            <span>目标修订 {{ goal.revision }}</span>
            <span>活动时长 {{ formatActiveDuration(prog.activeDurationMs ?? goal.activeDurationMs ?? 0) }}</span>
            <span v-if="goal.maxActiveDurationMin">活动时长上限 {{ goal.maxActiveDurationMin }} 分钟</span>
          </div>
          <label class="goal-field">
            <span>{{ primaryAction === 'clarify' ? '补充必要信息并保存目标，再核对完成标准。' : '目标' }}</span>
            <n-input v-model:value="objectiveDraft" type="textarea" :autosize="{ minRows: 2, maxRows: 4 }" />
          </label>
          <div class="goal-field-actions">
            <n-button size="tiny" :loading="saving" :disabled="busy || !objectiveDraft.trim() || objectiveDraft.trim() === goal.objective.trim()" @click="saveObjective">保存目标</n-button>
          </div>
          <template v-if="primaryAction !== 'clarify'">
            <strong>完成标准</strong>
            <div v-for="(row, i) in criteriaDraft" :key="row.id" class="criterion-editor">
              <n-input v-model:value="row.text" :aria-label="'标准 ' + (i + 1)" type="textarea" :autosize="{ minRows: 1, maxRows: 5 }" />
              <n-select v-model:value="row.verification" :options="verificationOptions" :aria-label="'验收方式 ' + (i + 1)" size="small" />
              <n-checkbox v-model:checked="row.required">必需</n-checkbox>
              <n-button size="tiny" :disabled="criteriaDraft.length <= 1" @click="criteriaDraft.splice(i, 1)">移除</n-button>
            </div>
            <div class="goal-field-actions">
              <n-button size="tiny" :disabled="criteriaDraft.length >= 20" @click="addCriterion">添加标准</n-button>
              <n-button size="tiny" :loading="saving" :disabled="busy || !validCriteria" @click="saveCriteria">保存并确认标准</n-button>
            </div>
          </template>
          <template v-if="goal.allowedActions.includes('resume') || goal.status === 'active'">
            <div class="goal-meta">
              <span>执行限制（可选）</span>
              <n-button v-for="preset in budgets" :key="preset.label" size="tiny" @click="Object.assign(budgetDraft, preset.values)">{{ preset.label }}</n-button>
            </div>
            <div class="goal-budget-grid">
              <label class="goal-field">
                <span>最多执行轮数</span>
                <n-input-number v-model:value="budgetDraft.maxTurns" :min="1" :precision="0" placeholder="不限" clearable />
              </label>
              <label class="goal-field">
                <span>累计 Token</span>
                <n-input-number v-model:value="budgetDraft.maxTokens" :min="1" :precision="0" placeholder="不限" clearable />
              </label>
              <label class="goal-field">
                <span>活动时长（分钟）</span>
                <n-input-number v-model:value="budgetDraft.maxActiveDurationMin" :min="1" :precision="0" placeholder="不限" clearable />
              </label>
            </div>
            <div class="goal-field-actions">
              <n-button size="tiny" :loading="saving" :disabled="busy || !validBudget" @click="saveBudget">保存限制</n-button>
            </div>
          </template>
          <p v-if="goal.status === 'active'" class="goal-judge-reason">保存修改将暂停当前执行。</p>
        </details>
      </section>

      <section v-if="docked" class="goal-docked-danger" aria-label="终止目标">
        <template v-if="!ending">
          <n-button size="tiny" quaternary type="error" :disabled="busy" @click="ending = true">终止目标</n-button>
        </template>
        <template v-else>
          <span class="goal-end-confirm">终止后，walle 将停止推进此目标。确定终止吗？</span>
          <n-button size="tiny" quaternary :disabled="busy" @click="ending = false">取消</n-button>
          <n-button size="tiny" type="error" :loading="acting" @click="endGoal">终止目标</n-button>
        </template>
      </section>
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useMessage } from 'naive-ui'
import type { GoalCriterionDTO, GoalEvidenceDTO } from '@/api'
import { useGoalStore } from '@/stores/goal'
import { formatActiveDuration, formatGoalUsage, goalPrimaryAction, goalStatusLabel } from '@/composables/goalPresentation'
import Icon from './Icon.vue'

const props = defineProps<{ docked?: boolean; defaultExpanded?: boolean }>()
const emit = defineEmits<{ (e: 'open-evidence', evidence: GoalEvidenceDTO): void }>()
const goalStore = useGoalStore()
const message = useMessage()
const acting = ref(false)
const saving = ref(false)
const ending = ref(false)
const expanded = ref(props.defaultExpanded ?? false)
const objectiveDraft = ref('')
type Draft = Pick<GoalCriterionDTO, 'id' | 'text' | 'verification' | 'required'>
const criteriaDraft = ref<Draft[]>([])
const verificationOptions = [
  { label: '自动验证', value: 'auto' }, { label: '交付物验证', value: 'artifact' },
  { label: '语义评估', value: 'semantic' }, { label: '人工验收', value: 'manual' },
]
const verificationLabel = (value: string) => verificationOptions.find(item => item.value === value)?.label ?? '自动验证'
function addCriterion() {
  criteriaDraft.value.push({ id: crypto.randomUUID(), text: '', required: true, verification: 'auto' })
}
const validCriteria = computed(() => criteriaDraft.value.some(row => row.required) && criteriaDraft.value.every(row => row.text.trim()))
type BudgetDraft = Record<'maxTurns' | 'maxTokens' | 'maxActiveDurationMin', number | null>
const budgets = [
  { label: '不限', values: { maxTurns: null, maxTokens: null, maxActiveDurationMin: null } },
  { label: '精简', values: { maxTurns: 3, maxTokens: 50_000, maxActiveDurationMin: 10 } },
  { label: '标准', values: { maxTurns: 10, maxTokens: 200_000, maxActiveDurationMin: 30 } },
]
const budgetDraft = ref<BudgetDraft>({ ...budgets[0].values })
const validBudget = computed(() => Object.values(budgetDraft.value)
  .every(value => value === null || (Number.isSafeInteger(value) && value > 0)))
const busy = computed(() => acting.value || saving.value)
const goal = computed(() => goalStore.activeGoal())
const primaryAction = computed(() => goal.value ? goalPrimaryAction(goal.value) : 'none')
const needsInput = computed(() => ['clarify', 'edit_criteria'].includes(primaryAction.value))
const panelId = computed(() => `goal-details-${goal.value?.id ?? 'pending'}`)
const dockActionLabel = computed(() => {
  if (!props.docked) return ''
  switch (primaryAction.value) {
    case 'confirm': return '确认完成'
    case 'confirm_criteria': return '确认当前标准'
    case 'clarify': return '补充目标'
    case 'edit_criteria': return '补充完成标准'
    case 'review': return '查看验收'
    case 'resume': return goal.value?.status === 'awaiting_review' ? '继续完善' : '继续执行'
    default: return ''
  }
})
const prog = computed(() => {
  const entry = goalStore.progress[goal.value?.id ?? '']
  if (entry && entry.revision >= (goal.value?.revision ?? 0)) return entry
  return {
    turn: goal.value?.turn ?? 0,
    detail: goal.value?.detail ?? '',
    inputTokens: goal.value?.inputTokens ?? 0,
    outputTokens: goal.value?.outputTokens ?? 0,
    revision: goal.value?.revision ?? 0,
    stopReason: goal.value?.stopReason ?? '',
    activeDurationMs: goal.value?.activeDurationMs ?? 0,
  }
})
const statusType = computed(() => {
  switch (goal.value?.status) {
    case 'active': return 'info'
    case 'paused':
    case 'awaiting_review': return 'warning'
    case 'blocked':
    case 'failed': return 'error'
    case 'completed': return 'success'
    default: return 'default'
  }
})

watch([() => goal.value?.id, () => goal.value?.revision], () => {
  if (!goal.value) return
  objectiveDraft.value = goal.value.objective
  ending.value = false
  criteriaDraft.value = goal.value.criteria.map(({ id, text, verification, required }) => ({ id, text, verification, required }))
  if (!criteriaDraft.value.length) addCriterion()
  budgetDraft.value = {
    maxTurns: goal.value.maxTurns || null,
    maxTokens: goal.value.maxTokens || null,
    maxActiveDurationMin: goal.value.maxActiveDurationMin || null,
  }
}, { immediate: true })

watch([() => goal.value?.id, () => props.defaultExpanded], ([id, defaultExpanded]) => {
  if (id) expanded.value = defaultExpanded ?? false
})

function criterionSourceLabel(source: string): string {
  if (source === 'user') return '用户'
  if (source === 'mixed') return '用户与 walle'
  return '由 walle 生成'
}

function criterionStatusLabel(status: string): string {
  if (status === 'satisfied') return '已满足'
  if (status === 'unknown') return '待核验'
  return '待完成'
}

function evidenceKindLabel(kind: string): string {
  switch (kind) {
    case 'run_verification': return '运行验证'
    case 'file': return '文件证据'
    case 'artifact': return '交付物'
    case 'work_item': return '工作项记录'
    case 'user_confirmation': return '人工确认'
    default: return '查看证据'
  }
}

function onDockAction(): void {
  switch (primaryAction.value) {
    case 'confirm':
      void perform(goalStore.confirm)
      return
    case 'confirm_criteria':
      void confirmCriteria()
      return
    case 'clarify':
    case 'edit_criteria':
    case 'review':
      expanded.value = true
      return
    case 'resume':
      void perform(goalStore.resume)
      return
    default:
      return
  }
}

async function perform(action: (id: string) => Promise<void>) {
  if (busy.value || !goal.value) return
  acting.value = true
  try {
    await action(goal.value.id)
  } catch (error: unknown) {
    message.error(error instanceof Error ? error.message : '目标操作失败')
  } finally {
    acting.value = false
  }
}

async function confirmCriteria() {
  if (!goal.value) return
  await perform((id) => goalStore.confirmCriteria(id))
}

async function confirmCriterion(itemId: string) {
  if (!goal.value) return
  await perform((id) => goalStore.confirmCriterion(id, itemId))
}

async function endGoal() {
  await perform((id) => goalStore.cancel(id))
  ending.value = false
}

async function saveObjective() {
  if (!goal.value) return
  saving.value = true
  try {
    await goalStore.updateObjective(goal.value.id, objectiveDraft.value.trim())
  } catch (error: unknown) {
    message.error(error instanceof Error ? error.message : '保存目标失败')
  } finally {
    saving.value = false
  }
}

async function saveCriteria() {
  if (!goal.value) return
  const items: GoalCriterionDTO[] = criteriaDraft.value.map(row => ({
    ...row, text: row.text.trim(), status: 'pending', reason: '', evidence: [], allowedActions: [],
  }))
  saving.value = true
  try {
    await goalStore.updateCriteria(goal.value.id, items)
  } catch (error: unknown) {
    message.error(error instanceof Error ? error.message : '保存完成标准失败')
  } finally {
    saving.value = false
  }
}

async function saveBudget() {
  if (!goal.value) return
  saving.value = true
  try {
    const { maxTurns, maxTokens, maxActiveDurationMin } = budgetDraft.value
    await goalStore.updateBudget(goal.value.id, {
      maxTurns: maxTurns ?? 0,
      maxTokens: maxTokens ?? 0,
      maxActiveDurationMin: maxActiveDurationMin ?? 0,
      maxDurationMin: goal.value.maxDurationMin,
    })
  } catch (error: unknown) {
    message.error(error instanceof Error ? error.message : '保存执行限制失败')
  } finally {
    saving.value = false
  }
}
</script>

<style scoped>
.goal-decision-card {
  margin: var(--w-space-3);
  border: 1px solid var(--w-color-border);
  border-radius: var(--w-radius-md);
  background: var(--w-color-surface);
  overflow: hidden;
}
.goal-decision-card.is-docked {
  display: flex;
  flex-direction: column;
  width: 100%;
  max-height: min(52vh, 480px);
  margin: 0 0 var(--w-space-2);
  box-shadow: var(--w-shadow-composer);
  pointer-events: auto;
}
.goal-decision-card.is-docked .goal-decision-head {
  flex-shrink: 0;
}
.goal-decision-card.is-docked.is-collapsed .goal-decision-head {
  border-bottom: 0;
}
.goal-decision-body {
  min-height: 0;
}
.goal-decision-card.is-docked .goal-decision-body {
  overflow-y: auto;
  overscroll-behavior: contain;
  scrollbar-width: thin;
}
.goal-leading-icon {
  flex-shrink: 0;
  color: var(--w-color-primary);
  font-size: var(--w-icon-size);
}
.goal-decision-card.is-docked .goal-main {
  flex: 1 1 260px;
}
.goal-decision-card.is-docked .goal-objective {
  max-width: 100%;
}
.goal-panel-toggle {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: var(--w-space-1);
  min-height: 26px;
  padding: var(--w-space-1) var(--w-space-2);
  border: 1px solid var(--w-color-border);
  border-radius: var(--w-radius-sm);
  background: var(--w-color-surface);
  color: var(--w-color-text-2);
  font: inherit;
  font-size: var(--w-font-size-xs);
  cursor: pointer;
}
.goal-panel-toggle:hover, .goal-panel-toggle[aria-expanded='true'] {
  border-color: var(--w-color-primary);
  color: var(--w-color-selected-text);
}
.goal-panel-toggle:focus-visible {
  outline: 2px solid var(--w-color-primary);
  outline-offset: 1px;
}
.goal-panel-toggle .w-icon {
  transition: transform 150ms ease;
}
.goal-panel-toggle[aria-expanded='true'] .w-icon {
  transform: rotate(180deg);
}
.goal-docked-danger {
  display: flex;
  align-items: center;
  justify-content: flex-end;
  flex-wrap: wrap;
  gap: var(--w-space-1);
  padding: var(--w-space-2) var(--w-space-3);
  border-top: 1px solid var(--w-color-border);
}
.goal-decision-head {
  display: flex; align-items: center; gap: var(--w-space-3);
  padding: var(--w-space-2) var(--w-space-3);
  background: var(--w-color-primary-soft);
  border-bottom: 1px solid var(--w-color-border);
  font-size: var(--w-font-size-sm);
}
.goal-main { display: flex; align-items: center; gap: var(--w-space-2); flex: 1; min-width: 0; }
.goal-objective { font-weight: 600; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; max-width: 40%; }
.goal-stats { color: var(--w-color-text-2); flex-shrink: 0; }
.goal-detail { color: var(--w-color-text-3); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.goal-actions { display: flex; align-items: center; gap: var(--w-space-1); flex-shrink: 0; }
.goal-end-confirm { color: var(--w-color-text-2); font-size: var(--w-font-size-xs); }
.goal-review { display: grid; gap: var(--w-space-2); padding: var(--w-space-3); border-bottom: 1px solid var(--w-color-border); }
.goal-review-head { display: flex; align-items: center; gap: var(--w-space-2); color: var(--w-color-text-2); font-size: var(--w-font-size-sm); }
.goal-judge-reason { margin: 0; color: var(--w-color-text-2); font-size: var(--w-font-size-sm); }
.goal-criterion { display: grid; gap: var(--w-space-1); padding: var(--w-space-2); border: 1px solid var(--w-color-border); border-radius: var(--w-radius-sm); }
.goal-criterion-main { display: flex; align-items: center; gap: var(--w-space-2); }
.goal-criterion-status { color: var(--w-color-text-3); font-size: var(--w-font-size-xs); }
.goal-criterion-method { color: var(--w-color-text-3); font-size: var(--w-font-size-xs); }
.goal-criterion-status.satisfied { color: var(--w-color-success-text); }
.goal-criterion-status.unknown { color: var(--w-color-warning-text); }
.goal-evidence { display: flex; flex-wrap: wrap; gap: var(--w-space-1); }
.goal-evidence-item { border: 0; background: transparent; color: var(--w-color-link); cursor: pointer; text-align: left; }
.goal-evidence-item:disabled { color: var(--w-color-text-3); cursor: default; }
.goal-advanced { padding: 0 var(--w-space-3) var(--w-space-3); }
.goal-advanced summary { cursor: pointer; color: var(--w-color-text-2); font-size: var(--w-font-size-sm); }
.goal-meta { display: flex; flex-wrap: wrap; gap: var(--w-space-3); margin: var(--w-space-2) 0; color: var(--w-color-text-3); font-size: var(--w-font-size-xs); }
.goal-field { display: grid; gap: var(--w-space-1); margin-top: var(--w-space-2); color: var(--w-color-text-2); font-size: var(--w-font-size-sm); }
.goal-field-actions { display: flex; justify-content: flex-end; margin-top: var(--w-space-1); }
.goal-budget-grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(125px, 1fr)); gap: var(--w-space-2); }
.goal-decision-head, .goal-actions, .goal-main, .goal-criterion-main, .goal-review-head, .goal-field-actions { flex-wrap: wrap; }
.goal-criterion, .goal-judge-reason { overflow-wrap: anywhere; min-width: 0; }
.goal-advanced summary { padding: var(--w-space-2) 0; }
.criterion-editor { display: flex; align-items: center; gap: var(--w-space-2); flex-wrap: wrap; margin: var(--w-space-2) 0; }
.criterion-editor :deep(.n-input) { flex: 1 1 200px; }
.criterion-editor :deep(.n-select) { width: 128px; }
@media (max-width: 900px) {
  .goal-decision-head { align-items: flex-start; flex-direction: column; }
  .goal-objective { max-width: 100%; }
  .goal-budget-grid { grid-template-columns: repeat(2, minmax(0, 1fr)); }
  .goal-decision-card.is-docked .goal-decision-head { align-items: center; flex-direction: row; }
}
@container (max-width: 560px) {
  .goal-decision-card.is-docked .goal-stats,
  .goal-decision-card.is-docked .goal-detail { display: none; }
  .goal-decision-card.is-docked .goal-actions { width: 100%; justify-content: flex-end; }
}
@media (prefers-reduced-motion: reduce) {
  .goal-panel-toggle .w-icon { transition: none; }
}
</style>
