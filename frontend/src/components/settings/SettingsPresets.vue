/* SettingsPresets：运行模式预设设置节（复用 PresetPanel）。 */
<template>
  <section class="settings-section">
    <header class="settings-section-head">
      <h2 class="settings-section-title">运行模式预设</h2>
      <p class="settings-section-desc">导出分享 / 导入副本；新建会话时可选择</p>
    </header>
    <div class="settings-section-body">
      <PresetPanel />
    </div>
  </section>
</template>

<script setup lang="ts">
import PresetPanel from '../PresetPanel.vue'
</script>
