/* SettingsDialog：设置弹窗（左侧分类 + 右侧内容）。
 * 收纳原侧栏的功能页（技能/插件/MCP/知识库/IM 远程/用量）与设置项，
 * 使侧栏只保留 对话 / 任务中心 / 设置入口，参考 Kimi Code 设置窗的信息架构。
 * 各设置节组件自行渲染 .settings-section 结构（标题内联，无页头条）。 */
<template>
  <n-modal
    v-model:show="visible"
    preset="card"
    :title="null"
    :bordered="false"
    size="huge"
    :mask-closable="true"
    style="width: 880px; height: 640px; max-width: 92vw; max-height: 88vh"
    content-style="padding: 0; overflow: hidden"
    @after-leave="close"
  >
    <template #header>
      <div class="dialog-head">
        <span class="dialog-title">设置</span>
        <span class="dialog-sub">外观 / 模型 / 能力 / 数据</span>
      </div>
    </template>

    <div class="settings-dialog">
      <nav class="settings-nav">
        <template v-for="group in navGroups" :key="group.label">
          <div class="settings-nav-group">{{ group.label }}</div>
          <button
            v-for="item in group.items"
            :key="item.key"
            class="settings-nav-item"
            :class="{ active: category === item.key }"
            @click="category = item.key"
          >
            <Icon :name="item.icon" />
            <span>{{ item.label }}</span>
          </button>
        </template>
      </nav>

      <div class="settings-content">
        <SettingsGeneral v-if="category === 'general'" />
        <SettingsProvider v-else-if="category === 'provider'" />
        <SettingsBehavior v-else-if="category === 'behavior'" />
        <SettingsSkills v-else-if="category === 'skills'" />
        <SettingsPlugins v-else-if="category === 'plugins'" />
        <SettingsMcp v-else-if="category === 'mcp'" />
        <SettingsKnowledge v-else-if="category === 'knowledge'" />
        <SettingsIm v-else-if="category === 'im'" />
        <SettingsUsage v-else-if="category === 'usage'" />
        <SettingsMemory v-else-if="category === 'memory'" />
        <SettingsPresets v-else-if="category === 'presets'" />
        <SettingsTrajectory v-else-if="category === 'trajectory'" />
      </div>
    </div>
  </n-modal>
</template>

<script setup lang="ts">
import type { SettingsCategory } from '@/composables/useSettingsDialog'
import { useSettingsDialog } from '@/composables/useSettingsDialog'
import Icon from './Icon.vue'
import SettingsGeneral from './settings/SettingsGeneral.vue'
import SettingsProvider from './settings/SettingsProvider.vue'
import SettingsBehavior from './settings/SettingsBehavior.vue'
import SettingsTrajectory from './settings/SettingsTrajectory.vue'
import SettingsSkills from '@/views/SkillsView.vue'
import SettingsPlugins from '@/views/PluginsView.vue'
import SettingsMcp from '@/views/MCPView.vue'
import SettingsKnowledge from '@/views/KnowledgeView.vue'
import SettingsIm from '@/views/IMView.vue'
import SettingsUsage from '@/views/UsageView.vue'
import SettingsMemory from './settings/SettingsMemory.vue'
import SettingsPresets from './settings/SettingsPresets.vue'

const { visible, category, close } = useSettingsDialog()

const navGroups: { label: string; items: { key: SettingsCategory; label: string; icon: string }[] }[] = [
  {
    label: '通用',
    items: [{ key: 'general', label: '通用', icon: 'sliders' }],
  },
  {
    label: '模型',
    items: [
      { key: 'provider', label: '模型供应商', icon: 'server' },
      { key: 'behavior', label: 'Agent 行为', icon: 'cpu' },
    ],
  },
  {
    label: '能力',
    items: [
      { key: 'skills', label: '技能', icon: 'zap' },
      { key: 'plugins', label: '插件', icon: 'package' },
      { key: 'mcp', label: 'MCP', icon: 'plug' },
      { key: 'knowledge', label: '知识库', icon: 'book' },
    ],
  },
  {
    label: '数据',
    items: [
      { key: 'im', label: 'IM 远程', icon: 'radio' },
      { key: 'usage', label: '用量与成本', icon: 'chart' },
      { key: 'memory', label: '跨会话记忆', icon: 'brain' },
      { key: 'presets', label: '运行模式预设', icon: 'layers' },
      { key: 'trajectory', label: '数据与轨迹', icon: 'activity' },
    ],
  },
]
</script>

<style scoped>
.dialog-head { display: flex; align-items: baseline; gap: var(--w-space-3); }
.dialog-title { font-size: var(--w-font-size-lg); font-weight: 600; }
.dialog-sub { color: var(--w-color-text-3); font-size: var(--w-font-size-sm); }
</style>
