<template>
  <header class="chat-header" :class="{ 'has-workspace': workspaceVisible, 'is-narrow': narrow, 'is-maximized': maximized, 'has-full-access': !!$slots['full-access'] }">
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
        <slot name="full-access" />
        <div class="directory-split">
          <button
            type="button"
            class="directory directory-primary"
            :disabled="!directoryPath || directoryOpening"
            :title="directoryPrimaryTitle"
            :aria-label="directoryPrimaryTooltip"
            @click="openDirectoryPrimary"
          >
            <img
              v-if="directoryEditorIcon"
              class="directory-editor-icon"
              :src="directoryEditorIcon"
              alt=""
              draggable="false"
            />
            <Icon v-else name="code" aria-hidden="true" />
          </button>
          <n-dropdown
            v-if="directoryOptions.length"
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
              class="directory directory-more"
              :disabled="!directoryPath || directoryOpening"
              :title="directoryPath ? '更多项目操作' : '未绑定工作目录'"
              :aria-label="directoryPath ? '更多项目操作' : '未绑定工作目录'"
              aria-haspopup="menu"
              :aria-expanded="directoryMenuOpen"
              @keydown.down.stop.prevent="directoryMenuOpen = true"
              @keydown.tab="directoryMenuOpen = false"
            >
              <Icon name="chevron-down" class="directory-chevron" aria-hidden="true" />
            </button>
          </n-dropdown>
        </div>
        <span v-if="conversationId" class="chat-controls-divider" aria-hidden="true"></span>
        <TaskSummaryButton v-if="conversationId" :conversation-id="conversationId" />
        <button
          type="button"
          class="browser-toggle"
          :class="{ active: browserOpen }"
          title="打开浏览器"
          aria-label="打开浏览器"
          :aria-expanded="browserOpen"
          aria-controls="chat-workspace-panel"
          @click="emit('open-browser')"
        >
          <Icon name="globe" aria-hidden="true" />
        </button>
        <WorkspaceToggleButton
          ref="workspaceToggleEl"
          :open="workspaceOpen"
          @toggle="emit('toggle-workspace')"
        />
      </div>
    </div>

    <span v-if="workspaceVisible && !narrow && !maximized" class="workspace-resizer-spacer" aria-hidden="true"></span>
    <WorkspaceTabs
      v-if="workspaceVisible"
      :narrow="narrow"
      class="workspace-controls"
      @close="emit('toggle-workspace')"
    />
  </header>
</template>

<script setup lang="ts">
import { computed, h, onBeforeUnmount, ref, watch, type VNodeChild } from 'vue'
import { useMessage } from 'naive-ui'
import { FileService, System, type WorkspaceExternalAppsDTO } from '@/api'
import { useBrowserStore } from '@/stores/browser'
import { cleanUserFacingError } from '@/composables/taskPresentation'
import {
  copyDirectoryPath,
  directoryMenuIcon,
  directoryMenuOptions,
  executeDirectoryMenuAction,
  isDirectoryMenuAction,
  openDirectoryCodeEditor,
  openDirectoryTarget,
  type DirectoryMenuOption,
  type DirectoryPlatform,
} from '@/composables/directoryMenu'
import Icon from './Icon.vue'
import TaskSummaryButton from './TaskSummaryButton.vue'
import WorkspaceToggleButton from './WorkspaceToggleButton.vue'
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
  browserOpen?: boolean
  narrow: boolean
  maximized?: boolean
}>()
const emit = defineEmits<{ (e: 'toggle-workspace'): void; (e: 'open-browser'): void }>()
const message = useMessage()
const browserStore = useBrowserStore()
const workspaceToggleEl = ref<{ focus: () => void }>()
const directoryOpening = ref(false)
const directoryMenuOpen = ref(false)
const DIRECTORY_MENU_OCCLUDER = 'chat-header:directory-menu'
const externalApps = ref<WorkspaceExternalAppsDTO | null>(null)
let externalAppsRequest = 0
let externalAppsPending: Promise<WorkspaceExternalAppsDTO | null> | null = null
let externalAppsError: unknown = null
const platform: DirectoryPlatform = System.IsWindows() ? 'windows' : System.IsMac() ? 'mac' : System.IsLinux() ? 'linux' : 'other'
const directoryOptions = computed(() => directoryMenuOptions(platform, !!props.directoryPath, externalApps.value))
const directoryEditor = computed(() => externalApps.value?.codeEditor ?? null)
const directoryEditorIcon = computed(() => directoryEditor.value?.icon?.trim() ?? '')
const directoryPrimaryTooltip = computed(() => {
  if (!props.directoryPath) return '未绑定工作目录'
  const editor = directoryEditor.value
  if (editor?.label) return `用 ${editor.label} 打开${editor.language ? `（${editor.language} 项目推荐）` : ''}`
  if (externalApps.value?.editor) return `用 ${externalApps.value.editor} 打开`
  return externalApps.value ? '未找到可用的代码编辑器' : '打开代码编辑器'
})
const directoryPrimaryTitle = computed(() => (
  props.directoryTooltip ? `${directoryPrimaryTooltip.value}\n${props.directoryTooltip}` : directoryPrimaryTooltip.value
))

watch(
  () => [props.conversationId, props.directoryPath] as const,
  () => {
    directoryOpening.value = false
    directoryMenuOpen.value = false
    externalApps.value = null
    externalAppsPending = null
    externalAppsError = null
    externalAppsRequest += 1
    if (props.conversationId && props.directoryPath) void loadExternalApps()
  },
  { immediate: true },
)

watch(directoryMenuOpen, (open) => {
  browserStore.setSurfaceOccluded(DIRECTORY_MENU_OCCLUDER, open)
  if (open && !externalApps.value) void loadExternalApps()
})

onBeforeUnmount(() => {
  browserStore.setSurfaceOccluded(DIRECTORY_MENU_OCCLUDER, false)
})

function loadExternalApps(): Promise<WorkspaceExternalAppsDTO | null> {
  const conversationId = props.conversationId
  if (!conversationId || !props.directoryPath) return Promise.resolve(null)
  if (externalAppsPending) return externalAppsPending
  const request = ++externalAppsRequest
  const pending = (async () => {
    try {
      const apps = await FileService.GetWorkspaceExternalApps(conversationId)
      const resolved = apps ?? { editor: '', terminal: '', codeEditor: null }
      if (request !== externalAppsRequest || conversationId !== props.conversationId) return null
      externalApps.value = resolved
      externalAppsError = null
      return resolved
    } catch (cause: unknown) {
      if (request !== externalAppsRequest || conversationId !== props.conversationId) return null
      externalAppsError = cause
      return null
    }
  })()
  externalAppsPending = pending
  void pending.finally(() => {
    if (externalAppsPending === pending) externalAppsPending = null
  })
  return pending
}

async function openDirectoryPrimary(): Promise<void> {
  const conversationId = props.conversationId
  if (!conversationId || !props.directoryPath || directoryOpening.value) return
  directoryMenuOpen.value = false
  directoryOpening.value = true
  try {
    const apps = externalApps.value ?? await loadExternalApps()
    if (conversationId !== props.conversationId) return
    if (!apps) {
      message.error(cleanUserFacingError(externalAppsError, '读取系统默认应用失败'))
      return
    }
    const editor = apps.codeEditor
    if (editor?.id?.trim()) {
      await openDirectoryCodeEditor(conversationId, editor.id)
    } else if (apps.editor?.trim()) {
      await openDirectoryTarget(conversationId, 'editor')
    } else {
      message.error('未找到可用的代码编辑器')
    }
  } catch (cause: unknown) {
    message.error(cleanUserFacingError(cause, '打开代码编辑器失败'))
  } finally {
    directoryOpening.value = false
  }
}

function renderDirectoryIcon(option: DirectoryMenuOption): VNodeChild {
  const icon = directoryMenuIcon(option)
  if (icon.image) {
    return h('img', {
      class: 'directory-menu-icon-image',
      src: icon.image,
      alt: '',
      draggable: 'false',
    })
  }
  return h(Icon, { name: icon.name })
}

async function selectDirectoryAction(key: string | number): Promise<void> {
  if (!isDirectoryMenuAction(key)) return
  directoryMenuOpen.value = false
  const conversationId = props.conversationId
  if (!conversationId || !props.directoryPath) return
  try {
    await executeDirectoryMenuAction(key, conversationId, props.directoryPath, {
      openTarget: openDirectoryTarget,
      openCodeEditor: openDirectoryCodeEditor,
      writeClipboard: copyDirectoryPath,
    })
    if (key === 'copy_path') message.success('路径已复制')
  } catch (cause: unknown) {
    message.error(cleanUserFacingError(cause, '打开项目失败'))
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

.chat-header.has-workspace:not(.is-maximized) {
  grid-template-columns: minmax(0, 1fr) var(--workspace-resizer-width) var(--workspace-width);
}

.chat-header.has-workspace.is-narrow {
  grid-template-columns: minmax(0, 44%) minmax(0, 1fr);
}

.chat-header.has-workspace.is-maximized { grid-template-columns: minmax(0, 1fr); }
.chat-header.is-maximized .chat-context { display: none; }
.workspace-resizer-spacer { position: relative; min-width: 0; }
.workspace-resizer-spacer::before {
  content: '';
  position: absolute;
  inset-block: 0;
  left: 50%;
  border-left: 1px solid var(--w-color-border);
  transform: translateX(-50%);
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

.chat-controls-divider {
  width: 1px;
  height: 16px;
  flex-shrink: 0;
  background: var(--w-color-border);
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
.directory-split {
  display: inline-flex;
  align-items: center;
  flex-shrink: 0;
  overflow: hidden;
  border: 1px solid var(--w-color-border);
  border-radius: var(--w-radius-sm);
  background: var(--w-color-surface-2);
}
.directory-split:has(.directory:hover:not(:disabled)),
.directory-split:has(.directory-more[aria-expanded='true']) {
  border-color: color-mix(in srgb, var(--w-color-primary) 28%, var(--w-color-border));
  background: var(--w-color-primary-soft);
}
.directory { padding-inline: var(--w-space-2); cursor: pointer; background: transparent; }
.directory-primary { border-radius: var(--w-radius-sm) 0 0 var(--w-radius-sm); padding-right: var(--w-space-1); }
.directory-more {
  width: 22px;
  justify-content: center;
  padding: 0;
  border-left: 1px solid var(--w-color-border);
  border-radius: 0 var(--w-radius-sm) var(--w-radius-sm) 0;
}
.directory:hover:not(:disabled), .directory-more[aria-expanded='true'] {
  background: color-mix(in srgb, var(--w-color-primary) 8%, transparent);
  color: var(--w-color-text);
}
.directory:focus-visible { outline: 1px solid var(--w-color-primary); outline-offset: -2px; }
.directory:disabled { cursor: default; opacity: 0.55; }
.directory-chevron { color: var(--w-color-text-3); font-size: var(--w-font-size-xs); }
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

.directory-editor-icon {
  width: 18px;
  height: 18px;
  flex-shrink: 0;
  object-fit: contain;
  border-radius: 3px;
  pointer-events: none;
}
.directory-menu-icon-image {
  display: block;
  width: 18px;
  height: 18px;
  object-fit: contain;
  border-radius: 3px;
}
.directory-primary > .w-icon:first-child { font-size: var(--w-font-size-lg); }
.is-narrow .chat-context { gap: var(--w-space-2); padding: 0 var(--w-space-3); }
.is-narrow .chat-breadcrumb { gap: var(--w-space-1); }

.workspace-controls { min-width: 0; }
.browser-toggle {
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
.browser-toggle:hover, .browser-toggle.active { background: var(--w-color-surface-2); color: var(--w-color-text); }
.browser-toggle:focus-visible { outline: 1px solid var(--w-color-primary); }
.browser-toggle .w-icon { width: 16px; height: 16px; }
.chat-header.has-full-access.is-narrow .chat-controls { gap: var(--w-space-1); }
.chat-header.has-workspace.is-narrow.has-full-access .chat-controls > .chat-status:not(.full-access-status) { display: none; }

.chat-controls :deep(.full-access-status) {
  --status-tone: var(--w-color-warning);
  display: inline-flex;
  align-items: center;
  gap: var(--w-space-1);
  min-height: 26px;
  padding: 0 var(--w-space-1) 0 var(--w-space-2);
  border: 1px solid color-mix(in srgb, var(--status-tone) 26%, var(--w-color-surface));
  border-radius: 999px;
  background: color-mix(in srgb, var(--status-tone) 10%, var(--w-color-surface));
  color: var(--w-color-warning-text);
  font-size: var(--w-font-size-sm);
  font-weight: var(--w-font-weight-medium);
  white-space: nowrap;
}
.chat-controls :deep(.full-access-icon) {
  color: var(--w-color-warning);
  font-size: 13px;
}
.chat-controls :deep(.full-access-revoke) {
  min-height: 22px;
  padding: 0 var(--w-space-1);
  border: 0;
  border-left: 1px solid color-mix(in srgb, var(--status-tone) 24%, var(--w-color-surface));
  border-radius: 0;
  background: transparent;
  color: var(--w-color-text-3);
  font: inherit;
  font-size: var(--w-font-size-xs);
  cursor: pointer;
  transition: color 0.15s ease, background-color 0.15s ease;
}
.chat-controls :deep(.full-access-revoke:hover:not(:disabled)) {
  border-radius: var(--w-radius-sm);
  background: color-mix(in srgb, var(--w-color-danger) 10%, transparent);
  color: var(--w-color-danger-text);
}
.chat-controls :deep(.full-access-revoke:focus-visible) {
  outline: 1px solid var(--w-color-primary);
  outline-offset: 1px;
}
.chat-controls :deep(.full-access-revoke:disabled) {
  cursor: wait;
  opacity: 0.55;
}
</style>
