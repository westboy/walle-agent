<template>
  <div v-if="goal" class="goal-panel">
    <div class="goal-main">
      <n-tag size="small" :bordered="false" :type="statusType">{{ statusLabel }}</n-tag>
      <span class="goal-objective" :title="goal.objective">{{ goal.objective }}</span>
      <span class="goal-stats">
        第 {{ prog.turn }} 轮 · {{ prog.inputTokens + prog.outputTokens }} tokens
      </span>
      <span v-if="prog.detail" class="goal-detail">{{ prog.detail }}</span>
    </div>
    <div class="goal-actions">
      <n-button v-if="goal.status === 'active'" size="tiny" @click="pause">暂停</n-button>
      <n-button v-else size="tiny" type="primary" @click="resume">继续</n-button>
      <n-button size="tiny" quaternary type="error" @click="cancel">终止</n-button>
    </div>
  </div>

  <!-- 创建入口已移至 Composer 快捷操作行（设定目标 chip，经 useGoalCreate 触发同一弹窗） -->

  <n-modal v-model:show="showCreate" preset="card" style="width: 520px" title="设定目标">
    <n-form label-placement="top">
      <n-form-item label="目标">
        <n-input v-model:value="form.objective" type="textarea" :autosize="{ minRows: 2, maxRows: 6 }" placeholder="要达成什么，如：把 README 翻译成英文并保持格式" />
      </n-form-item>
      <n-form-item label="完成标准（可选，用于校验是否达成）">
        <n-input v-model:value="form.criterion" placeholder="如：README.en.md 存在且格式与原文件一致" />
      </n-form-item>
      <n-form-item label="最大轮次（预算保护）">
        <n-input-number v-model:value="form.maxTurns" :min="1" :max="50" />
      </n-form-item>
    </n-form>
    <template #footer>
      <div class="create-footer">
        <n-button size="small" @click="showCreate = false">取消</n-button>
        <n-button size="small" type="primary" :loading="creating" @click="create">开始执行</n-button>
      </div>
    </template>
  </n-modal>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useMessage } from 'naive-ui'
import { useGoalStore } from '@/stores/goal'
import { useGoalCreate } from '@/composables/useGoalCreate'

const props = defineProps<{ conversationId: string | null }>()
const goalStore = useGoalStore()
const message = useMessage()
const { openRequest } = useGoalCreate()

const showCreate = ref(false)
const creating = ref(false)
const form = ref({ objective: '', criterion: '', maxTurns: 10 })

// Composer 快捷操作经 useGoalCreate 触发同一创建弹窗
watch(openRequest, () => {
  showCreate.value = true
})

const goal = computed(() => goalStore.activeGoal())
const prog = computed(
  () => goalStore.progress[goal.value?.id ?? ''] ?? { turn: goal.value?.turn ?? 0, status: '', detail: '', inputTokens: goal.value?.inputTokens ?? 0, outputTokens: goal.value?.outputTokens ?? 0 },
)

const statusType = computed(() => {
  switch (goal.value?.status) {
    case 'active': return 'info'
    case 'paused': return 'warning'
    case 'blocked': return 'error'
    case 'completed': return 'success'
    default: return 'default'
  }
})
const statusLabel = computed(() => {
  switch (goal.value?.status) {
    case 'active': return '进行中'
    case 'paused': return '已暂停'
    case 'blocked': return '受阻待介入'
    case 'completed': return '已达成'
    default: return goal.value?.status ?? ''
  }
})

watch(() => props.conversationId, (id) => {
  goalStore.activeConversationId.value = id
  if (id) void goalStore.load(id)
}, { immediate: true })

async function create() {
  if (!props.conversationId || !form.value.objective.trim()) return
  creating.value = true
  try {
    await goalStore.start(props.conversationId, form.value.objective.trim(), form.value.criterion.trim(), form.value.maxTurns)
    showCreate.value = false
    form.value = { objective: '', criterion: '', maxTurns: 10 }
  } catch (e: any) {
    message.error(e?.message ?? '创建目标失败，请稍后重试')
  } finally {
    creating.value = false
  }
}

async function pause() { if (goal.value) await goalStore.pause(goal.value.id) }
async function resume() { if (goal.value) await goalStore.resume(goal.value.id) }
async function cancel() { if (goal.value) await goalStore.cancel(goal.value.id) }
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
.create-footer { display: flex; justify-content: flex-end; gap: var(--w-space-2); }
</style>
