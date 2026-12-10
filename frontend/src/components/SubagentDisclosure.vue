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
      <p v-if="subagent.summary">{{ subagent.summary }}</p>
      <p v-else class="subagent-empty">这次子任务没有可查看的摘要。</p>
      <button type="button" class="subagent-link" @click="emit('view-run', subagent.childRunId)">查看子任务详情</button>
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed, ref, useId } from 'vue'
import type { SubagentState } from '@/stores/conversation'
import Icon from './Icon.vue'

const props = defineProps<{ subagent: SubagentState }>()
const emit = defineEmits<{ (e: 'view-run', runId: string): void }>()
const panelId = useId()
const expanded = ref(false)
const statusLabel = computed(() => props.subagent.status === 'done' ? '已完成' : '运行中')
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
.subagent-state.running { color: var(--w-color-info); }
.subagent-state.done { color: var(--w-color-success); }
.subagent-chevron { margin-left: auto; flex-shrink: 0; font-size: 14px; }
.subagent-content { margin: var(--w-space-1) 0 var(--w-space-2) 24px; color: var(--w-color-text-2); font-size: var(--w-font-size-sm); line-height: 1.6; }
.subagent-content p { margin: 0 0 var(--w-space-1); white-space: pre-wrap; overflow-wrap: anywhere; }
.subagent-empty { color: var(--w-color-text-3); }
.subagent-link { min-height: 24px; padding: 0; border: 0; background: transparent; color: var(--w-color-primary); font: inherit; font-size: var(--w-font-size-sm); cursor: pointer; }
.subagent-link:focus-visible { outline: 1px solid var(--w-color-primary); outline-offset: 2px; }
</style>
