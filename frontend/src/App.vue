/* 根组件：挂载全局主题（跟随系统 + localStorage 记忆），渲染路由出口。
 * n-message-provider 是 useMessage() 的前置条件（naive-ui 要求），
 * 缺失时组件 setup 抛错、页面渲染空白（工程契约 §9.2）。
 * n-config-provider 把 walle 设计令牌注入 naive-ui：暗色模式 + 主色/表面/圆角对齐，
 * 否则 naive 组件按默认亮色渲染（默认绿主色、暗色下白色输入框）。 */
<template>
  <div class="app-root">
    <WindowChrome />
    <div class="app-content">
      <!-- abstract：不渲染包裹 div。n-config-provider 默认输出 div 会打断
           .app-content → .layout 的 height:100% 链，导致 composer 不贴底、侧栏页脚浮动。
           主题上下文经 provide/inject 下发，不受 abstract 影响。 -->
      <n-config-provider abstract :theme="theme" :theme-overrides="themeOverrides">
        <n-message-provider>
          <router-view />
          <!-- 设置弹窗与命令面板必须在 message-provider 内：其设置节用到 useMessage()，
               缺失时组件 setup 抛错、整节渲染空白（工程契约 §9.2 同类问题） -->
          <SettingsDialog />
          <ApprovalModal />
        </n-message-provider>
      </n-config-provider>
      <CommandPalette :actions="paletteActions" />
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, onUnmounted } from 'vue'
import { useRouter } from 'vue-router'
import { useNaiveTheme } from './theme/naive'
import { useTheme } from './composables/useTheme'
import { useSettingsDialog, type SettingsCategory } from './composables/useSettingsDialog'
import { useCommandPalette, type PaletteAction } from './composables/useCommandPalette'
import { useConversationStore } from './stores/conversation'
import { useConfigStore } from './stores/config'
import SettingsDialog from './components/SettingsDialog.vue'
import ApprovalModal from './components/ApprovalModal.vue'
import CommandPalette from './components/CommandPalette.vue'
import WindowChrome from './components/WindowChrome.vue'

// data-theme 由 useTheme 模块级 watch(immediate) 在导入时同步应用；
// naive 主题随主题模式切换重新求值（themeOverrides 显式依赖 mode）
const { theme, themeOverrides } = useNaiveTheme()
const router = useRouter()
const { toggle: toggleTheme } = useTheme()
const { open: openSettings } = useSettingsDialog()
const palette = useCommandPalette()
const convStore = useConversationStore()
const configStore = useConfigStore()

// 命令面板动作：会话切换/新建 + 设置分类 + 页面跳转 + 主题
const settingsEntries: { key: SettingsCategory; label: string; icon: string }[] = [
  { key: 'general', label: '通用（主题）', icon: 'sun' },
  { key: 'provider', label: '模型供应商', icon: 'server' },
  { key: 'behavior', label: 'Agent 行为', icon: 'cpu' },
  { key: 'skills', label: '技能', icon: 'zap' },
  { key: 'plugins', label: '插件', icon: 'package' },
  { key: 'mcp', label: 'MCP', icon: 'plug' },
  { key: 'knowledge', label: '知识库', icon: 'book' },
  { key: 'im', label: 'IM 远程', icon: 'radio' },
  { key: 'usage', label: '用量与成本', icon: 'chart' },
  { key: 'memory', label: '跨会话记忆', icon: 'brain' },
  { key: 'presets', label: '运行模式预设', icon: 'layers' },
  { key: 'trajectory', label: '数据与轨迹', icon: 'activity' },
]

const paletteActions = computed<PaletteAction[]>(() => {
  const convActions: PaletteAction[] = convStore.conversations.map((c) => ({
    id: `conv:${c.id}`,
    label: c.title || '新会话',
    hint: '会话',
    group: '会话',
    icon: 'chat',
    run: () => {
      void router.push('/')
      convStore.selectConversation(c.id)
    },
  }))
  const commandActions: PaletteAction[] = [
    {
      id: 'cmd:new-conv',
      label: '新建会话',
      hint: 'Ctrl+N',
      group: '命令',
      icon: 'plus',
      run: () => {
        void router.push('/')
        void convStore.createConversation(configStore.defaultModelRef)
      },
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
      label: '打开任务中心',
      group: '命令',
      icon: 'target',
      run: () => void router.push('/tasks'),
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

// 全局快捷键：Ctrl/Cmd+K 唤起命令面板（Wails webview 已禁用浏览器加速键，
// 该监听由页面自行处理；输入框内的 Ctrl+K 同样生效，不冲突）
function onKeydown(e: KeyboardEvent) {
  if ((e.ctrlKey || e.metaKey) && (e.key === 'k' || e.key === 'K')) {
    e.preventDefault()
    palette.toggle()
  }
}
onMounted(() => {
  convStore.startListening()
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
