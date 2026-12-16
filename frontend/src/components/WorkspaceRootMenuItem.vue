<template>
  <div class="root-menu-item" :class="{ 'is-danger': danger, 'is-compact': compact }">
    <Icon :name="icon ?? 'folder'" class="menu-icon" aria-hidden="true" />
    <div class="menu-copy">
      <div class="menu-title">
        <span class="menu-name">{{ title }}</span>
        <span v-if="readOnly" class="readonly-badge">只读</span>
        <span v-else-if="primary" class="primary-badge">主工作区</span>
      </div>
    </div>
    <Icon v-if="selected" name="check" class="menu-check" aria-hidden="true" />
  </div>
</template>

<script setup lang="ts">
import Icon from './Icon.vue'

defineProps<{
  title: string
  icon?: string
  readOnly?: boolean
  primary?: boolean
  selected?: boolean
  danger?: boolean
  compact?: boolean
}>()
</script>

<style scoped>
.root-menu-item {
  display: flex;
  align-items: center;
  gap: var(--w-space-2);
  min-inline-size: 180px;
  max-inline-size: min(280px, calc(100vw - 32px));
}

.root-menu-item.is-compact {
  min-inline-size: 160px;
}

.menu-icon {
  flex: none;
  color: var(--w-color-text-3);
  font-size: var(--w-font-size-lg);
}

.menu-copy {
  display: flex;
  flex: 1;
  min-inline-size: 0;
  flex-direction: column;
  gap: 2px;
}

.menu-title {
  display: flex;
  align-items: center;
  min-inline-size: 0;
  gap: var(--w-space-1);
}

.menu-name {
  overflow: hidden;
  color: var(--w-color-text);
  font-size: var(--w-font-size-sm);
  text-overflow: ellipsis;
  white-space: nowrap;
}

.readonly-badge,
.primary-badge {
  flex: none;
  padding: 0 4px;
  border-radius: var(--w-radius-sm);
  font-size: var(--w-font-size-xs);
  line-height: 16px;
}

.readonly-badge {
  background: var(--w-color-surface-2);
  color: var(--w-color-text-3);
}

.primary-badge {
  background: var(--w-color-primary-soft);
  color: var(--w-color-selected-text);
}

.menu-check {
  flex: none;
  color: var(--w-color-primary);
  font-size: var(--w-font-size);
}

.root-menu-item.is-danger .menu-icon,
.root-menu-item.is-danger .menu-name {
  color: var(--w-color-danger-text);
}
</style>
