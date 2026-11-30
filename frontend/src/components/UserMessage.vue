/* UserMessage：用户消息（右对齐主色气泡，pre-wrap 保留换行）。 */
<template>
  <div class="msg user">
    <div class="bubble">{{ text }}</div>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import type { MessageDTO } from '@/api'

const props = defineProps<{ message: MessageDTO }>()

const text = computed(() =>
  props.message.parts.filter((p) => p.type === 'text').map((p) => p.content).join(''),
)
</script>

<style scoped>
.msg { display: flex; margin-bottom: var(--w-space-4); }
.bubble {
  max-width: 80%;
  margin-left: auto;
  background: var(--w-color-primary);
  color: #fff;
  padding: var(--w-space-2) var(--w-space-3);
  border-radius: var(--w-radius-md) var(--w-radius-md) var(--w-radius-sm) var(--w-radius-md);
  font-size: var(--w-font-size-lg);
  line-height: var(--w-line-height);
  white-space: pre-wrap;
  word-break: break-word;
  box-shadow: var(--w-shadow-pop);
}
</style>
