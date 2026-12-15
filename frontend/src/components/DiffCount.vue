<template>
  <span class="diff-count" :aria-label="`新增 ${added} 行，删除 ${removed} 行`">
    <span>+{{ added }}</span><span>−{{ removed }}</span>
  </span>
</template>

<script setup lang="ts">
withDefaults(defineProps<{ added?: number; removed?: number }>(), { added: 0, removed: 0 })
</script>

<style scoped>
.diff-count { display: inline-flex; gap: 6px; flex: none; font: 500 var(--w-font-size-xs)/1.5 var(--w-font-mono); font-variant-numeric: tabular-nums; }
.diff-count span:first-child { color: var(--w-color-success-text); }
.diff-count span:last-child { color: var(--w-color-danger-text); }
</style>
