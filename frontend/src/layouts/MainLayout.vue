<template>
  <div class="layout" :class="{ 'sidebar-collapsed': !sidebarVisible }">
    <div
      class="sidebar-slot"
      :inert="sidebarVisible ? undefined : ''"
      :aria-hidden="!sidebarVisible"
    >
      <ConversationSidebar />
    </div>
    <main class="content">
      <router-view v-slot="{ Component }">
        <component :is="Component" />
      </router-view>
    </main>
  </div>
</template>

<script setup lang="ts">
import ConversationSidebar from '@/components/ConversationSidebar.vue'
import { sidebarVisible } from '@/composables/useSidebarVisibility'
</script>

<style scoped>
.layout {
  --sidebar-track-width: var(--w-sidebar-width);
  display: grid;
  grid-template-columns: var(--sidebar-track-width) minmax(0, 1fr);
  /* 行高必须固定：auto 行会被侧栏长会话列表撑高，使 height:100% 循环失效、
     内容区被顶出可见区域（会话多时整页空白）。minmax(0,1fr) 让行恒等于容器高度。 */
  grid-template-rows: minmax(0, 1fr);
  height: 100%;
  background: var(--w-color-bg);
}
.layout.sidebar-collapsed { --sidebar-track-width: 0px; }
.sidebar-slot {
  min-width: 0;
  height: 100%;
  overflow: hidden;
}
.layout.sidebar-collapsed .sidebar-slot {
  opacity: 0;
  pointer-events: none;
}
@media (prefers-reduced-motion: no-preference) {
  .layout { transition: grid-template-columns 180ms ease; }
  .sidebar-slot { transition: opacity 120ms ease; }
}
.content { height: 100%; min-height: 0; overflow: hidden; }
</style>
