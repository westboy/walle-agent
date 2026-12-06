/* SettingsPresets：Agent 预设设置节。 */
<template>
  <section class="settings-section">
    <header class="settings-section-head">
      <h2 class="settings-section-title">Agent 预设</h2>
      <p class="settings-section-desc">为当前会话选择 Agent，或导入、导出预设。</p>
    </header>
    <div class="settings-section-body">
      <PresetPanel />
    </div>
  </section>
</template>

<script setup lang="ts">
import PresetPanel from '../PresetPanel.vue'
</script>
