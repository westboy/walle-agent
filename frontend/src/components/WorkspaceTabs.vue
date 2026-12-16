<template>
  <div class="workspace-tabs">
    <div ref="tabStripEl" class="tab-strip" role="tablist" aria-label="工作区标签">
      <div v-for="(tab, index) in tabs" :key="tab.id" class="tab-wrap" :class="{ active: tab.id === activeTabId }">
        <button
          type="button"
          role="tab"
          class="workspace-tab"
          :aria-selected="tab.id === activeTabId"
          aria-controls="chat-workspace-panel"
          :tabindex="tab.id === activeTabId ? 0 : -1"
          :title="tabTitle(tab)"
          @click="workspaceStore.setActiveTab(tab.id)"
          @keydown.left.prevent="moveTab(index, -1)"
          @keydown.right.prevent="moveTab(index, 1)"
          @keydown.home.prevent="focusTab(0)"
          @keydown.end.prevent="focusTab(tabs.length - 1)"
          @keydown.delete.prevent="closeTab(tab.id)"
        >
          <Icon :name="tabIcon(tab)" class="tab-icon" aria-hidden="true" />
          <span class="tab-label">{{ tabLabel(tab) }}</span>
        </button>
        <button type="button" class="tab-close" :aria-label="`关闭标签：${tabLabel(tab)}`" @click="closeTab(tab.id)">
          <Icon name="close" aria-hidden="true" />
        </button>
      </div>
    </div>

    <n-dropdown trigger="click" :options="addOptions" @select="addTab">
      <button ref="addTabEl" type="button" class="workspace-action" title="添加工作区标签" aria-label="添加工作区标签">
        <Icon name="plus" aria-hidden="true" />
      </button>
    </n-dropdown>
    <button v-if="!narrow" type="button" class="workspace-action" :title="workspaceStore.state.maximized ? '还原工作区' : '最大化工作区'"
      :aria-label="workspaceStore.state.maximized ? '还原工作区' : '最大化工作区'" @click="workspaceStore.state.maximized = !workspaceStore.state.maximized">
      <Icon :name="workspaceStore.state.maximized ? 'restore' : 'maximize'" aria-hidden="true" />
    </button>
    <button type="button" class="workspace-action" title="折叠工作区" aria-label="折叠工作区" @click="emit('close')">
      <Icon name="close" aria-hidden="true" />
    </button>
  </div>
</template>

<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import { useWorkspaceStore, type WorkspaceTab } from '@/stores/workspace'
import { useFileStore } from '@/stores/file'
import { documentPresentation } from '@/composables/messageOutputs'
import Icon from './Icon.vue'

defineProps<{ narrow?: boolean }>()
const emit = defineEmits<{ (e: 'close'): void }>()
const workspaceStore = useWorkspaceStore()
const fileStore = useFileStore()
const tabs = computed(() => workspaceStore.tabs)
const activeTabId = computed(() => workspaceStore.activeTab?.id)
const tabStripEl = ref<HTMLElement>()
const addTabEl = ref<HTMLButtonElement>()

watch([activeTabId, tabStripEl], () => {
  tabStripEl.value?.querySelector('.tab-wrap.active')?.scrollIntoView({ block: 'nearest', inline: 'nearest' })
}, { flush: 'post' })

const addOptions = computed(() => {
  const options = [
    { label: '文件', key: 'file' },
    ...(fileStore.isAdditionalRoot ? [] : [{ label: '当前工作区变更', key: 'diff' }]),
    { label: '产物', key: 'artifact' },
  ]
  options.push({ label: '上下文', key: 'context' })
  return options
})

function tabIcon(tab: WorkspaceTab): string {
  switch (tab.kind) {
    case 'file': return documentPresentation(tab.path).icon
    case 'artifact': return documentPresentation(tab.title ?? '', tab.type).icon
    case 'run': return 'activity'
    case 'evidence': return 'target'
    case 'diff': return 'git'
    case 'context': return 'layers'
  }
}

function tabLabel(tab: WorkspaceTab): string {
  switch (tab.kind) {
    case 'file': return tab.path.split('/').filter(Boolean).pop() ?? '文件'
    case 'artifact': return tab.title || (tab.version == null ? '产物' : `产物 v${tab.version}`)
    case 'run': return `执行 ${tab.runId.slice(0, 6)}`
    case 'evidence': return '目标证据'
    case 'diff': {
      if (!tab.runId) return '当前工作区变更'
      const round = workspaceStore.reviewTurns.find(item => item.id === tab.runId)
      return round ? `变更 · 第 ${round.turn} 轮` : '变更 · 本轮'
    }
    case 'context': return '上下文'
  }
}

function tabTitle(tab: WorkspaceTab): string {
  if ((tab.kind === 'file' || tab.kind === 'diff') && tab.path) return tab.path
  if (tab.kind === 'artifact' && tab.title) return tab.version == null ? tab.title : `${tab.title} · v${tab.version}`
  if (tab.kind === 'run') return tab.runId
  if (tab.kind === 'evidence') return tab.evidence.summary || '目标证据'
  return tabLabel(tab)
}

function addTab(key: string): void {
  if (key === 'file') workspaceStore.openFile('')
  else if (key === 'diff') workspaceStore.openDiff()
  else if (key === 'artifact') workspaceStore.openArtifact('')
  else if (key === 'context') workspaceStore.openContext()
}

function moveTab(index: number, delta: number): void {
  void focusTab((index + delta + tabs.value.length) % tabs.value.length)
}

async function focusTab(index: number): Promise<void> {
  const tab = tabs.value[index]
  if (!tab) return
  workspaceStore.setActiveTab(tab.id)
  await nextTick()
  tabStripEl.value?.querySelector<HTMLButtonElement>('[role="tab"][aria-selected="true"]')?.focus()
}

async function closeTab(id: string): Promise<void> {
  workspaceStore.closeTab(id)
  await nextTick()
  const active = tabStripEl.value?.querySelector<HTMLButtonElement>('[role="tab"][aria-selected="true"]')
  if (active) active.focus()
  else addTabEl.value?.focus()
}
</script>

<style scoped>
.workspace-tabs, .tab-strip, .tab-wrap, .workspace-tab {
  display: flex;
  align-items: center;
}

.workspace-tabs {
  min-width: 0;
  gap: var(--w-space-1);
  padding: 0 var(--w-space-2);
}

.tab-strip {
  flex: 1;
  min-width: 0;
  gap: 2px;
  overflow-x: auto;
  scrollbar-width: thin;
}

.tab-wrap {
  flex-shrink: 0;
  border-radius: var(--w-radius-sm);
  color: var(--w-color-text-2);
}

.tab-wrap:hover { background: var(--w-color-surface-2); }
.tab-wrap.active { background: var(--w-color-primary-soft); color: var(--w-color-selected-text); }

.workspace-tab, .tab-close, .workspace-action {
  border: 0;
  border-radius: var(--w-radius-sm);
  background: transparent;
  color: inherit;
  cursor: pointer;
}

.workspace-tab {
  gap: var(--w-space-1);
  min-height: 28px;
  padding: 0 var(--w-space-1) 0 var(--w-space-2);
  font: inherit;
}

.workspace-tab:focus-visible, .tab-close:focus-visible, .workspace-action:focus-visible {
  outline: 1px solid var(--w-color-primary);
  outline-offset: -1px;
}

.tab-icon { font-size: var(--w-font-size); }
.tab-label {
  max-width: 16ch;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-size: var(--w-font-size-sm);
}

.tab-close, .workspace-action {
  display: grid;
  place-items: center;
  padding: 0;
}

.tab-close {
  width: 24px;
  height: 24px;
  margin-right: 2px;
  opacity: .8;
}

.tab-close .w-icon { font-size: 14px; }
.workspace-action {
  width: 26px;
  height: 26px;
  flex-shrink: 0;
  color: var(--w-color-text-2);
}

.workspace-action .w-icon { font-size: var(--w-font-size-lg); }
.tab-close:hover, .workspace-action:hover { background: var(--w-color-surface-2); opacity: 1; }
</style>
