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
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useMessage } from 'naive-ui'
import { useGoalStore } from '@/stores/goal'

const props = defineProps<{ conversationId: string | null }>()
const goalStore = useGoalStore()
const message = useMessage()

const acting = ref(false)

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
  void goalStore.selectConversation(id).catch((error: unknown) => {
    if (id === props.conversationId) {
      message.error(error instanceof Error ? error.message : '加载目标失败')
    }
  })
}, { immediate: true })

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
</style>
