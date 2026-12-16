/* SettingsMemory：跨对话记忆设置节（复用 MemoryPanel）。 */
<template>
  <section class="settings-section">
    <header class="settings-section-head">
      <h2 class="settings-section-title">跨对话记忆</h2>
      <p class="settings-section-desc">查看 walle 记住的偏好，决定哪些内容可以在以后的对话中使用。</p>
    </header>
    <div class="settings-section-body">
      <MemoryPanel />
    </div>
  </section>
</template>

<script setup lang="ts">
import MemoryPanel from '../MemoryPanel.vue'
</script>
