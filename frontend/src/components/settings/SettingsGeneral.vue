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
    </div>
  </section>
</template>

<script setup lang="ts">
import { useTheme } from '@/composables/useTheme'

const { mode: themeMode } = useTheme()
</script>
