<template>
  <div class="message-status" :data-state="state">
    <span class="status-icon">
      <Icon :name="icon" />
    </span>
    <span class="status-title">{{ title }}</span>
    <span v-if="elapsedLabel && state !== 'running'" class="status-time">{{ elapsedLabel }}</span>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import Icon from './Icon.vue'

const props = defineProps<{
  state: 'running' | 'done' | 'error' | 'cancelled'
  elapsedLabel?: string
  thinkingOnly?: boolean
  runningTitle?: string
}>()

const title = computed(() => {
  if (props.state === 'running') return props.runningTitle || (props.thinkingOnly ? '正在思考…' : '正在处理…')
  return { done: '已完成', error: '执行失败', cancelled: '已停止' }[props.state]
})
const icon = computed(() => ({
  running: 'activity', done: 'check', error: 'alert', cancelled: 'square',
}[props.state]))
</script>

<style scoped>
.message-status {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: var(--w-space-1) var(--w-space-2);
  width: 100%;
  min-height: 24px;
  margin-bottom: var(--w-space-1);
  color: var(--w-color-text-2);
  font-size: var(--w-font-size);
}
.message-status:not([data-state='running']) {
  padding-bottom: var(--w-space-1);
  border-bottom: 1px solid var(--w-color-border);
}
.status-icon {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 20px;
  height: 20px;
  flex-shrink: 0;
}
.status-icon .w-icon { font-size: 14px; }
.message-status[data-state='running'] .status-icon { color: var(--w-color-info); }
.message-status[data-state='done'] .status-icon { color: var(--w-color-success); }
.message-status[data-state='error'] .status-icon { color: var(--w-color-danger); }
.status-title { font-weight: 600; }
.status-time { font-size: var(--w-font-size-sm); font-variant-numeric: tabular-nums; white-space: nowrap; }
</style>
