/* WorkspaceToggleButton：对话页头与新对话空态共用的右侧工作区开关。 */
<template>
  <button
    ref="buttonEl"
    type="button"
    class="workspace-toggle"
    :title="open ? '收起工作区' : '打开工作区'"
    :aria-label="open ? '收起工作区' : '打开工作区'"
    :aria-expanded="open"
    aria-controls="chat-workspace-panel"
    @click="emit('toggle')"
  >
    <Icon name="columns" aria-hidden="true" />
  </button>
</template>

<script setup lang="ts">
import { ref } from 'vue'
import Icon from './Icon.vue'

defineProps<{ open: boolean }>()
const emit = defineEmits<{ (e: 'toggle'): void }>()
const buttonEl = ref<HTMLButtonElement>()

defineExpose({ focus: () => buttonEl.value?.focus() })
</script>

<style scoped>
.workspace-toggle {
  width: 28px;
  height: 28px;
  display: grid;
  place-items: center;
  padding: 0;
  border: 0;
  border-radius: var(--w-radius-sm);
  background: transparent;
  color: var(--w-color-text-2);
  font: inherit;
  cursor: pointer;
}
.workspace-toggle:hover, .workspace-toggle[aria-expanded='true'] {
  background: var(--w-color-surface-2);
  color: var(--w-color-text);
}
.workspace-toggle:focus-visible { outline: 1px solid var(--w-color-primary); }
.workspace-toggle .w-icon { width: 16px; height: 16px; }
</style>
