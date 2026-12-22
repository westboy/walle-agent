<template>
  <div class="window-chrome" :class="{ 'is-mac': isMac }">
    <router-link to="/" class="chrome-brand" title="返回对话">
      <WalleLogo />
      <span class="chrome-name">walle</span>
    </router-link>
    <button
      type="button"
      class="sidebar-toggle"
      :title="sidebarToggleLabel"
      :aria-label="sidebarToggleLabel"
      :aria-expanded="sidebarVisible"
      aria-controls="conversation-sidebar"
      @click="toggleSidebar"
    >
      <Icon :name="sidebarVisible ? 'sidebar-collapse' : 'sidebar-expand'" />
    </button>
    <nav class="chrome-menus" aria-label="应用菜单">
      <n-dropdown
        v-for="menu in menus"
        :key="menu.id"
        placement="bottom-start"
        trigger="click"
        size="medium"
        :theme-overrides="menuThemeOverrides"
        :show="openMenu === menu.id"
        :options="menu.items"
        :render-label="renderMenuLabel"
        @update:show="(show) => updateMenu(menu.id, show)"
        @select="selectMenu"
      >
        <button
          type="button"
          class="chrome-menu-button"
          aria-haspopup="menu"
          :aria-expanded="openMenu === menu.id"
          @pointerdown="captureEditableTarget"
          @keydown.down.stop.prevent="openMenu = menu.id"
          @keydown.tab="updateMenu(menu.id, false)"
        >
          {{ menu.label }}
        </button>
      </n-dropdown>
    </nav>
    <div class="chrome-drag" aria-hidden="true"></div>
    <div v-if="!isMac" class="window-controls" role="toolbar" aria-label="窗口控制">
      <button type="button" class="window-button window-minimize" title="最小化" aria-label="最小化" @click="minimise">
        <WindowControlIcon name="minimize" />
      </button>
      <button type="button" class="window-button window-maximize" :title="maximised ? '还原' : '最大化'" :aria-label="maximised ? '还原' : '最大化'" @click="toggleMaximise">
        <WindowControlIcon :name="maximised ? 'restore' : 'maximize'" />
      </button>
      <button type="button" class="window-button window-close" title="关闭" aria-label="关闭" @click="close">
        <WindowControlIcon name="close" />
      </button>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, h, onMounted, onUnmounted, ref, shallowRef } from 'vue'
import { useMessage } from 'naive-ui'
import type { DropdownThemeOverrides } from 'naive-ui/es/dropdown/styles/light.js'
import { Browser, Dialogs, Events, System, Window } from '../api'
import { sidebarVisible, toggleSidebar } from '../composables/useSidebarVisibility'
import {
  aboutHelpText,
  helpMenuItems,
  helpRepositoryUrl,
  shortcutHelpText,
  type HelpMenuItem,
} from '../composables/useHelpMenu'
import {
  editMenuItems,
  executeEditCommand,
  findEditableTarget,
  isEditCommand,
  resolveEditableTarget,
  type EditableTarget,
} from '../composables/useEditMenu'
import { subscribeCodeMirrorEditState } from '../composables/codeMirrorEditBridge'
import Icon from './Icon.vue'
import WindowControlIcon from './WindowControlIcon.vue'
import WalleLogo from './WalleLogo.vue'

// 窗体菜单保留原有排版与文字色，不随内容区可读性调整变化。
const menuThemeOverrides: DropdownThemeOverrides = {
  fontSizeMedium: 'var(--w-font-size-lg)',
  optionTextColor: 'var(--w-color-menu-text)',
  optionTextColorHover: 'var(--w-color-menu-text)',
}

type MenuId = 'file' | 'edit' | 'view' | 'help'
type MenuAction = 'new-conversation' | 'add-project' | 'search' | 'chat' | 'tasks' | 'settings' | 'pending-approvals' | 'full-access-runs'
const props = defineProps<{
  canCreateConversation: boolean
  pendingApprovalCount: number
  hasFullAccessRuns: boolean
  menuActions: Record<MenuAction, () => unknown>
}>()

const message = useMessage()
const isMac = System.IsMac()
const openMenu = ref<MenuId | null>(null)
const lastEditableTarget = shallowRef<EditableTarget | null>(null)
const selectionVersion = ref(0)
const menus = computed(() => {
  void selectionVersion.value
  return [
    {
      id: 'file' as const,
      label: '文件',
      items: [
        { key: 'new-conversation', label: '新建对话', disabled: !props.canCreateConversation },
        { key: 'add-project', label: '添加项目' },
      ],
    },
  {
    id: 'edit' as const,
    label: '编辑',
    items: editMenuItems(isMac, lastEditableTarget.value),
  },
    {
      id: 'view' as const,
      label: '视图',
      items: [
        { key: 'search', label: '搜索' },
        { key: 'chat', label: '对话' },
        { key: 'tasks', label: '自动化' },
        { key: 'settings', label: '设置' },
        ...(props.pendingApprovalCount ? [{ key: 'pending-approvals', label: '待审批（' + props.pendingApprovalCount + '）' }] : []),
        ...(props.hasFullAccessRuns ? [{ key: 'full-access-runs', label: '完全访问权限' }] : []),
      ],
    },
    {
      id: 'help' as const,
      label: '帮助',
      items: helpMenuItems(),
    },
  ]
})

function renderMenuLabel(option: { label?: string; shortcut?: string }) {
  return h('span', {
    class: 'chrome-menu-label',
    style: {
      display: 'flex',
      alignItems: 'center',
      justifyContent: 'space-between',
      gap: '24px',
      width: '100%',
    },
  }, [
    h('span', option.label ?? ''),
    option.shortcut ? h('span', {
      class: 'chrome-menu-shortcut',
      style: { color: 'var(--w-color-menu-text-muted)', whiteSpace: 'nowrap' },
    }, option.shortcut) : null,
  ])
}

function updateMenu(id: MenuId, show: boolean): void {
  if (show) {
    if (id === 'edit' && (!lastEditableTarget.value || !document.contains(lastEditableTarget.value as unknown as Node))) {
      captureEditableTarget()
    }
    openMenu.value = id
  } else if (openMenu.value === id) {
    openMenu.value = null
  }
}

async function runHelpAction(key: HelpMenuItem['key']): Promise<void> {
  if (key === 'help-docs') {
    await Browser.OpenURL(helpRepositoryUrl)
    return
  }
  await Dialogs.Info({
    Title: key === 'help-shortcuts' ? '键盘快捷键' : '关于 walle',
    Message: key === 'help-shortcuts' ? shortcutHelpText(isMac) : aboutHelpText(),
    Buttons: [{ Label: '知道了' }],
  })
}

async function selectMenu(key: string | number): Promise<void> {
  openMenu.value = null
  try {
    if (key === 'help-docs' || key === 'help-shortcuts' || key === 'help-about') {
      await runHelpAction(key)
    } else if (isEditCommand(key)) {
      await executeEditCommand(key, lastEditableTarget.value)
    } else {
      await props.menuActions[key as MenuAction]?.()
    }
  } catch (cause: unknown) {
    message.error(cause instanceof Error ? cause.message : String(cause))
  }
}

function captureEditableTarget(): void {
  const composer = document.querySelector('.composer-input textarea')
  const target = resolveEditableTarget(document.activeElement, composer)
  if (target) lastEditableTarget.value = target
}

function rememberEditableTarget(event: FocusEvent): void {
  if (openMenu.value) return
  const element = event.target as Element | null
  if (element?.closest?.('.window-chrome')) return
  lastEditableTarget.value = findEditableTarget(element)
}

function syncEditableSelection(): void {
  if (findEditableTarget(document.activeElement)) selectionVersion.value += 1
}

const sidebarToggleLabel = computed(() => sidebarVisible.value ? '收起侧边栏 Ctrl+B' : '展开侧边栏 Ctrl+B')
const maximised = ref(false)
const unsubscribers: (() => void)[] = []

async function minimise() { await Window.Minimise() }
async function toggleMaximise() { await Window.ToggleMaximise() }
async function close() { await Window.Close() }

onMounted(async () => {
  document.addEventListener('focusin', rememberEditableTarget)
  document.addEventListener('selectionchange', syncEditableSelection)
  unsubscribers.push(subscribeCodeMirrorEditState(() => { selectionVersion.value += 1 }))
  if (isMac) return
  unsubscribers.push(
    Events.On('common:WindowMaximise', () => { maximised.value = true }),
    Events.On('common:WindowUnMaximise', () => { maximised.value = false }),
  )
  maximised.value = await Window.IsMaximised()
})

onUnmounted(() => {
  document.removeEventListener('focusin', rememberEditableTarget)
  document.removeEventListener('selectionchange', syncEditableSelection)
  unsubscribers.forEach((unsubscribe) => unsubscribe())
})
</script>

<style scoped>
.window-chrome {
  font-size: var(--w-font-size-menu);
  font-weight: var(--w-font-weight-normal);
  height: var(--w-chrome-height);
  flex-shrink: 0;
  display: flex;
  justify-content: flex-start;
  background: var(--w-shell-bg);
  border-bottom: 1px solid var(--w-color-border);
  user-select: none;
}
.window-chrome.is-mac { height: 32px; }
.chrome-brand {
  height: 100%;
  flex-shrink: 0;
  display: flex;
  align-items: center;
  gap: var(--w-space-2);
  padding: 0 var(--w-space-3);
  color: inherit;
  text-decoration: none;
  cursor: pointer;
  --wails-draggable: no-drag;
}
.chrome-name { font-size: 14px; font-weight: 600; }
.sidebar-toggle {
  width: 28px;
  height: 28px;
  display: grid;
  place-items: center;
  align-self: center;
  flex-shrink: 0;
  padding: 0;
  border: 0;
  border-radius: var(--w-radius-sm);
  background: transparent;
  color: var(--w-color-menu-text);
  cursor: pointer;
  --wails-draggable: no-drag;
}
.sidebar-toggle .w-icon { width: 16px; height: 16px; }
.sidebar-toggle:hover { background: var(--w-color-surface-2); color: var(--w-color-text); }
.sidebar-toggle:focus-visible { outline: 1px solid var(--w-color-primary); }
.chrome-menus {
  display: flex;
  align-items: center;
  gap: var(--w-space-1);
  flex-shrink: 0;
  --wails-draggable: no-drag;
}
.chrome-menu-button {
  padding: var(--w-space-1) var(--w-space-2);
  border: 0;
  border-radius: var(--w-radius-sm);
  background: transparent;
  color: var(--w-color-menu-text);
  font: inherit;
  font-size: var(--w-font-size-menu);
  line-height: 1.2;
  cursor: pointer;
}
.chrome-menu-button:hover, .chrome-menu-button[aria-expanded="true"] {
  background: var(--w-color-surface-2);
  color: var(--w-color-text);
}
.chrome-menu-button:focus-visible { outline: 1px solid var(--w-color-primary); }
.chrome-drag {
  flex: 1;
  height: 100%;
  --wails-draggable: drag;
  --wails-non-client-region: caption;
}
.is-mac .chrome-brand { margin-left: var(--w-mac-controls-width); }
.window-controls { display: flex; height: 100%; }
.window-button {
  width: 46px;
  height: 100%;
  display: grid;
  place-items: center;
  border: 0;
  background: transparent;
  color: var(--w-color-text);
  font: inherit;
  font-size: 14px;
  cursor: default;
}
.window-minimize { --wails-non-client-region: minimize; }
.window-maximize { --wails-non-client-region: maximize; }
.window-close { --wails-non-client-region: close; }
.window-button:hover { background: var(--w-color-surface-2); }
.window-button:active { background: var(--w-color-border); }
.window-button:focus-visible { outline: 2px solid var(--w-color-text); outline-offset: -3px; }
.window-close:hover, .window-close:active { background: var(--w-color-window-close); color: #fff; }
</style>
