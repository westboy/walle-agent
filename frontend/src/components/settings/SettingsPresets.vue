/* SettingsPresets：工作模式设置节。 */
<template>
  <section class="settings-section">
    <header class="settings-section-head">
      <h2 class="settings-section-title">工作模式</h2>
      <p class="settings-section-desc">为当前对话选择 walle 的工作方式。</p>
    </header>
    <div class="settings-section-body">
      <PresetPanel />
    </div>
  </section>
</template>

<script setup lang="ts">
import PresetPanel from '../PresetPanel.vue'
</script>
