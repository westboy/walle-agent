/* 主窗口根组件：挂载全局主题与主窗口外壳。
 * 伙伴窗口由 App.vue 单独分流，避免加载主窗口标题栏、设置、审批和会话 store。 */
<template>
  <n-config-provider abstract :theme="theme" :theme-overrides="themeOverrides" :locale="zhCN" :date-locale="dateZhCN">
    <n-message-provider>
      <div class="app-root">
        <WindowChrome
          :can-create-conversation="configStore.hasProvider()"
          :pending-approval-count="convStore.pendingApprovals.length"
          :menu-actions="windowMenuActions"
        />
        <div class="app-content">
          <router-view />
          <SettingsDialog />
          <ApprovalModal />
          <n-notification-provider placement="bottom-right">
            <TaskNotifications />
          </n-notification-provider>
          <CommandPalette :actions="paletteActions" />
        </div>
      </div>
    </n-message-provider>
  </n-config-provider>
</template>

<script setup lang="ts">
import { computed, onMounted, onUnmounted, watch } from 'vue'
import { useRouter } from 'vue-router'
import { dateZhCN, zhCN } from 'naive-ui'
import { Application, CompanionService, Events } from './api'
import { useNaiveTheme } from './theme/naive'
import { useTheme } from './composables/useTheme'
import { toggleSidebar } from './composables/useSidebarVisibility'
import { useSidebarSections } from './composables/useSidebarSections'
import { settingsEntries, useSettingsDialog } from './composables/useSettingsDialog'
import { useCommandPalette, type PaletteAction } from './composables/useCommandPalette'
import { useConversationStore } from './stores/conversation'
import { useConfigStore } from './stores/config'
import { useFullAccessStore } from './stores/fullAccess'
import { useProjectStore } from './stores/project'
import SettingsDialog from './components/SettingsDialog.vue'
import ApprovalModal from './components/ApprovalModal.vue'
import TaskNotifications from './components/TaskNotifications.vue'
import CommandPalette from './components/CommandPalette.vue'
import WindowChrome from './components/WindowChrome.vue'

const { theme, themeOverrides } = useNaiveTheme()
const router = useRouter()
const { toggle: toggleTheme } = useTheme()
const { expandProjects, expandDialogues } = useSidebarSections()
const { open: openSettings } = useSettingsDialog()
const palette = useCommandPalette()
const convStore = useConversationStore()
const configStore = useConfigStore()
const fullAccessStore = useFullAccessStore()
const projectStore = useProjectStore()

const openChat = () => router.push({ name: 'chat' })
const openTasks = () => router.push({ name: 'tasks' })

async function createConversation(): Promise<void> {
  if (!configStore.hasProvider()) return
  const conversation = await convStore.createConversation(configStore.defaultModelRef)
  if (!conversation) return
  if (conversation.projectId) {
    projectStore.expanded.add(conversation.projectId)
    expandProjects()
  } else {
    expandDialogues()
  }
  await openChat()
}

async function addProject(): Promise<void> {
  const project = await projectStore.chooseAndOpen()
  if (project) {
    projectStore.expanded.add(project.id)
    expandProjects()
  }
}

const windowMenuActions = {
  'new-conversation': createConversation,
  'add-project': addProject,
  search: palette.open,
  chat: openChat,
  tasks: openTasks,
  settings: () => openSettings('general'),
  'pending-approvals': convStore.showDeferredApproval,
  quit: () => Application.Quit(),
}

const settingsActions = settingsEntries.map<PaletteAction>(item => ({
  id: `cmd:settings:${item.key}`,
  label: `设置：${item.label}`,
  hint: item.group,
  keywords: item.keywords,
  group: '命令',
  icon: item.icon,
  run: () => openSettings(item.key),
}))

const paletteActions = computed<PaletteAction[]>(() => [
  {
    id: 'cmd:new-conv',
    label: '新建对话',
    hint: 'Ctrl+N',
    group: '命令',
    icon: 'plus',
    run: createConversation,
  },
  {
    id: 'cmd:add-project',
    label: '添加项目',
    group: '命令',
    icon: 'folder',
    run: addProject,
  },
  ...settingsActions,
  {
    id: 'cmd:tasks',
    label: '打开自动化',
    group: '命令',
    icon: 'target',
    run: openTasks,
  },
  {
    id: 'cmd:theme',
    label: '切换主题（浅色/暗色）',
    group: '命令',
    icon: 'sun',
    run: () => toggleTheme(),
  },
])

function onKeydown(e: KeyboardEvent) {
  if ((e.ctrlKey || e.metaKey) && (e.key === 'k' || e.key === 'K')) {
    e.preventDefault()
    palette.toggle()
  } else if ((e.ctrlKey || e.metaKey) && (e.key === 'b' || e.key === 'B')) {
    e.preventDefault()
    toggleSidebar()
  }
}

// 主窗口把当前会话与审批覆盖同步给伙伴服务；伙伴点击“打开”时再按该会话定位。
watch(() => [convStore.activeId, convStore.activeApprovalMode] as const, ([conversationId, approvalMode]) => {
  void CompanionService.SetActiveConversationContext(conversationId ?? '', approvalMode).catch(() => undefined)
}, { immediate: true })

let stopCompanionOpen: (() => void) | null = null
let stopCompanionConversation: (() => void) | null = null
let stopCompanionSettings: (() => void) | null = null
onMounted(() => {
  convStore.startListening()
  void fullAccessStore.initialize()
  window.addEventListener('keydown', onKeydown)
  stopCompanionOpen = Events.On('companion:open-main', (event: any) => {
    const conversationId = String(event?.data ?? event ?? '')
    if (conversationId) void convStore.selectConversation(conversationId)
    void openChat()
  })
  stopCompanionConversation = Events.On('companion:conversation-changed', (event: any) => {
    const conversationId = String(event?.data ?? event ?? '')
    if (!conversationId) return
    void convStore.selectConversation(conversationId)
    void openChat()
  })
  stopCompanionSettings = Events.On('companion:open-settings', () => {
    void openSettings('companion')
  })
})
onUnmounted(() => {
  convStore.stopListening()
  window.removeEventListener('keydown', onKeydown)
  stopCompanionOpen?.()
  stopCompanionConversation?.()
  stopCompanionSettings?.()
  stopCompanionOpen = null
  stopCompanionConversation = null
  stopCompanionSettings = null
})
</script>

<style scoped>
.app-root { height: 100%; display: flex; flex-direction: column; }
.app-content { flex: 1; min-height: 0; }
</style>
