<template>
  <svg
    class="window-control-icon"
    viewBox="0 0 10 10"
    fill="none"
    stroke="currentColor"
    stroke-width="1"
    stroke-linecap="butt"
    stroke-linejoin="miter"
    :shape-rendering="name === 'close' ? 'crispEdges' : 'geometricPrecision'"
    aria-hidden="true"
  >
    <path :d="path" />
  </svg>
</template>

<script setup lang="ts">
import { computed } from 'vue'

const PATHS = {
  minimize: 'M0 5.5h10',
  maximize: 'M0.5 0.5h9v9h-9z',
  restore: 'M2.5 2.5h7v7h-7z M0.5 7.5v-7h7',
  close: 'M0.5 0.5l9 9 M9.5 0.5l-9 9',
}

const props = defineProps<{ name: keyof typeof PATHS }>()
const path = computed(() => PATHS[props.name])
</script>

<style scoped>
.window-control-icon {
  width: 10px;
  height: 10px;
  display: block;
  flex-shrink: 0;
}
</style>
