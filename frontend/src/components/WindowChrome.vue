<template>
  <div class="window-chrome" :class="{ 'is-mac': isMac }">
    <router-link to="/" class="chrome-brand" title="返回对话">
      <WalleLogo />
      <span class="chrome-name">walle</span>
    </router-link>
    <nav class="chrome-menus" aria-label="应用菜单">
      <n-dropdown
        v-for="menu in menus"
        :key="menu.id"
        placement="bottom-start"
        trigger="click"
        size="small"
        :show="openMenu === menu.id"
        :options="menu.items"
        @update:show="(show) => updateMenu(menu.id, show)"
        @select="selectMenu"
      >
        <button
          type="button"
          class="chrome-menu-button"
          aria-haspopup="menu"
          :aria-expanded="openMenu === menu.id"
          @keydown.down.stop.prevent="openMenu = menu.id"
          @keydown.tab="updateMenu(menu.id, false)"
        >
          {{ menu.label }}
        </button>
      </n-dropdown>
    </nav>
    <div class="chrome-drag" aria-hidden="true"></div>
    <div v-if="!isMac" class="window-controls" role="toolbar" aria-label="窗口控制">
      <button type="button" class="window-button" title="最小化" aria-label="最小化" @click="minimise">
        <Icon name="minimize" />
      </button>
      <button type="button" class="window-button" :title="maximised ? '还原' : '最大化'" :aria-label="maximised ? '还原' : '最大化'" @click="toggleMaximise">
        <Icon :name="maximised ? 'restore' : 'maximize'" />
      </button>
      <button type="button" class="window-button window-close" title="关闭" aria-label="关闭" @click="close">
        <Icon name="close" />
      </button>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { useMessage } from 'naive-ui'
import { Events, System, Window } from '../api'
import Icon from './Icon.vue'
import WalleLogo from './WalleLogo.vue'

type MenuId = 'file' | 'view'
type MenuAction = 'new-conversation' | 'add-project' | 'search' | 'chat' | 'tasks' | 'settings' | 'pending-approvals' | 'full-access-runs'
const props = defineProps<{
  canCreateConversation: boolean
  pendingApprovalCount: number
  hasFullAccessRuns: boolean
  menuActions: Record<MenuAction, () => unknown>
}>()

const message = useMessage()
const openMenu = ref<MenuId | null>(null)
const menus = computed(() => [
  {
    id: 'file' as const,
    label: '文件',
    items: [
      { key: 'new-conversation', label: '新建会话', disabled: !props.canCreateConversation },
      { key: 'add-project', label: '添加项目' },
    ],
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
])

function updateMenu(id: MenuId, show: boolean): void {
  if (show) openMenu.value = id
  else if (openMenu.value === id) openMenu.value = null
}

async function selectMenu(key: string | number): Promise<void> {
  openMenu.value = null
  try {
    await props.menuActions[key as MenuAction]?.()
  } catch (cause: unknown) {
    message.error(cause instanceof Error ? cause.message : String(cause))
  }
}

const isMac = System.IsMac()
const maximised = ref(false)
const unsubscribers: (() => void)[] = []

async function minimise() { await Window.Minimise() }
async function toggleMaximise() { await Window.ToggleMaximise() }
async function close() { await Window.Close() }

onMounted(async () => {
  if (isMac) return
  unsubscribers.push(
    Events.On('common:WindowMaximise', () => { maximised.value = true }),
    Events.On('common:WindowUnMaximise', () => { maximised.value = false }),
  )
  maximised.value = await Window.IsMaximised()
})

onUnmounted(() => unsubscribers.forEach((unsubscribe) => unsubscribe()))
</script>

<style scoped>
.window-chrome {
  height: var(--w-chrome-height);
  flex-shrink: 0;
  display: flex;
  justify-content: flex-start;
  background: var(--w-shell-bg);
  border-bottom: 1px solid var(--w-color-border);
  user-select: none;
}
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
}
.chrome-name { font-size: 14px; font-weight: 600; }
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
  color: var(--w-color-text-2);
  font: inherit;
  font-size: var(--w-font-size-sm);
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
.window-button:hover { background: var(--w-color-surface-2); }
.window-button:active { background: var(--w-color-border); }
.window-button:focus-visible { outline: 2px solid var(--w-color-text); outline-offset: -3px; }
.window-button .w-icon { stroke-width: 1.6; }
.window-close:hover, .window-close:active { background: var(--w-color-danger); color: #fff; }
</style>
