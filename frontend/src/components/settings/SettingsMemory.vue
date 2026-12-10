/* SettingsMemory：跨对话记忆设置节（复用 MemoryPanel）。 */
<template>
  <section class="settings-section">
    <header class="settings-section-head">
      <h2 class="settings-section-title">跨对话记忆</h2>
      <p class="settings-section-desc">Agent 可通过 save_memory 自动记住你的偏好</p>
    </header>
    <div class="settings-section-body">
      <MemoryPanel />
    </div>
  </section>
</template>

<script setup lang="ts">
import MemoryPanel from '../MemoryPanel.vue'
</script>
