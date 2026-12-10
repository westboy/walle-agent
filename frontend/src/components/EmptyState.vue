/* EmptyState：统一空态（图标 + 标题 + 说明 + 可选操作）。
 * 替代各页散落的 empty-hint 文本；默认插槽承载富文本说明（如代码路径）。 */
<template>
  <div class="empty-state">
    <div class="empty-icon"><Icon :name="icon" /></div>
    <p class="empty-title">{{ title }}</p>
    <p v-if="description" class="empty-desc">{{ description }}</p>
    <div v-if="$slots.default" class="empty-extra"><slot /></div>
  </div>
</template>

<script setup lang="ts">
import Icon from './Icon.vue'

withDefaults(defineProps<{ icon?: string; title: string; description?: string }>(), { icon: 'file' })
</script>

<style scoped>
.empty-state {
  display: flex; flex-direction: column; align-items: center; justify-content: center;
  gap: var(--w-space-2); text-align: center;
  padding: var(--w-space-8) var(--w-space-6);
}
.empty-icon {
  width: 40px; height: 40px; border-radius: var(--w-radius-md);
  background: var(--w-color-surface-2); color: var(--w-color-text-3);
  display: grid; place-items: center; font-size: 20px;
  margin-bottom: var(--w-space-1);
}
.empty-title { font-size: var(--w-font-size); font-weight: 500; color: var(--w-color-text-2); }
.empty-desc { font-size: var(--w-font-size-sm); color: var(--w-color-text-3); max-width: 420px; line-height: var(--w-line-height); }
.empty-extra { margin-top: var(--w-space-2); color: var(--w-color-text-3); font-size: var(--w-font-size-sm); line-height: var(--w-line-height); }
.empty-extra :deep(code) {
  background: var(--w-color-surface-2); padding: 1px 6px;
  border-radius: var(--w-radius-sm); font-family: var(--w-font-mono);
}
</style>
