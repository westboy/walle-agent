/* 应用根组件只负责窗口路由分流：主窗口与伙伴窗口互不初始化对方的状态树。 */
<template>
  <CompanionView v-if="isCompanion" />
  <MainApp v-else />
</template>

<script setup lang="ts">
import { computed, defineAsyncComponent, watch } from 'vue'
import { useRoute } from 'vue-router'

const route = useRoute()
const MainApp = defineAsyncComponent(() => import('./MainApp.vue'))
const CompanionView = defineAsyncComponent(() => import('./views/CompanionView.vue'))
const isCompanion = computed(() => route.name === 'companion')

watch(() => route.name, name => {
  document.documentElement.dataset.window = name === 'companion' ? 'companion' : 'main'
}, { immediate: true })
</script>
