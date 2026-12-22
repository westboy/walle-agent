/* SettingsPresets：能力预设设置节。 */
<template>
  <section class="settings-section">
    <header class="settings-section-head">
      <h2 class="settings-section-title">能力预设</h2>
      <p class="settings-section-desc">选择 walle 可以使用哪些工具。切换预设只影响当前对话。</p>
    </header>
    <div class="settings-section-body">
      <PresetPanel />
    </div>
  </section>
</template>

<script setup lang="ts">
import PresetPanel from '../PresetPanel.vue'
</script>
