<template>
  <header class="chat-header" :class="{ 'has-workspace': workspaceVisible, 'is-narrow': narrow }">
    <div class="chat-context">
      <div class="chat-breadcrumb" aria-label="对话所属项目">
        <span class="project-name" :title="projectName">{{ projectName }}</span>
        <span class="breadcrumb-divider" aria-hidden="true">›</span>
        <h1 class="conversation-title" :title="conversationTitle">{{ conversationTitle }}</h1>
      </div>

      <div class="chat-controls">
        <span
          v-if="conversationId"
          class="chat-status"
          :class="[`is-${statusType || 'default'}`, { 'is-active': statusActive }]"
          role="status"
          :title="statusLabel || '就绪'"
        >
          <span class="chat-status-dot" aria-hidden="true"></span>
          <span class="chat-status-label">{{ statusLabel || '就绪' }}</span>
        </span>
        <n-dropdown
          trigger="click"
          placement="bottom-end"
          :show="directoryMenuOpen"
          :options="directoryOptions"
          :render-icon="renderDirectoryIcon"
          @update:show="directoryMenuOpen = $event"
          @select="selectDirectoryAction"
        >
          <button
            type="button"
            class="directory"
            :disabled="!directoryPath"
            :title="directoryPath ? directoryTooltip : '未绑定工作目录'"
            :aria-label="directoryPath ? `${directoryLabel}，打开目录菜单` : '未绑定工作目录'"
            aria-haspopup="menu"
            :aria-expanded="directoryMenuOpen"
          >
            <Icon name="folder" aria-hidden="true" />
            <Icon name="chevron-down" class="directory-chevron" aria-hidden="true" />
          </button>
        </n-dropdown>
        <TaskSummaryButton v-if="conversationId" :conversation-id="conversationId" />
        <button
          ref="workspaceToggleEl"
          type="button"
          class="workspace-toggle"
          :title="workspaceOpen ? '收起工作区' : '打开工作区'"
          :aria-label="workspaceOpen ? '收起工作区' : '打开工作区'"
          :aria-expanded="workspaceOpen"
          aria-controls="chat-workspace-panel"
          @click="emit('toggle-workspace')"
        >
          <Icon name="columns" aria-hidden="true" />
        </button>
      </div>
    </div>

    <WorkspaceTabs
      v-if="workspaceVisible"
      :narrow="narrow"
      class="workspace-controls"
      @close="emit('toggle-workspace')"
    />
    <div v-if="$slots['full-access']" class="full-access-context">
      <slot name="full-access" />
    </div>
  </header>
</template>

<script setup lang="ts">
import { computed, h, ref, watch } from 'vue'
import { useMessage } from 'naive-ui'
import { FileService, System, type WorkspaceExternalAppsDTO } from '@/api'
import {
  copyDirectoryPath,
  directoryMenuOptions,
  executeDirectoryMenuAction,
  isDirectoryMenuAction,
  openDirectoryTarget,
  type DirectoryMenuOption,
  type DirectoryPlatform,
} from '@/composables/directoryMenu'
import Icon from './Icon.vue'
import TaskSummaryButton from './TaskSummaryButton.vue'
import WorkspaceTabs from './WorkspaceTabs.vue'

const props = defineProps<{
  projectName: string
  conversationTitle: string
  directoryLabel: string
  directoryTooltip: string
  directoryPath: string
  conversationId: string | null
  statusLabel?: string
  statusType?: 'info' | 'warning' | 'error' | 'success' | 'default'
  statusActive?: boolean
  workspaceOpen: boolean
  workspaceVisible: boolean
  narrow: boolean
}>()
const emit = defineEmits<{ (e: 'toggle-workspace'): void }>()
const message = useMessage()
const workspaceToggleEl = ref<HTMLButtonElement>()
const directoryMenuOpen = ref(false)
const externalApps = ref<WorkspaceExternalAppsDTO | null>(null)
let externalAppsRequest = 0
const platform: DirectoryPlatform = System.IsWindows() ? 'windows' : System.IsMac() ? 'mac' : System.IsLinux() ? 'linux' : 'other'
const directoryOptions = computed(() => directoryMenuOptions(platform, !!props.directoryPath, externalApps.value))

watch(() => props.conversationId, () => {
  directoryMenuOpen.value = false
  externalApps.value = null
  externalAppsRequest += 1
})
watch(directoryMenuOpen, async (open) => {
  if (!open || !props.conversationId || !props.directoryPath) return
  const request = ++externalAppsRequest
  try {
    const apps = await FileService.GetWorkspaceExternalApps(props.conversationId)
    if (request === externalAppsRequest) externalApps.value = apps ?? { editor: '', terminal: '' }
  } catch (cause: unknown) {
    if (request !== externalAppsRequest) return
    externalApps.value = { editor: '', terminal: '' }
    message.error(cause instanceof Error ? cause.message : '读取系统默认应用失败')
  }
})

function renderDirectoryIcon(option: DirectoryMenuOption) {
  return h(Icon, { name: option.icon ?? 'dots' })
}

async function selectDirectoryAction(key: string | number): Promise<void> {
  if (!isDirectoryMenuAction(key)) return
  directoryMenuOpen.value = false
  try {
    await executeDirectoryMenuAction(key, props.conversationId ?? '', props.directoryPath, {
      openTarget: openDirectoryTarget,
      writeClipboard: copyDirectoryPath,
    })
    if (key === 'copy_path') message.success('路径已复制')
  } catch (cause: unknown) {
    message.error(cause instanceof Error ? cause.message : String(cause))
  }
}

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

.chat-context, .chat-breadcrumb, .chat-controls, .directory, .chat-status {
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

.project-name, .conversation-title {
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

.directory, .chat-status {
  gap: var(--w-space-1);
  min-height: 26px;
  padding: 0 var(--w-space-1);
  border: 0;
  border-radius: var(--w-radius-sm);
  background: transparent;
  color: var(--w-color-text-2);
  font: inherit;
  font-size: var(--w-font-size-sm);
  white-space: nowrap;
}
.chat-status {
  --status-tone: var(--w-color-text-3);
  padding-inline: var(--w-space-2);
  border-radius: 999px;
  background: color-mix(in srgb, var(--status-tone) 10%, var(--w-color-surface));
  color: color-mix(in srgb, var(--status-tone) 65%, var(--w-color-text));
  font-weight: var(--w-font-weight-medium);
}
.chat-status.is-info { --status-tone: var(--w-color-info); }
.chat-status.is-warning { --status-tone: var(--w-color-warning); }
.chat-status.is-error { --status-tone: var(--w-color-danger); }
.chat-status.is-success { --status-tone: var(--w-color-success); }
.directory { padding-inline: var(--w-space-2); cursor: pointer; }
.directory:hover:not(:disabled), .directory[aria-expanded='true'] {
  background: var(--w-color-surface-2);
  color: var(--w-color-text);
}
.directory:focus-visible { outline: 1px solid var(--w-color-primary); }
.directory:disabled { cursor: default; opacity: 0.55; }
.directory-chevron { color: var(--w-color-text-3); font-size: var(--w-font-size-xs); }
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
.chat-status-dot {
  width: 6px;
  height: 6px;
  flex-shrink: 0;
  border-radius: 50%;
  background: var(--status-tone);
}

@media (prefers-reduced-motion: no-preference) {
  .chat-status.is-active .chat-status-dot { animation: chat-status-pulse 1.2s ease-in-out infinite; }
}

@keyframes chat-status-pulse {
  0%, 100% { opacity: 1; }
  50% { opacity: 0.35; }
}

.directory > .w-icon:first-child { font-size: var(--w-font-size-lg); }
.directory .directory-chevron { font-size: var(--w-font-size-xs); }
.is-narrow .chat-context { gap: var(--w-space-2); padding: 0 var(--w-space-3); }
.is-narrow .chat-breadcrumb { gap: var(--w-space-1); }

.workspace-controls { border-left: 1px solid var(--w-color-border); }
.full-access-context {
  grid-column: 1 / -1;
  min-width: 0;
  padding: var(--w-space-1) var(--w-space-4);
  border-top: 1px solid var(--w-color-border);
}
</style>
