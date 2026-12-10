<template>
  <header class="chat-header" :class="{ 'has-workspace': workspaceVisible, 'is-narrow': narrow }">
    <div class="chat-context">
      <div class="chat-breadcrumb" aria-label="对话所属项目">
        <span class="project-name" :title="projectName">{{ projectName }}</span>
        <span class="breadcrumb-divider" aria-hidden="true">›</span>
        <h1 class="conversation-title" :title="conversationTitle">{{ conversationTitle }}</h1>
      </div>

      <div class="chat-controls">
        <n-tag v-if="statusLabel" size="small" :bordered="false" :type="statusType">
          {{ statusLabel }}
        </n-tag>
        <span class="directory" :title="directoryTooltip">
          <Icon name="folder" aria-hidden="true" />
          <span class="directory-name">{{ directoryLabel }}</span>
        </span>
        <slot name="todos" />
        <button
          v-if="!workspaceVisible"
          ref="workspaceToggleEl"
          type="button"
          class="workspace-toggle"
          :aria-expanded="workspaceOpen"
          aria-controls="chat-workspace-panel"
          :title="workspaceOpen ? '折叠工作区' : '打开工作区'"
          @click="emit('toggle-workspace')"
        >
          <Icon name="columns" aria-hidden="true" />
          <span>工作区</span>
        </button>
      </div>
    </div>

    <WorkspaceTabs
      v-if="workspaceVisible"
      class="workspace-controls"
      :latest-run-id="latestRunId"
      @close="emit('toggle-workspace')"
    />
    <div v-if="$slots['full-access']" class="full-access-context">
      <slot name="full-access" />
    </div>
  </header>
</template>

<script setup lang="ts">
import { ref } from 'vue'
import Icon from './Icon.vue'
import WorkspaceTabs from './WorkspaceTabs.vue'

defineProps<{
  projectName: string
  conversationTitle: string
  directoryLabel: string
  directoryTooltip: string
  statusLabel?: string
  statusType?: 'info' | 'warning' | 'error'
  latestRunId: string | null
  workspaceOpen: boolean
  workspaceVisible: boolean
  narrow: boolean
}>()
const emit = defineEmits<{ (e: 'toggle-workspace'): void }>()
const workspaceToggleEl = ref<HTMLButtonElement>()

function focusWorkspaceToggle(): void {
  workspaceToggleEl.value?.focus()
}

defineExpose({ focusWorkspaceToggle })
</script>

<style scoped>
.chat-header {
  display: grid;
  grid-template-columns: minmax(0, 1fr);
  min-width: 0;
  min-height: var(--w-page-header-height);
  border-bottom: 1px solid var(--w-color-border);
  background: var(--w-color-surface);
}

.chat-header.has-workspace {
  grid-template-columns: minmax(0, 1fr) var(--workspace-width);
}

.chat-header.has-workspace.is-narrow {
  grid-template-columns: minmax(0, 44%) minmax(0, 1fr);
}

.chat-context, .chat-breadcrumb, .chat-controls, .directory, .workspace-toggle {
  display: flex;
  align-items: center;
}

.chat-context {
  min-width: 0;
  justify-content: space-between;
  gap: var(--w-space-3);
  padding: 0 var(--w-space-4);
}

.chat-breadcrumb {
  min-width: 0;
  gap: var(--w-space-2);
  font-size: var(--w-font-size);
}

.project-name, .conversation-title, .directory-name {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.project-name {
  max-width: 14ch;
  color: var(--w-color-text-2);
}

.breadcrumb-divider {
  flex-shrink: 0;
  color: var(--w-color-text-3);
}

.conversation-title {
  margin: 0;
  color: var(--w-color-text);
  font-size: var(--w-font-size);
  font-weight: 600;
}

.chat-controls {
  flex-shrink: 0;
  gap: var(--w-space-2);
  white-space: nowrap;
}

.directory {
  gap: var(--w-space-1);
  color: var(--w-color-text-2);
  font-size: var(--w-font-size-sm);
}

.directory-name { max-width: 12ch; }
.directory .w-icon, .workspace-toggle .w-icon { font-size: var(--w-font-size-lg); }
.is-narrow .directory-name { display: none; }
.is-narrow .chat-context { gap: var(--w-space-2); padding: 0 var(--w-space-3); }
.is-narrow .chat-breadcrumb { gap: var(--w-space-1); }

.workspace-toggle {
  gap: var(--w-space-1);
  min-height: 26px;
  padding: 0 var(--w-space-2);
  border: 0;
  border-radius: var(--w-radius-sm);
  background: transparent;
  color: var(--w-color-text-2);
  font: inherit;
  font-size: var(--w-font-size-sm);
  cursor: pointer;
}

.workspace-toggle:hover, .workspace-toggle[aria-expanded="true"] {
  background: var(--w-color-primary-soft);
  color: var(--w-color-primary);
}

.workspace-toggle:focus-visible { outline: 1px solid var(--w-color-primary); }
.workspace-controls { border-left: 1px solid var(--w-color-border); }
.full-access-context {
  grid-column: 1 / -1;
  min-width: 0;
  padding: var(--w-space-1) var(--w-space-4);
  border-top: 1px solid var(--w-color-border);
}
</style>
