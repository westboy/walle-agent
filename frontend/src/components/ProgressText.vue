<template>
  <div v-if="visible" class="progress-text markdown-body" data-progress-anchor v-html="rendered"></div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { renderMarkdown } from '@/composables/useMarkdown'

const props = defineProps<{ text: string }>()
const visible = computed(() => /[^\s\u200B-\u200D\uFEFF]/.test(props.text))
const rendered = computed(() => renderMarkdown(props.text))
</script>

<style scoped>
.progress-text {
  min-width: 0;
  font-size: var(--w-chat-font-size);
  line-height: var(--w-chat-line-height);
  overflow-wrap: anywhere;
}
</style>
