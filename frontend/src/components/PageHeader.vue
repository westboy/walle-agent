/* PageHeader：统一页头（标题 + 描述 + 操作区）。
 * 所有功能页共用此结构，替代各页自行拼装的 header（工程契约 §3.3 组件规范）。 */
<template>
  <header class="page-header">
    <div class="page-header-text">
      <h1 class="page-title">{{ title }}</h1>
      <p v-if="description" class="page-desc">{{ description }}</p>
    </div>
    <div v-if="$slots.actions" class="page-actions">
      <slot name="actions" />
    </div>
  </header>
</template>

<script setup lang="ts">
defineProps<{ title: string; description?: string }>()
</script>

<style scoped>
.page-header {
  display: flex; align-items: center; justify-content: space-between;
  gap: var(--w-space-4);
  min-height: var(--w-page-header-height);
  padding: 6px var(--w-space-6);
  border-bottom: 1px solid var(--w-color-border);
  background: transparent;
}
.page-header-text { min-width: 0; }
.page-title { font-size: 14px; font-weight: 600; line-height: 1.3; }
.page-desc { color: var(--w-color-text-3); font-size: var(--w-font-size-sm); margin-top: 2px; }
.page-actions { display: flex; align-items: center; gap: var(--w-space-2); flex-shrink: 0; }
</style>
