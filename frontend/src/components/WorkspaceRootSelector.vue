<template>
  <div class="root-selector">
    <select :value="modelValue" :disabled="loading" aria-label="选择工作区根" @change="onChange">
      <option v-for="root in roots" :key="root.id" :value="root.id">
        {{ root.kind === 'primary' ? '主工作区' : `${root.displayName}（只读）` }}
      </option>
    </select>
    <button type="button" :disabled="loading" @click="emit('add')">添加目录</button>
    <button v-if="readOnly" type="button" :disabled="loading" @click="emit('revoke', modelValue)">撤销</button>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import type { WorkspaceRootDTO } from '@/api'

const props = defineProps<{ roots: WorkspaceRootDTO[]; modelValue: string; loading?: boolean }>()
const emit = defineEmits<{
  (e: 'update:modelValue', value: string): void
  (e: 'add'): void
  (e: 'revoke', rootID: string): void
}>()
const readOnly = computed(() => props.modelValue !== 'primary')

function onChange(event: Event): void {
  emit('update:modelValue', (event.target as HTMLSelectElement).value)
}
</script>

<style scoped>
.root-selector {
  display: flex;
  align-items: center;
  gap: var(--w-space-1);
  padding: 0 var(--w-space-2) var(--w-space-1);
}
.root-selector select {
  flex: 1;
  min-width: 0;
  border: 1px solid var(--w-color-border);
  border-radius: var(--w-radius-sm);
  background: var(--w-color-surface-1);
  color: var(--w-color-text-1);
  font: inherit;
  font-size: var(--w-font-size-sm);
}
.root-selector button {
  border: 0;
  background: transparent;
  color: var(--w-color-text-2);
  cursor: pointer;
  font: inherit;
  font-size: var(--w-font-size-sm);
}
.root-selector button:disabled { opacity: .5; cursor: default; }
</style>
