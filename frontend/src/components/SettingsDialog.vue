/* SettingsDialog：按分类键装配页面，保留各设置页独立的标题和操作区。 */
<template>
  <n-modal
    v-model:show="visible"
    preset="card"
    :title="null"
    :bordered="false"
    size="huge"
    :mask-closable="true"
    style="width: 880px; height: 640px; max-width: 92vw; max-height: 92vh"
    header-style="padding: var(--w-space-3) var(--w-space-4)"
    content-style="padding: 0; overflow: hidden"
    @after-enter="revealCategory"
    @after-leave="close"
  >
    <template #header>
      <span class="dialog-title">设置</span>
    </template>

    <div class="settings-dialog">
      <nav class="settings-nav" aria-label="设置分类">
        <div ref="nav" class="settings-nav-list">
          <div v-for="group in settingsGroups" :key="group.label" role="group" :aria-label="group.label">
            <div class="settings-nav-group">{{ group.label }}</div>
            <button
              v-for="item in group.items"
              :key="item.key"
              type="button"
              class="settings-nav-item"
              :aria-current="category === item.key ? 'page' : undefined"
              @click="category = item.key"
            >
              <Icon :name="item.icon" />
              <span>{{ item.label }}</span>
            </button>
          </div>
        </div>
        <div class="settings-nav-footer">
          <button
            type="button"
            class="settings-nav-item"
            :aria-current="category === aboutEntry.key ? 'page' : undefined"
            @click="category = aboutEntry.key"
          >
            <Icon :name="aboutEntry.icon" />
            <span>{{ aboutEntry.label }}</span>
            <span class="settings-version" aria-hidden="true">v{{ appVersion }}</span>
          </button>
        </div>
      </nav>

      <div :key="category" class="settings-content">
        <component :is="pages[category]" />
      </div>
    </div>
  </n-modal>
</template>

<script setup lang="ts">
import { useTemplateRef, watch, type Component } from 'vue'
import { appVersion } from '@/composables/useHelpMenu'
import { aboutEntry, settingsGroups, useSettingsDialog, type SettingsCategory } from '@/composables/useSettingsDialog'
import Icon from './Icon.vue'
import SettingsGeneral from './settings/SettingsGeneral.vue'
import SettingsCompanion from './settings/SettingsCompanion.vue'
import SettingsStorage from './settings/SettingsStorage.vue'
import SettingsAbout from './settings/SettingsAbout.vue'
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
import SettingsSession from './settings/SettingsSession.vue'

const { visible, category, close } = useSettingsDialog()

const pages: Record<SettingsCategory, Component> = {
  general: SettingsGeneral,
  companion: SettingsCompanion,
  storage: SettingsStorage,
  trajectory: SettingsTrajectory,
  provider: SettingsProvider,
  behavior: SettingsBehavior,
  usage: SettingsUsage,
  presets: SettingsPresets,
  session: SettingsSession,
  memory: SettingsMemory,
  knowledge: SettingsKnowledge,
  skills: SettingsSkills,
  plugins: SettingsPlugins,
  mcp: SettingsMcp,
  im: SettingsIm,
  about: SettingsAbout,
}

const nav = useTemplateRef<HTMLElement>('nav')

// 矮窗口从命令面板直达末尾分类时，让选中项留在可视区。
function revealCategory() {
  nav.value?.querySelector('[aria-current="page"]')?.scrollIntoView({ block: 'nearest' })
}

watch(category, revealCategory, { flush: 'post' })
</script>

<style scoped>
.dialog-title { font-size: var(--w-font-size-lg); font-weight: 600; }
</style>
