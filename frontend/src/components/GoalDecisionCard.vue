<template>
  <section v-if="goal" class="goal-decision-card" :data-goal-id="goal.id" aria-label="Goal 验收决策卡片">
    <header class="goal-decision-head">
      <div class="goal-main">
        <n-tag size="small" :bordered="false" :type="statusType">{{ goalStatusLabel(goal.status) }}</n-tag>
        <strong class="goal-objective" :title="goal.objective">{{ goal.objective }}</strong>
        <span class="goal-stats">第 {{ prog.turn }} / {{ goal.maxTurns }} 轮 · {{ prog.inputTokens + prog.outputTokens }} / {{ goal.maxTokens }} tokens</span>
        <span v-if="prog.detail" class="goal-detail" :title="prog.detail">{{ prog.detail }}</span>
      </div>
      <div class="goal-actions">
        <n-button v-if="primaryAction === 'resume'" size="tiny" :disabled="acting" @click="perform(goalStore.resume)">继续执行</n-button>
        <n-button v-else-if="primaryAction === 'confirm'" size="tiny" type="primary" :disabled="acting" @click="perform(goalStore.confirm)">确认达成</n-button>
        <template v-if="!ending">
          <n-button size="tiny" quaternary type="error" :disabled="acting" @click="ending = true">终止</n-button>
        </template>
        <template v-else>
          <span class="goal-end-confirm">确认终止整个目标？</span>
          <n-button size="tiny" quaternary :disabled="acting" @click="ending = false">取消</n-button>
          <n-button size="tiny" type="error" :loading="acting" @click="endGoal">确认终止</n-button>
        </template>
      </div>
    </header>

    <section class="goal-review" aria-label="目标完成标准与证据">
      <header class="goal-review-head">
        <strong>完成标准</strong>
        <span>来源：{{ criterionSourceLabel(goal.criterionSource) }} · 修订 {{ goal.criterionRevision }} · 目标修订 {{ goal.revision }}</span>
      </header>
      <p v-if="goal.judgeReason" class="goal-judge-reason">Judge：{{ goal.judgeReason }}</p>
      <div v-for="criterion in goal.criteria" :key="criterion.id" class="goal-criterion">
        <div class="goal-criterion-main">
          <strong>{{ criterion.text }}</strong>
          <span class="goal-criterion-status" :class="criterion.status">{{ criterionStatusLabel(criterion.status) }}</span>
        </div>
        <div v-if="criterion.evidence.length" class="goal-evidence">
          <button
            v-for="evidence in criterion.evidence"
            :key="evidence.id"
            type="button"
            class="goal-evidence-item"
            @click="emit('open-evidence', evidence)"
          >
            {{ evidence.summary || evidence.kind }}
          </button>
        </div>
        <n-button
          v-if="goal.status === 'awaiting_review' && criterion.status === 'unknown'"
          size="tiny"
          :disabled="acting"
          @click="confirmCriterion(criterion.id)"
        >人工确认此项</n-button>
      </div>
      <n-button
        v-if="!goal.criterionConfirmedByUser && ['blocked', 'paused'].includes(goal.status)"
        size="tiny"
        secondary
        :disabled="acting"
        @click="confirmCriteria"
      >确认当前标准</n-button>
    </section>

    <section class="goal-advanced" aria-label="目标高级设置">
      <details>
        <summary>高级设置</summary>
        <div class="goal-meta">
          <span>执行修订 {{ goal.executionRevision }}</span>
          <span>活动时长 {{ formatActiveDuration(prog.activeDurationMs || goal.activeDurationMs) }}</span>
          <span v-if="goal.maxActiveDurationMin">活动预算 {{ goal.maxActiveDurationMin }} 分钟</span>
          <span v-if="prog.stopReason || goal.stopReason">停因：{{ prog.stopReason || goal.stopReason }}</span>
        </div>
        <label class="goal-field">
          <span>目标</span>
          <n-input v-model:value="objectiveDraft" type="textarea" :autosize="{ minRows: 2, maxRows: 4 }" />
        </label>
        <div class="goal-field-actions">
          <n-button size="tiny" :loading="saving" :disabled="acting || !objectiveDraft.trim()" @click="saveObjective">保存目标</n-button>
        </div>
        <label class="goal-field">
          <span>完成标准（每行一项）</span>
          <n-input v-model:value="criteriaDraft" type="textarea" :autosize="{ minRows: 3, maxRows: 8 }" />
        </label>
        <div class="goal-field-actions">
          <n-button size="tiny" :loading="saving" :disabled="acting || !criteriaDraft.trim()" @click="saveCriteria">发布新标准修订</n-button>
        </div>
        <div class="goal-budget-grid">
          <label class="goal-field">
            <span>最大轮次</span>
            <n-input-number v-model:value="budgetDraft.maxTurns" :min="1" :max="50" />
          </label>
          <label class="goal-field">
            <span>最大 Token</span>
            <n-input-number v-model:value="budgetDraft.maxTokens" :min="1" />
          </label>
          <label class="goal-field">
            <span>最长时长（分钟）</span>
            <n-input-number v-model:value="budgetDraft.maxDurationMin" :min="1" />
          </label>
          <label class="goal-field">
            <span>活动时长（分钟）</span>
            <n-input-number v-model:value="budgetDraft.maxActiveDurationMin" :min="1" />
          </label>
        </div>
        <div class="goal-field-actions">
          <n-button size="tiny" :loading="saving" :disabled="acting" @click="saveBudget">保存预算</n-button>
        </div>
      </details>
    </section>
  </section>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useMessage } from 'naive-ui'
import type { GoalBudgetInput, GoalCriterionDTO, GoalEvidenceDTO } from '@/api'
import { useGoalStore } from '@/stores/goal'
import { formatActiveDuration, goalPrimaryAction, goalStatusLabel } from '@/composables/goalPresentation'

const emit = defineEmits<{ (e: 'open-evidence', evidence: GoalEvidenceDTO): void }>()
const goalStore = useGoalStore()
const message = useMessage()
const acting = ref(false)
const saving = ref(false)
const ending = ref(false)
const objectiveDraft = ref('')
const criteriaDraft = ref('')
const budgetDraft = ref<GoalBudgetInput>({ maxTurns: 10, maxTokens: 200_000, maxDurationMin: 30, maxActiveDurationMin: 30 })

const goal = computed(() => goalStore.activeGoal() ?? goalStore.goals[0])
const prog = computed(() => goalStore.progress[goal.value?.id ?? ''] ?? {
  turn: goal.value?.turn ?? 0,
  detail: goal.value?.detail ?? '',
  inputTokens: goal.value?.inputTokens ?? 0,
  outputTokens: goal.value?.outputTokens ?? 0,
  revision: goal.value?.revision ?? 0,
  stopReason: goal.value?.stopReason ?? '',
  activeDurationMs: goal.value?.activeDurationMs ?? 0,
})
const primaryAction = computed(() => goalPrimaryAction(goal.value ?? { status: '' }, acting.value || saving.value))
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
  criteriaDraft.value = goal.value.criteria.map((criterion) => criterion.text).join('\n')
  budgetDraft.value = {
    maxTurns: goal.value.maxTurns,
    maxTokens: goal.value.maxTokens,
    maxDurationMin: goal.value.maxDurationMin,
    maxActiveDurationMin: goal.value.maxActiveDurationMin || 30,
  }
}, { immediate: true })

function criterionSourceLabel(source: string): string {
  if (source === 'user') return '用户'
  if (source === 'mixed') return '用户与 Agent'
  return 'Agent 推导'
}

function criterionStatusLabel(status: string): string {
  if (status === 'satisfied') return '已满足'
  if (status === 'unknown') return '待核验'
  return '待完成'
}

async function perform(action: (id: string) => Promise<void>) {
  if (acting.value || !goal.value) return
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
  const items: GoalCriterionDTO[] = criteriaDraft.value.split('\n').map((text) => text.trim()).filter(Boolean).map((text, index) => ({
    id: `criterion-${index + 1}`,
    text,
    required: true,
    status: 'pending',
    evidence: [],
  }))
  saving.value = true
  try {
    await goalStore.updateCriteria(goal.value.id, items)
  } catch (error: unknown) {
    message.error(error instanceof Error ? error.message : '发布标准修订失败')
  } finally {
    saving.value = false
  }
}

async function saveBudget() {
  if (!goal.value) return
  saving.value = true
  try {
    await goalStore.updateBudget(goal.value.id, budgetDraft.value)
  } catch (error: unknown) {
    message.error(error instanceof Error ? error.message : '保存预算失败')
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
.goal-criterion-status.satisfied { color: var(--w-color-success); }
.goal-criterion-status.unknown { color: var(--w-color-warning); }
.goal-evidence { display: flex; flex-wrap: wrap; gap: var(--w-space-1); }
.goal-evidence-item { border: 0; background: transparent; color: var(--w-color-primary); cursor: pointer; text-align: left; }
.goal-evidence-item:disabled { color: var(--w-color-text-3); cursor: default; }
.goal-advanced { padding: 0 var(--w-space-3) var(--w-space-3); }
.goal-advanced summary { cursor: pointer; color: var(--w-color-text-2); font-size: var(--w-font-size-sm); }
.goal-meta { display: flex; flex-wrap: wrap; gap: var(--w-space-3); margin: var(--w-space-2) 0; color: var(--w-color-text-3); font-size: var(--w-font-size-xs); }
.goal-field { display: grid; gap: var(--w-space-1); margin-top: var(--w-space-2); color: var(--w-color-text-2); font-size: var(--w-font-size-sm); }
.goal-field-actions { display: flex; justify-content: flex-end; margin-top: var(--w-space-1); }
.goal-budget-grid { display: grid; grid-template-columns: repeat(4, minmax(0, 1fr)); gap: var(--w-space-2); }
@media (max-width: 900px) {
  .goal-decision-head { align-items: flex-start; flex-direction: column; }
  .goal-objective { max-width: 100%; }
  .goal-budget-grid { grid-template-columns: repeat(2, minmax(0, 1fr)); }
}
</style>
