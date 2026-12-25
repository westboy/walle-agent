<template>
  <MarkdownContent v-if="visible" :source="text" class="progress-text" data-progress-anchor />
</template>

<script setup lang="ts">
import { computed } from 'vue'
import MarkdownContent from './MarkdownContent.vue'

const props = defineProps<{ text: string }>()
const visible = computed(() => /[^\s\u200B-\u200D\uFEFF]/.test(props.text))
</script>

<style scoped>
.progress-text {
  min-width: 0;
  font-size: var(--w-chat-font-size);
  line-height: var(--w-chat-line-height);
  overflow-wrap: anywhere;
}
</style>
