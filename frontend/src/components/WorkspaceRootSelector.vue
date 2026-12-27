<template>
  <div class="root-selector">
    <NDropdown
      trigger="click"
      placement="bottom-start"
      :show="menuOpen"
      :options="menuOptions"
      :render-label="renderLabel"
      @update:show="menuOpen = $event"
      @select="onSelect"
    >
      <button
        type="button"
        class="root-trigger"
        :disabled="loading || !currentRoot"
        :aria-label="triggerLabel"
        aria-haspopup="menu"
        :aria-expanded="menuOpen"
        @keydown.down.stop.prevent="menuOpen = true"
        @keydown.tab="menuOpen = false"
      >
        <Icon name="folder" class="root-icon" aria-hidden="true" />
        <span class="root-name">{{ currentRootTitle }}</span>
        <span v-if="readOnly" class="readonly-badge">只读</span>
        <Icon name="chevron-down" class="root-chevron" aria-hidden="true" />
      </button>
    </NDropdown>
    <NDropdown
      trigger="click"
      placement="bottom-end"
      :show="actionsMenuOpen"
      :options="actionOptions"
      :render-label="renderActionLabel"
      @update:show="actionsMenuOpen = $event"
      @select="onActionSelect"
    >
      <button
        type="button"
        class="root-actions"
        :disabled="loading"
        title="目录操作"
        aria-label="目录操作"
        aria-haspopup="menu"
        :aria-expanded="actionsMenuOpen"
        @keydown.down.stop.prevent="actionsMenuOpen = true"
        @keydown.tab="actionsMenuOpen = false"
      >
        <Icon name="dots" aria-hidden="true" />
      </button>
    </NDropdown>
  </div>
</template>

<script setup lang="ts">
import { computed, h, ref, type VNodeChild } from 'vue'
import { NDropdown, type DropdownDividerOption, type DropdownOption } from 'naive-ui'
import type { WorkspaceRootDTO } from '@/api'
import Icon from './Icon.vue'
import WorkspaceRootMenuItem from './WorkspaceRootMenuItem.vue'

const props = defineProps<{ roots: WorkspaceRootDTO[]; modelValue: string; loading?: boolean }>()
const emit = defineEmits<{
  (e: 'update:modelValue', value: string): void
  (e: 'add'): void
  (e: 'revoke', rootID: string): void
  (e: 'refresh'): void
  (e: 'copy-path', path: string): void
}>()
const menuOpen = ref(false)
const actionsMenuOpen = ref(false)
const currentRoot = computed(() => props.roots.find((root) => root.id === props.modelValue))
const readOnly = computed(() => !!currentRoot.value && currentRoot.value.kind !== 'primary')
const currentRootTitle = computed(() => currentRoot.value ? rootTitle(currentRoot.value) : '工作目录')
const triggerLabel = computed(() => `当前目录：${currentRootTitle.value}${readOnly.value ? '（只读）' : ''}，打开目录菜单`)
const menuOptions = computed<DropdownOption[]>(() => props.roots.map((root) => ({
  key: `root:${root.id}`,
  label: rootTitle(root),
})))
const actionOptions = computed<Array<DropdownOption | DropdownDividerOption>>(() => {
  const options: Array<DropdownOption | DropdownDividerOption> = [
    { key: 'refresh', label: '刷新文件' },
    { key: 'copy-path', label: '复制目录路径' },
    { key: 'add', label: '添加只读目录' },
  ]
  if (readOnly.value) {
    options.push(
      { key: 'actions-divider', type: 'divider' },
      { key: 'revoke', label: '移除只读目录' },
    )
  }
  return options
})

function directoryName(path: string): string {
  const normalized = path.replace(/[\\/]+$/, '')
  return normalized.split(/[\\/]/).filter(Boolean).pop() || path
}

function rootTitle(root: WorkspaceRootDTO): string {
  return root.kind === 'primary' ? directoryName(root.path) : root.displayName || directoryName(root.path)
}

function renderLabel(option: DropdownOption): VNodeChild {
  const root = props.roots.find((item) => `root:${item.id}` === option.key)
  if (!root) return typeof option.label === 'string' ? option.label : ''
  return h(WorkspaceRootMenuItem, {
    title: rootTitle(root),
    icon: root.kind === 'primary' ? 'folder' : 'folder-open',
    readOnly: root.kind !== 'primary',
    primary: root.kind === 'primary',
    selected: root.id === props.modelValue,
  })
}

function renderActionLabel(option: DropdownOption): VNodeChild {
  if (option.key === 'refresh') return h(WorkspaceRootMenuItem, { title: '刷新文件', icon: 'refresh', compact: true })
  if (option.key === 'copy-path') return h(WorkspaceRootMenuItem, { title: '复制目录路径', icon: 'copy', compact: true })
  if (option.key === 'add') return h(WorkspaceRootMenuItem, { title: '添加只读目录', icon: 'folder-plus', compact: true })
  if (option.key === 'revoke') return h(WorkspaceRootMenuItem, { title: '移除只读目录', icon: 'trash', danger: true, compact: true })
  return typeof option.label === 'string' ? option.label : ''
}

function onSelect(key: string | number): void {
  menuOpen.value = false
  if (typeof key === 'string' && key.startsWith('root:')) {
    emit('update:modelValue', key.slice('root:'.length))
  }
}

function onActionSelect(key: string | number): void {
  actionsMenuOpen.value = false
  if (key === 'refresh') emit('refresh')
  else if (key === 'copy-path' && currentRoot.value) emit('copy-path', currentRoot.value.path)
  else if (key === 'add') emit('add')
  else if (key === 'revoke') emit('revoke', props.modelValue)
}
</script>

<style scoped>
.root-selector {
  display: flex;
  flex: 1;
  align-items: center;
  min-width: 0;
  gap: 2px;
}

.root-trigger {
  display: flex;
  flex: 1;
  align-items: center;
  min-width: 0;
  height: 28px;
  gap: var(--w-space-1);
  padding: 0 var(--w-space-1);
  border: 0;
  border-radius: var(--w-radius-sm);
  background: transparent;
  color: var(--w-color-text-2);
  cursor: pointer;
  font: inherit;
  font-size: var(--w-font-size-sm);
}

.root-trigger:hover {
  background: var(--w-workspace-hover-bg);
  color: var(--w-color-text);
}

.root-trigger:disabled {
  opacity: .5;
  cursor: default;
}

.root-trigger:focus-visible,
.root-actions:focus-visible {
  outline: 1px solid var(--w-color-primary);
  outline-offset: -1px;
}

.root-icon {
  flex: none;
  color: var(--w-color-text-3);
  font-size: var(--w-font-size-lg);
}

.root-name {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.readonly-badge {
  flex: none;
  padding: 0 4px;
  border-radius: var(--w-radius-sm);
  background: var(--w-color-surface-2);
  color: var(--w-color-text-3);
  font-size: var(--w-font-size-xs);
  line-height: 16px;
}

.root-chevron {
  flex: none;
  color: var(--w-color-text-3);
  font-size: var(--w-font-size-xs);
}

.root-actions {
  display: grid;
  flex: none;
  place-items: center;
  width: 26px;
  height: 26px;
  padding: 0;
  border: 0;
  border-radius: var(--w-radius-sm);
  background: transparent;
  color: var(--w-color-text-2);
  cursor: pointer;
}

.root-actions:hover {
  background: var(--w-workspace-hover-bg);
  color: var(--w-color-text);
}

.root-actions:disabled {
  opacity: .5;
  cursor: default;
}

.root-actions .w-icon {
  font-size: var(--w-font-size-lg);
}
</style>
