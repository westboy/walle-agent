/* MessageList：消息流容器。新消息/流式增量时自动滚底。 */
<template>
  <div class="message-list" ref="scrollEl">
    <div class="inner">
      <template v-for="m in messages" :key="m.id">
        <UserMessage v-if="m.role === 'user'" :message="m" />
        <AssistantMessage v-else-if="m.role === 'assistant'" :message="m" />
      </template>
      <p v-if="messages.length === 0 && !sending" class="empty-hint">
        发送第一条消息开始对话
      </p>
    </div>
  </div>
</template>

<script setup lang="ts">
import { ref, watch, nextTick } from 'vue'
import UserMessage from './UserMessage.vue'
import AssistantMessage from './AssistantMessage.vue'
import type { MessageDTO } from '@/api'

const props = defineProps<{ messages: MessageDTO[]; sending: boolean }>()
const scrollEl = ref<HTMLElement>()

// 新消息/流式时自动滚底（用户在手动浏览时不打扰）
watch(
  () => props.messages.map((m) => m.id + m.parts.length).join(),
  async () => {
    await nextTick()
    const el = scrollEl.value
    if (el) el.scrollTop = el.scrollHeight
  },
)
</script>

<style scoped>
.message-list { flex: 1; overflow-y: auto; }
.inner {
  max-width: var(--w-chat-max-width);
  margin: 0 auto;
  padding: var(--w-space-6) var(--w-space-6) var(--w-space-8);
}
.empty-hint { color: var(--w-color-text-3); text-align: center; padding: var(--w-space-8) 0; }
</style>
