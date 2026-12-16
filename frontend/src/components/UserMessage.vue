/* UserMessage：用户消息（右对齐柔紫气泡，pre-wrap 保留换行）。 */
<template>
  <div class="msg user">
    <div v-if="conversationId && message.attachments?.length" class="files">
      <AttachmentCard v-for="file in message.attachments" :key="file.id" :file="file" :conversation-id="conversationId" />
    </div>
    <div v-if="(!message.attachments?.length || message.parts.some(part => part.type === 'text' && part.content)) && isLong" class="bubble is-long">
      <details class="user-long-text">
        <summary>
          <Icon name="file-text" />
          <span class="user-long-title">{{ longTitle }}</span>
          <span class="user-long-meta">{{ stats.lines }} 行 · {{ stats.chars }} 个字符</span>
          <span class="user-long-action">
            <span class="user-long-more">显示更多</span>
            <span class="user-long-less">收起</span>
          </span>
          <Icon name="chevron-right" class="user-long-chevron" />
        </summary>
        <div class="user-long-content">{{ content }}</div>
      </details>
    </div>
    <div v-else-if="!message.attachments?.length || message.parts.some(part => part.type === 'text' && part.content)" class="bubble">{{ content }}</div>
    <div v-if="hasBody" class="user-message-actions">
      <time v-if="formattedTime" class="message-time" :datetime="message.createdAt">{{ formattedTime }}</time>
      <n-button quaternary size="tiny" title="复制消息" aria-label="复制消息" :disabled="!hasText" @click="copyText">
        <template #icon><Icon name="copy" /></template>
      </n-button>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useMessage } from 'naive-ui'
import type { MessageDTO } from '@/api'
import { isLongText, pastedTextStats } from '@/composables/attachments'
import { messageDisplayText } from '@/composables/dialogueLabels'
import { metricTime } from '@/composables/observabilityFormat'
import AttachmentCard from './AttachmentCard.vue'
import Icon from './Icon.vue'

const props = defineProps<{ message: MessageDTO; conversationId: string | null }>()
const content = computed(() => messageDisplayText(props.message))
const stats = computed(() => pastedTextStats(content.value))
const isLong = computed(() => isLongText(content.value))
const longTitle = computed(() => content.value.split(/\r?\n/).find(line => line.trim())?.trim() || '长文本')
const hasText = computed(() => !!content.value.trim())
const hasBody = computed(() => hasText.value || !!props.message.attachments?.length)
const formattedTime = computed(() => props.message.createdAt ? metricTime(props.message.createdAt) : '')
const messageApi = useMessage()

async function copyText() {
  if (!hasText.value) return
  try {
    await navigator.clipboard.writeText(content.value)
    messageApi.success('已复制消息')
  } catch {
    messageApi.error('复制失败')
  }
}
</script>

<style scoped>
.msg { display: flex; flex-direction: column; align-items: flex-end; gap: var(--w-space-2); margin-bottom: var(--w-space-4); }
.files { display: flex; justify-content: flex-end; flex-wrap: wrap; gap: var(--w-space-2); max-width: 100%; }
.bubble {
  max-width: 80%;
  margin-left: auto;
  background: var(--w-color-primary-soft);
  color: var(--w-color-text);
  padding: var(--w-space-2) var(--w-space-3);
  border-radius: var(--w-radius-md) var(--w-radius-md) var(--w-radius-sm) var(--w-radius-md);
  font-size: var(--w-chat-font-size);
  line-height: var(--w-chat-line-height);
  white-space: pre-wrap;
  word-break: break-word;
}
.bubble.is-long { width: min(560px, 100%); }
.user-long-text summary {
  display: flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
  cursor: pointer;
  list-style: none;
}
.user-long-text summary::-webkit-details-marker { display: none; }
.user-long-text summary:focus-visible { outline: 1px solid var(--w-color-primary); outline-offset: 2px; }
.user-long-title { min-width: 0; overflow: hidden; font-size: var(--w-font-size-sm); text-overflow: ellipsis; white-space: nowrap; }
.user-long-meta { flex-shrink: 0; color: var(--w-color-text-3); font-size: var(--w-font-size-xs); }
.user-long-action { flex-shrink: 0; margin-left: auto; color: var(--w-color-link); font-size: var(--w-font-size-xs); }
.user-long-less { display: none; }
.user-long-text[open] .user-long-more { display: none; }
.user-long-text[open] .user-long-less { display: inline; }
.user-long-chevron { flex-shrink: 0; width: 14px; height: 14px; transition: transform 120ms ease-out; }
.user-long-text[open] .user-long-chevron { transform: rotate(90deg); }
.user-long-content { margin-top: var(--w-space-2); padding-top: var(--w-space-2); border-top: 1px solid var(--w-color-border); white-space: pre-wrap; overflow-wrap: anywhere; }
.user-message-actions { display: flex; align-items: center; justify-content: flex-end; gap: var(--w-space-1); }
.message-time { color: var(--w-color-text-2); font-family: var(--w-font-mono); font-size: var(--w-font-size-sm); font-variant-numeric: tabular-nums; }
.user-message-actions :deep(.n-button) { min-width: 28px; min-height: 28px; color: var(--w-color-text-2); }
.user-message-actions :deep(.n-button:hover:not(:disabled)) { color: var(--w-color-link); }
.user-message-actions :deep(.n-button:disabled) { opacity: 0.35; }
@media (prefers-reduced-motion: reduce) {
  .user-long-chevron { transition: none; }
}
</style>
