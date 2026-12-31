<template>
  <div class="workspace-tabs">
    <div ref="tabStripEl" class="tab-strip" role="tablist" aria-label="工作区标签" @wheel="onTabStripWheel">
      <div v-for="(tab, index) in tabs" :key="tab.id" class="tab-wrap" :class="{ active: tab.id === activeTabId }">
        <button
          type="button"
          role="tab"
          class="workspace-tab"
          :aria-selected="tab.id === activeTabId"
          aria-controls="chat-workspace-panel"
          :tabindex="tab.id === activeTabId ? 0 : -1"
          :title="tabTitle(tab)"
          @click="selectTab(tab)"
          @keydown.left.prevent="moveTab(index, -1)"
          @keydown.right.prevent="moveTab(index, 1)"
          @keydown.home.prevent="focusTab(0)"
          @keydown.end.prevent="focusTab(tabs.length - 1)"
          @keydown.delete.prevent="closeTab(tab.id)"
        >
          <Icon :name="tabIcon(tab)" class="tab-icon" aria-hidden="true" />
          <span class="tab-label">{{ tabLabel(tab) }}</span>
        </button>
        <button v-if="tab.kind === 'file' && tab.preview && tab.path" type="button" class="tab-pin"
          title="固定当前文件，打开其他文件时保留此标签" :aria-label="`固定标签：${tabTitle(tab)}`" @click="workspaceStore.pinTab(tab.id)">
          <Icon name="pin" aria-hidden="true" />
        </button>
        <button type="button" class="tab-close" :aria-label="`关闭标签：${tabLabel(tab)}`" @click="closeTab(tab.id)">
          <Icon name="close" aria-hidden="true" />
        </button>
      </div>
    </div>

    <n-dropdown trigger="click" :show="addMenuOpen" :options="addOptions" @update:show="addMenuOpen = $event" @select="addTab">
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
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue'
import { useWorkspaceStore, type WorkspaceTab } from '@/stores/workspace'
import { useFileStore } from '@/stores/file'
import { useBrowserStore } from '@/stores/browser'
import { documentPresentation } from '@/composables/messageOutputs'
import Icon from './Icon.vue'

defineProps<{ narrow?: boolean }>()
const emit = defineEmits<{ (e: 'close'): void }>()
const workspaceStore = useWorkspaceStore()
const fileStore = useFileStore()
const browserStore = useBrowserStore()
const tabs = computed(() => workspaceStore.tabs)
const activeTabId = computed(() => workspaceStore.activeTab?.id)
const tabStripEl = ref<HTMLElement>()
const addTabEl = ref<HTMLButtonElement>()
const addMenuOpen = ref(false)
const ADD_MENU_OCCLUDER = 'workspace-tabs:add-menu'

watch(addMenuOpen, (open) => {
  browserStore.setSurfaceOccluded(ADD_MENU_OCCLUDER, open)
})

onBeforeUnmount(() => {
  browserStore.setSurfaceOccluded(ADD_MENU_OCCLUDER, false)
})

watch([activeTabId, tabStripEl], () => {
  tabStripEl.value?.querySelector('.tab-wrap.active')?.scrollIntoView({ block: 'nearest', inline: 'nearest' })
}, { flush: 'post' })

function onTabStripWheel(event: WheelEvent): void {
  const el = tabStripEl.value
  if (!el || el.scrollWidth <= el.clientWidth || Math.abs(event.deltaX) > Math.abs(event.deltaY)) return
  const atStart = event.deltaY < 0 && el.scrollLeft <= 0
  const atEnd = event.deltaY > 0 && Math.ceil(el.scrollLeft + el.clientWidth) >= el.scrollWidth
  if (atStart || atEnd) return
  event.preventDefault()
  el.scrollLeft += event.deltaY
}

const addOptions = computed(() => {
  const options = [
    { label: '文件', key: 'file' },
    ...(fileStore.isAdditionalRoot ? [] : [{ label: '当前工作区变更', key: 'diff' }]),
    { label: '产物', key: 'artifact' },
  ]
  options.push({ label: '上下文', key: 'context' })
  options.push({ label: '新建网页', key: 'browser' })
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
    case 'browser': return 'globe'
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
    case 'browser': return tab.title || '新标签页'
  }
}

function tabTitle(tab: WorkspaceTab): string {
  if ((tab.kind === 'file' || tab.kind === 'diff') && tab.path) return tab.path
  if (tab.kind === 'artifact' && tab.title) return tab.version == null ? tab.title : `${tab.title} · v${tab.version}`
  if (tab.kind === 'run') return tab.runId
  if (tab.kind === 'evidence') return tab.evidence.summary || '目标证据'
  if (tab.kind === 'browser') return tab.url || tabLabel(tab)
  return tabLabel(tab)
}

function addTab(key: string): void {
  if (key === 'file') workspaceStore.openFileBrowser()
  else if (key === 'diff') workspaceStore.openDiff()
  else if (key === 'artifact') workspaceStore.openArtifact('')
  else if (key === 'context') workspaceStore.openContext()
  else if (key === 'browser') workspaceStore.newBrowserTab()
}

function moveTab(index: number, delta: number): void {
  void focusTab((index + delta + tabs.value.length) % tabs.value.length)
}

async function selectTab(tab: WorkspaceTab): Promise<void> {
  if (tab.kind === 'browser' && tab.browserTabId) {
    const activated = await browserStore.activateTab(tab.browserTabId)
    if (!activated) return
  }
  workspaceStore.setActiveTab(tab.id)
}

async function focusTab(index: number): Promise<void> {
  const tab = tabs.value[index]
  if (!tab) return
  await selectTab(tab)
  await nextTick()
  tabStripEl.value?.querySelector<HTMLButtonElement>('[role="tab"][aria-selected="true"]')?.focus()
}

async function closeTab(id: string): Promise<void> {
  const tab = workspaceStore.tabs.find((entry) => entry.id === id)
  if (tab?.kind === 'browser' && tab.browserTabId) await browserStore.closeTab(tab.browserTabId)
  else workspaceStore.closeTab(id)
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
  height: var(--w-page-header-height);
  gap: var(--w-space-1);
  padding: 0 var(--w-space-2);
  background: var(--w-color-surface);
}

.tab-strip {
  flex: 1;
  min-width: 0;
  gap: 2px;
  overflow-x: auto;
  scrollbar-width: thin;
  scrollbar-color: transparent transparent;
}

.tab-strip:is(:hover, :focus-within) { scrollbar-color: var(--w-scrollbar-thumb) transparent; }

@media (forced-colors: none) {
  @supports selector(::-webkit-scrollbar) {
    .tab-strip {
      scrollbar-width: auto;
      scrollbar-color: auto;
    }

    .tab-strip::-webkit-scrollbar { height: var(--w-scrollbar-size); }
    .tab-strip::-webkit-scrollbar-track { background: transparent; }
    .tab-strip::-webkit-scrollbar-button { display: none; width: 0; height: 0; }
    .tab-strip::-webkit-scrollbar-thumb {
      min-width: 32px;
      border-radius: 999px;
      background: transparent;
    }
    .tab-strip:hover::-webkit-scrollbar-thumb,
    .tab-strip:focus-within::-webkit-scrollbar-thumb { background: var(--w-scrollbar-thumb); }
    .tab-strip::-webkit-scrollbar-thumb:hover,
    .tab-strip::-webkit-scrollbar-thumb:active { background: var(--w-scrollbar-thumb-hover); }
  }
}

@media (forced-colors: active) {
  .tab-strip { scrollbar-width: auto; scrollbar-color: auto; }
  .tab-strip::-webkit-scrollbar { height: var(--w-scrollbar-size); }
  .tab-strip::-webkit-scrollbar-track { background: Canvas; }
  .tab-strip::-webkit-scrollbar-thumb { background: ButtonText; }
}

.tab-wrap {
  position: relative;
  flex-shrink: 0;
  height: 32px;
  border-radius: var(--w-radius-sm);
  color: var(--w-color-text-2);
  transition: background-color 120ms ease, color 120ms ease;
}

.tab-wrap::after {
  content: '';
  position: absolute;
  right: 6px;
  bottom: 0;
  left: 6px;
  height: 2px;
  border-radius: 999px;
  background: transparent;
}

.tab-wrap:hover { background: var(--w-workspace-hover-bg); color: var(--w-color-text); }
.tab-wrap.active { background: var(--w-workspace-active-bg); color: var(--w-color-selected-text); }
.tab-wrap.active::after { background: var(--w-color-primary); }

.workspace-tab, .tab-close, .tab-pin, .workspace-action {
  border: 0;
  border-radius: var(--w-radius-sm);
  background: transparent;
  color: inherit;
  cursor: pointer;
}

.workspace-tab {
  gap: var(--w-space-1);
  min-height: 32px;
  padding: 0 var(--w-space-1) 0 var(--w-space-2);
  font: inherit;
  font-size: var(--w-font-size-sm);
}

.workspace-tab:focus-visible, .tab-close:focus-visible, .tab-pin:focus-visible, .workspace-action:focus-visible {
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

.tab-close, .tab-pin, .workspace-action {
  display: grid;
  place-items: center;
  padding: 0;
}

.tab-close, .tab-pin {
  width: 24px;
  height: 24px;
  opacity: .72;
}

.tab-close { margin-right: 2px; }
.tab-close .w-icon { font-size: 14px; }
.tab-pin .w-icon { font-size: 13px; }
.workspace-action {
  width: 28px;
  height: 28px;
  flex-shrink: 0;
  color: var(--w-color-text-2);
}

.workspace-action .w-icon { font-size: var(--w-font-size-lg); }
.tab-close:hover, .tab-pin:hover, .workspace-action:hover { background: var(--w-workspace-hover-bg); color: var(--w-color-text); opacity: 1; }
</style>
