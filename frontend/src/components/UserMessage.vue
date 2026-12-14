/* UserMessage：用户消息（右对齐主色气泡，pre-wrap 保留换行）。 */
<template>
  <div class="msg user">
    <div v-if="conversationId && message.attachments?.length" class="files">
      <AttachmentCard v-for="file in message.attachments" :key="file.id" :file="file" :conversation-id="conversationId" />
    </div>
    <div v-if="!message.attachments?.length || message.parts.some(part => part.type === 'text' && part.content)" class="bubble">{{ messageDisplayText(message) }}</div>
  </div>
</template>

<script setup lang="ts">
import type { MessageDTO } from '@/api'
import { messageDisplayText } from '@/composables/dialogueLabels'
import AttachmentCard from './AttachmentCard.vue'

defineProps<{ message: MessageDTO; conversationId: string | null }>()
</script>

<style scoped>
.msg { display: flex; flex-direction: column; align-items: flex-end; gap: var(--w-space-2); margin-bottom: var(--w-space-4); }
.files { display: flex; justify-content: flex-end; flex-wrap: wrap; gap: var(--w-space-2); max-width: 100%; }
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
