/* 根组件：挂载全局主题（跟随系统 + localStorage 记忆），渲染路由出口。
 * n-message-provider 是 useMessage() 的前置条件（naive-ui 要求），
 * 缺失时组件 setup 抛错、页面渲染空白（工程契约 §9.2）。
 * n-config-provider 把 walle 设计令牌注入 naive-ui：暗色模式 + 主色/表面/圆角对齐，
 * 否则 naive 组件按默认亮色渲染（默认绿主色、暗色下白色输入框）。 */
<template>
  <n-config-provider abstract :theme="theme" :theme-overrides="themeOverrides" :locale="zhCN" :date-locale="dateZhCN">
    <n-message-provider>
      <div class="app-root">
        <WindowChrome
          :can-create-conversation="configStore.hasProvider()"
          :pending-approval-count="convStore.pendingApprovals.length"
          :has-full-access-runs="fullAccessStore.runs.length > 0"
          :menu-actions="windowMenuActions"
        />
        <div class="app-content">
          <router-view />
          <SettingsDialog />
          <ApprovalModal />
          <FullAccessRunsDialog v-model:show="showFullAccessRuns" />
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
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import { dateZhCN, zhCN } from 'naive-ui'
import { useNaiveTheme } from './theme/naive'
import { useTheme } from './composables/useTheme'
import { toggleSidebar } from './composables/useSidebarVisibility'
import { useSidebarSections } from './composables/useSidebarSections'
import { useSettingsDialog, type SettingsCategory } from './composables/useSettingsDialog'
import { useCommandPalette, type PaletteAction } from './composables/useCommandPalette'
import { dialogueDisplayTitle } from './composables/dialogueLabels'
import { useConversationStore } from './stores/conversation'
import { useConfigStore } from './stores/config'
import { useFullAccessStore } from './stores/fullAccess'
import { useProjectStore } from './stores/project'
import SettingsDialog from './components/SettingsDialog.vue'
import ApprovalModal from './components/ApprovalModal.vue'
import FullAccessRunsDialog from './components/FullAccessRunsDialog.vue'
import TaskNotifications from './components/TaskNotifications.vue'
import CommandPalette from './components/CommandPalette.vue'
import WindowChrome from './components/WindowChrome.vue'

// data-theme 由 useTheme 模块级 watch(immediate) 在导入时同步应用；
// naive 主题随主题模式切换重新求值（themeOverrides 显式依赖 mode）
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
const showFullAccessRuns = ref(false)

const openChat = () => router.push({ name: 'chat' })
const openTasks = () => router.push({ name: 'tasks' })

async function createConversation(): Promise<void> {
  if (!configStore.hasProvider()) return
  const conversation = await convStore.createConversation(configStore.defaultModelRef)
  if (conversation) {
    expandDialogues()
    await openChat()
  }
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
  'full-access-runs': () => { showFullAccessRuns.value = true },
}

// 命令面板动作：会话切换/新建 + 设置分类 + 页面跳转 + 主题
const settingsEntries: { key: SettingsCategory; label: string; icon: string }[] = [
  { key: 'general', label: '通用（主题）', icon: 'sun' },
  { key: 'provider', label: '模型供应商', icon: 'server' },
  { key: 'behavior', label: '智能体行为', icon: 'cpu' },
  { key: 'skills', label: '技能', icon: 'zap' },
  { key: 'plugins', label: '插件', icon: 'package' },
  { key: 'mcp', label: 'MCP', icon: 'plug' },
  { key: 'knowledge', label: '知识库', icon: 'book' },
  { key: 'im', label: '消息与远程控制', icon: 'radio' },
  { key: 'usage', label: '用量与费用', icon: 'chart' },
  { key: 'memory', label: '跨对话记忆', icon: 'brain' },
  { key: 'presets', label: '工作模式', icon: 'layers' },
  { key: 'trajectory', label: '数据与诊断', icon: 'activity' },
]

const paletteActions = computed<PaletteAction[]>(() => {
  const convActions: PaletteAction[] = convStore.conversations.map((c) => ({
    id: `conv:${c.id}`,
    label: dialogueDisplayTitle(c.title),
    hint: '对话',
    group: '对话',
    icon: 'chat',
    run: () => {
      void router.push('/')
      convStore.selectConversation(c.id)
    },
  }))
  const commandActions: PaletteAction[] = [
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
    ...settingsEntries.map<PaletteAction>((e) => ({
      id: `cmd:settings:${e.key}`,
      label: `设置：${e.label}`,
      group: '命令',
      icon: e.icon,
      run: () => openSettings(e.key),
    })),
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
  ]
  return [...convActions, ...commandActions]
})

// 全局快捷键：Ctrl/Cmd+K 唤起命令面板，Ctrl/Cmd+B 切换侧栏。
// 该监听由页面自行处理；输入框内同样生效，避免被编辑器或浏览器加速键截获。
function onKeydown(e: KeyboardEvent) {
  if ((e.ctrlKey || e.metaKey) && (e.key === 'k' || e.key === 'K')) {
    e.preventDefault()
    palette.toggle()
  } else if ((e.ctrlKey || e.metaKey) && (e.key === 'b' || e.key === 'B')) {
    e.preventDefault()
    toggleSidebar()
  }
}
onMounted(() => {
  convStore.startListening()
  void fullAccessStore.initialize()
  window.addEventListener('keydown', onKeydown)
})
onUnmounted(() => {
  convStore.stopListening()
  window.removeEventListener('keydown', onKeydown)
})
</script>

<style scoped>
.app-root { height: 100%; display: flex; flex-direction: column; }
.app-content { flex: 1; min-height: 0; }
</style>
