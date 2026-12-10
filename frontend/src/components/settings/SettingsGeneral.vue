/* SettingsGeneral：通用设置节（外观/主题）。
 * 主题三选经 useTheme 的模块级 mode 直接绑定，切换由 watch 统一应用。 */
<template>
  <section class="settings-section">
    <header class="settings-section-head">
      <h2 class="settings-section-title">通用</h2>
      <p class="settings-section-desc">外观与主题，即时生效</p>
    </header>
    <div class="settings-section-body">
      <div class="list-row">
        <div class="list-row-main">
          <div class="list-row-title">主题</div>
          <div class="list-row-sub">跟随系统或手动指定浅色 / 暗色</div>
        </div>
        <n-radio-group v-model:value="themeMode" size="small">
          <n-radio-button value="system">跟随系统</n-radio-button>
          <n-radio-button value="light">浅色</n-radio-button>
          <n-radio-button value="dark">暗色</n-radio-button>
        </n-radio-group>
      </div>
      <div class="list-row">
        <div class="list-row-main">
          <div class="list-row-title">执行块折叠</div>
          <div class="list-row-sub">运行中默认展示方式，完成后仍默认折叠</div>
        </div>
        <n-radio-group :value="configStore.executionCollapseMode" size="small" @update:value="setCollapseMode">
          <n-radio-button value="collapsed">默认折叠</n-radio-button>
          <n-radio-button value="active">跟随活动</n-radio-button>
          <n-radio-button value="expanded">全部展开</n-radio-button>
        </n-radio-group>
      </div>
    </div>
  </section>
</template>

<script setup lang="ts">
import { onMounted } from 'vue'
import { useTheme } from '@/composables/useTheme'
import { useConfigStore, type ExecutionCollapseMode } from '@/stores/config'

const { mode: themeMode } = useTheme()
const configStore = useConfigStore()

function setCollapseMode(value: string): void {
  if (value === 'collapsed' || value === 'active' || value === 'expanded') {
    void configStore.setExecutionCollapseMode(value as ExecutionCollapseMode)
  }
}

onMounted(() => {
  if (!configStore.loaded) void configStore.load()
})
</script>
