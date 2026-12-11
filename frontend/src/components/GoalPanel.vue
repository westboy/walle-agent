<template>
  <div v-if="goal" class="goal-panel" :data-goal-id="goal.id" tabindex="-1">
    <div class="goal-main">
      <n-tag size="small" :bordered="false" :type="statusType">{{ statusLabel }}</n-tag>
      <span class="goal-objective" :title="goal.objective">{{ goal.objective }}</span>
      <span class="goal-stats">
        第 {{ prog.turn }} / {{ goal.maxTurns }} 轮 · {{ prog.inputTokens + prog.outputTokens }} / {{ goal.maxTokens }} tokens
      </span>
      <span v-if="prog.detail" class="goal-detail">{{ prog.detail }}</span>
    </div>
    <div v-if="goalStore.activeGoal()" class="goal-actions">
      <n-button v-if="goal.status === 'active'" size="tiny" :disabled="acting" @click="perform(goalStore.pause)">暂停</n-button>
      <template v-else>
        <n-button v-if="goal.status === 'awaiting_review'" size="tiny" type="primary" :disabled="acting" @click="perform(goalStore.confirm)">确认达成</n-button>
        <n-button size="tiny" :disabled="acting" @click="perform(goalStore.resume)">继续执行</n-button>
      </template>
      <n-button size="tiny" quaternary type="error" :disabled="acting" @click="perform(goalStore.cancel)">终止</n-button>
    </div>
  </div>
  <div v-if="goal?.status === 'awaiting_review'" class="goal-review">
    <strong>完成标准</strong>
    <span>{{ goal.criterion }}</span>
  </div>

  <!-- 创建入口已移至 Composer 快捷操作行（设定目标 chip，经 useGoalCreate 触发同一弹窗） -->

  <n-modal v-model:show="showCreate" preset="card" style="width: 520px" title="设定目标">
    <p v-if="selection" class="selected-mode">
      {{ selection.presetLabel }} · {{ selection.modelLabel }} · {{ approvalModeLabel(selection.effectiveApprovalMode) }}
    </p>
    <n-form label-placement="top">
      <n-form-item label="目标">
        <n-input v-model:value="form.objective" type="textarea" :autosize="{ minRows: 2, maxRows: 6 }" placeholder="要达成什么，如：把 README 翻译成英文并保持格式" />
      </n-form-item>
      <n-form-item label="完成标准" required>
        <n-input v-model:value="form.criterion" type="textarea" :autosize="{ minRows: 2, maxRows: 4 }" placeholder="如：README.en.md 存在且格式与原文件一致" />
      </n-form-item>
      <div class="goal-budget">
        <n-form-item label="最大轮次">
          <n-input-number v-model:value="form.maxTurns" :min="1" :max="50" />
        </n-form-item>
        <n-form-item label="最大 token 数">
          <n-input-number v-model:value="form.maxTokens" :min="1" />
        </n-form-item>
        <n-form-item label="最长时长（分钟）">
          <n-input-number v-model:value="form.maxDurationMin" :min="1" />
        </n-form-item>
      </div>
    </n-form>
    <template #footer>
      <div class="create-footer">
        <n-button size="small" @click="showCreate = false">取消</n-button>
        <n-button size="small" type="primary" :loading="creating" :disabled="!canCreate" @click="create">开始执行</n-button>
      </div>
    </template>
  </n-modal>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useMessage } from 'naive-ui'
import { useGoalStore } from '@/stores/goal'
import { useGoalCreate, type GoalSelection } from '@/composables/useGoalCreate'
import { approvalModeLabel } from '@/composables/approvalLabels'

const props = defineProps<{ conversationId: string | null }>()
const goalStore = useGoalStore()
const message = useMessage()
const { openRequest } = useGoalCreate()

const showCreate = ref(false)
const creating = ref(false)
const acting = ref(false)
const selection = ref<GoalSelection | null>(null)
const defaultForm = { objective: '', criterion: '', maxTurns: 10, maxTokens: 200_000, maxDurationMin: 30 }
const form = ref<{ objective: string; criterion: string; maxTurns: number | null; maxTokens: number | null; maxDurationMin: number | null }>({ ...defaultForm })
const canCreate = computed(() =>
  selection.value?.conversationId === props.conversationId &&
  !!form.value.objective.trim() &&
  !!form.value.criterion.trim() &&
  [form.value.maxTurns, form.value.maxTokens, form.value.maxDurationMin].every((value) => value !== null && value > 0),
)

watch(openRequest, (request) => {
  if (!request || request.conversationId !== props.conversationId) return
  selection.value = request
  form.value = { ...defaultForm, objective: request.objective }
  showCreate.value = true
})

const goal = computed(() => goalStore.activeGoal() ?? goalStore.goals[0])
const prog = computed(
  () => goalStore.progress[goal.value?.id ?? ''] ?? {
    turn: goal.value?.turn ?? 0,
    detail: goal.value?.detail ?? '',
    inputTokens: goal.value?.inputTokens ?? 0,
    outputTokens: goal.value?.outputTokens ?? 0,
  },
)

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
const statusLabel = computed(() => {
  switch (goal.value?.status) {
    case 'active': return '进行中'
    case 'paused': return '已暂停'
    case 'awaiting_review': return '待验收'
    case 'blocked': return '受阻待介入'
    case 'completed': return '已达成'
    case 'cancelled': return '已终止'
    case 'failed': return '执行失败'
    default: return goal.value?.status ?? ''
  }
})

watch(() => props.conversationId, (id) => {
  showCreate.value = false
  selection.value = null
  form.value = { ...defaultForm }
  void goalStore.selectConversation(id).catch((error: unknown) => {
    if (id === props.conversationId) {
      message.error(error instanceof Error ? error.message : '加载目标失败')
    }
  })
}, { immediate: true })

async function create() {
  const options = selection.value
  const { objective, criterion, maxTurns, maxTokens, maxDurationMin } = form.value
  if (creating.value || !canCreate.value || !options || !maxTurns || !maxTokens || !maxDurationMin) return
  creating.value = true
  try {
    await goalStore.start({
      conversationId: options.conversationId,
      presetId: options.presetId,
      approvalMode: options.approvalMode,
      modelRef: options.modelRef,
      objective: objective.trim(),
      criterion: criterion.trim(),
      maxTurns,
      maxTokens,
      maxDurationMin,
    })
    if (selection.value === options) {
      showCreate.value = false
      form.value = { ...defaultForm }
    }
  } catch (error: unknown) {
    message.error(error instanceof Error ? error.message : '创建目标失败，请稍后重试')
  } finally {
    creating.value = false
  }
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
</script>

<style scoped>
.goal-panel {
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
.goal-actions { display: flex; gap: var(--w-space-1); flex-shrink: 0; }
.goal-review { display: flex; gap: var(--w-space-2); padding: var(--w-space-2) var(--w-space-3); }
.goal-review strong { white-space: nowrap; }
.goal-budget { display: grid; grid-template-columns: repeat(3, minmax(0, 1fr)); gap: var(--w-space-2); }
.selected-mode { margin: 0 0 var(--w-space-3); color: var(--w-color-text-2); }
.create-footer { display: flex; justify-content: flex-end; gap: var(--w-space-2); }
</style>
