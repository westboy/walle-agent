<template>
  <Teleport to="body">
    <div
      v-if="open"
      ref="rootEl"
      class="code-editor-context-menu"
      role="menu"
      aria-label="编辑器操作"
      :style="{ left: `${x}px`, top: `${y}px` }"
      @contextmenu.prevent
      @mousedown.prevent
    >
      <button type="button" role="menuitem" class="context-menu-item" @click="choose('add')">
        <Icon name="chat-plus" class="context-menu-icon" />
        <span>添加到对话</span>
      </button>
      <button type="button" role="menuitem" class="context-menu-item" @click="choose('copy')">
        <Icon name="copy" class="context-menu-icon" />
        <span>复制</span>
        <kbd>{{ copyShortcut }}</kbd>
      </button>
      <button type="button" role="menuitem" class="context-menu-item" @click="choose('select-all')">
        <Icon name="select-all" class="context-menu-icon" />
        <span>全选</span>
        <kbd>{{ selectAllShortcut }}</kbd>
      </button>
      <p v-if="error" class="context-menu-error" role="alert">{{ error }}</p>
    </div>
  </Teleport>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import Icon from './Icon.vue'

const props = defineProps<{
  open: boolean
  x: number
  y: number
  error?: string
}>()
const emit = defineEmits<{
  (e: 'add'): void
  (e: 'copy'): void
  (e: 'select-all'): void
  (e: 'close'): void
}>()

const rootEl = ref<HTMLElement>()
const isMac = computed(() => typeof navigator !== 'undefined' && /Mac|iPhone|iPad/i.test(navigator.userAgent))
const copyShortcut = computed(() => isMac.value ? '⌘C' : 'Ctrl+C')
const selectAllShortcut = computed(() => isMac.value ? '⌘A' : 'Ctrl+A')

function menuItems(): HTMLButtonElement[] {
  return Array.from(rootEl.value?.querySelectorAll<HTMLButtonElement>('button[role="menuitem"]:not(:disabled)') ?? [])
}

function focusItem(index: number): void {
  const items = menuItems()
  if (!items.length) return
  items[(index + items.length) % items.length]?.focus()
}

function onOutsideMouseDown(event: MouseEvent): void {
  if (!rootEl.value?.contains(event.target as Node)) emit('close')
}

function onKeydown(event: KeyboardEvent): void {
  if (event.key === 'Escape' || event.key === 'Tab') {
    event.preventDefault()
    emit('close')
    return
  }
  const items = menuItems()
  const current = items.indexOf(document.activeElement as HTMLButtonElement)
  if (event.key === 'ArrowDown') {
    event.preventDefault()
    focusItem(current + 1)
  } else if (event.key === 'ArrowUp') {
    event.preventDefault()
    focusItem(current - 1)
  } else if (event.key === 'Home') {
    event.preventDefault()
    focusItem(0)
  } else if (event.key === 'End') {
    event.preventDefault()
    focusItem(items.length - 1)
  }
}

function addListeners(): void {
  document.addEventListener('mousedown', onOutsideMouseDown, true)
  document.addEventListener('keydown', onKeydown, true)
}

function removeListeners(): void {
  document.removeEventListener('mousedown', onOutsideMouseDown, true)
  document.removeEventListener('keydown', onKeydown, true)
}

watch(() => props.open, (open) => {
  removeListeners()
  if (!open) return
  addListeners()
}, { immediate: true })

onBeforeUnmount(removeListeners)

function choose(action: 'add' | 'copy' | 'select-all'): void {
  if (action === 'add') emit('add')
  else if (action === 'copy') emit('copy')
  else emit('select-all')
}
</script>

<style scoped>
.code-editor-context-menu {
  position: fixed;
  z-index: 3000;
  display: grid;
  gap: 2px;
  width: 196px;
  max-width: calc(100vw - 16px);
  padding: var(--w-space-1);
  background: var(--w-color-surface);
  border: 1px solid var(--w-color-border);
  border-radius: var(--w-radius-md);
  box-shadow: var(--w-shadow-pop);
  color: var(--w-color-text);
  font-family: var(--w-font-family);
  font-size: var(--w-font-size-menu);
}
.context-menu-item {
  display: flex;
  align-items: center;
  gap: var(--w-space-2);
  width: 100%;
  min-height: 32px;
  padding: var(--w-space-1) var(--w-space-2);
  border: 0;
  border-radius: var(--w-radius-sm);
  background: transparent;
  color: var(--w-color-text-2);
  font: inherit;
  text-align: left;
  cursor: pointer;
}
.context-menu-item:hover,
.context-menu-item:focus-visible {
  background: var(--w-color-surface-2);
  color: var(--w-color-text);
  outline: none;
}
.context-menu-item:focus-visible { box-shadow: inset 0 0 0 1px var(--w-color-primary); }
.context-menu-icon { width: var(--w-icon-size); height: var(--w-icon-size); color: var(--w-color-primary); }
.context-menu-item kbd {
  margin-left: auto;
  color: var(--w-color-text-3);
  font-family: var(--w-font-mono);
  font-size: var(--w-font-size-xs);
}
.context-menu-error {
  margin: var(--w-space-1) var(--w-space-2) 0;
  color: var(--w-color-danger-text);
  font-size: var(--w-font-size-xs);
  line-height: var(--w-line-height);
}
</style>
