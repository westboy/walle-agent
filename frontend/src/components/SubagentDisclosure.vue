<template>
  <section class="subagent-disclosure">
    <button
      type="button"
      class="subagent-trigger"
      :aria-expanded="expanded"
      :aria-controls="panelId"
      @click="expanded = !expanded"
    >
      <Icon name="git" class="subagent-icon" />
      <span class="subagent-title">执行子任务</span>
      <span v-if="subagent.brief" class="subagent-target" :title="subagent.brief">{{ subagent.brief }}</span>
      <span class="subagent-state" :class="subagent.status">{{ statusLabel }}</span>
      <Icon :name="expanded ? 'chevron-down' : 'chevron-right'" class="subagent-chevron" />
    </button>
    <div v-if="expanded" :id="panelId" class="subagent-content">
      <p v-if="displaySummary">{{ displaySummary }}</p>
      <p v-else class="subagent-empty">{{ subagent.status === 'failed' ? '子任务未完成，可查看执行详情。' : subagent.status === 'unknown' ? '运行已结束，但未收到该子任务的结果。' : '这次子任务没有可查看的摘要。' }}</p>
      <n-button size="tiny" secondary @click="viewDetails">查看执行详情</n-button>
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed, ref, useId } from 'vue'
import { useConversationStore, type SubagentState } from '@/stores/conversation'
import { cleanSubagentDisplaySummary, subagentStatusLabel } from '@/composables/taskOverview'
import Icon from './Icon.vue'

const props = defineProps<{ subagent: SubagentState; conversationId: string }>()
const panelId = useId()
const expanded = ref(false)
const store = useConversationStore()
const statusLabel = computed(() => subagentStatusLabel(props.subagent.status))
const displaySummary = computed(() => props.subagent.summary ? cleanSubagentDisplaySummary(props.subagent.summary) : '')

function viewDetails(): void {
  store.openSubagentDetail(props.conversationId, props.subagent)
}
</script>

<style scoped>
.subagent-disclosure { min-width: 0; }
.subagent-trigger {
  display: flex;
  align-items: center;
  gap: var(--w-space-2);
  width: 100%;
  min-height: 32px;
  padding: var(--w-space-1) 0;
  border: 0;
  border-radius: var(--w-radius-sm);
  background: transparent;
  color: var(--w-color-text-2);
  font: inherit;
  text-align: left;
  cursor: pointer;
}
.subagent-trigger:focus-visible { outline: 1px solid var(--w-color-primary); outline-offset: 2px; }
.subagent-icon { flex-shrink: 0; font-size: 16px; }
.subagent-title { flex-shrink: 0; font-size: var(--w-font-size); font-weight: 500; }
.subagent-target { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; color: var(--w-color-text-3); font-size: var(--w-font-size-sm); font-weight: 400; }
.subagent-state { flex-shrink: 0; margin-inline-start: auto; font-size: var(--w-font-size-sm); }
.subagent-state.running { color: var(--w-color-info-text); }
.subagent-state.done { color: var(--w-color-success-text); }
.subagent-state.failed { color: var(--w-color-warning-text); }
.subagent-state.unknown { color: var(--w-color-warning-text); }
.subagent-chevron { margin-left: auto; flex-shrink: 0; font-size: 14px; }
.subagent-content { margin: var(--w-space-1) 0 var(--w-space-2) 24px; color: var(--w-color-text-2); font-size: var(--w-font-size-sm); line-height: 1.6; }
.subagent-content p { margin: 0 0 var(--w-space-1); white-space: pre-wrap; overflow-wrap: anywhere; }
.subagent-content .n-button { margin-top: var(--w-space-1); }
.subagent-empty { color: var(--w-color-text-3); }
</style>
