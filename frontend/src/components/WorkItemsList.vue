<template>
  <ul v-if="items.length" class="work-items" :class="{ 'is-compact': compact }">
    <li v-for="item in items" :key="item.id" class="work-item" :data-status="item.status">
      <Icon :name="statusIcon(item)" class="work-item-icon" />
      <div class="work-item-body">
        <strong>{{ item.subject }}</strong>
        <p v-if="description(item)">{{ description(item) }}</p>
      </div>
      <span v-if="!compact || item.status !== 'completed'" class="work-item-status">{{ statusLabel(item) }}</span>
    </li>
  </ul>
  <p v-else class="work-items-empty">{{ emptyLabel }}</p>
</template>

<script setup lang="ts">
import type { RunWorkItemDTO } from '@/api'
import Icon from './Icon.vue'

type WorkItem = RunWorkItemDTO
const props = withDefaults(defineProps<{ items: WorkItem[]; emptyLabel?: string; compact?: boolean; showActiveForm?: boolean }>(), {
  emptyLabel: '暂无工作项',
  compact: false,
  showActiveForm: true,
})

function statusLabel(item: WorkItem): string {
  if (item.status === 'completed') return '已完成'
  if (item.status === 'in_progress') return '进行中'
  if (item.status === 'failed') return '失败'
  if (item.status === 'skipped') return '已跳过'
  return '待处理'
}

function statusIcon(item: WorkItem): string {
  if (item.status === 'completed') return 'check'
  if (item.status === 'in_progress') return 'play'
  if (item.status === 'failed') return 'alert'
  if (item.status === 'skipped') return 'chevron-right'
  return 'clock'
}

function description(item: WorkItem): string {
  if (props.showActiveForm && item.status === 'in_progress' && item.activeForm && item.activeForm !== item.subject) return item.activeForm
  return item.description === item.subject ? '' : item.description
}
</script>

<style scoped>
.work-items { margin: 0; padding: 0; list-style: none; }
.work-item {
  display: grid;
  grid-template-columns: auto minmax(0, 1fr) auto;
  gap: var(--w-space-2);
  align-items: start;
  padding: var(--w-space-2) var(--w-space-3);
  font-size: var(--w-font-size-sm);
}
.work-item + .work-item { border-top: 1px solid var(--w-color-border); }
.work-item-icon { margin-top: var(--w-space-1); color: var(--w-color-text-2); }
.work-item-body { overflow-wrap: anywhere; }
.work-item-body p { margin: 0; color: var(--w-color-text-2); }
.work-item-status, .work-items-empty { color: var(--w-color-text-2); font-size: var(--w-font-size-sm); }
.work-item-status { white-space: nowrap; }
.work-items-empty { margin: 0; padding: var(--w-space-3); }
.work-item[data-status='in_progress'] :is(.work-item-icon, .work-item-status) { color: var(--w-color-primary); }
.work-item[data-status='completed'] .work-item-icon { color: var(--w-color-success); }
.work-item[data-status='failed'] :is(.work-item-icon, .work-item-status) { color: var(--w-color-danger); }
.work-items.is-compact { padding: var(--w-space-1) 0; }
.work-items.is-compact .work-item { grid-template-columns: auto minmax(0, 1fr) auto; gap: var(--w-space-2); padding: var(--w-space-1) var(--w-space-3); }
.work-items.is-compact .work-item + .work-item { border-top: 0; }
.work-items.is-compact .work-item-icon { width: 14px; height: 14px; margin-top: 1px; padding: 2px; border: 1px solid currentColor; border-radius: 50%; }
.work-items.is-compact .work-item-status { color: var(--w-color-text-3); font-size: var(--w-font-size-xs); }
.work-items.is-compact .work-item-body strong { color: var(--w-color-text-2); font-weight: 400; }
.work-items.is-compact .work-item-body p { color: var(--w-color-text-3); font-size: var(--w-font-size-xs); }
.work-items.is-compact .work-item[data-status='completed'] .work-item-body strong { color: var(--w-color-text-3); }
</style>
