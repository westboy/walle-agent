<template>
  <div class="layout">
    <ConversationSidebar />
    <main class="content">
      <router-view v-slot="{ Component }">
        <component :is="Component" />
      </router-view>
    </main>
  </div>
</template>

<script setup lang="ts">
import ConversationSidebar from '@/components/ConversationSidebar.vue'
</script>

<style scoped>
.layout {
  display: grid;
  grid-template-columns: var(--w-sidebar-width) 1fr;
  /* 行高必须固定：auto 行会被侧栏长会话列表撑高，使 height:100% 循环失效、
     内容区被顶出可见区域（会话多时整页空白）。minmax(0,1fr) 让行恒等于容器高度。 */
  grid-template-rows: minmax(0, 1fr);
  height: 100%;
  background: var(--w-color-bg);
}
.content { height: 100%; min-height: 0; overflow: hidden; }
</style>
