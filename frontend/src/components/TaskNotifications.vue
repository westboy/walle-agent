<template>
  <!-- 通知由全局通知容器渲染。 -->
</template>

<script setup lang="ts">
import { h, watch } from 'vue'
import { NButton, useMessage, useNotification } from 'naive-ui'
import { useTaskSource } from '@/composables/useTaskSource'
import { useConversationStore } from '@/stores/conversation'

const conversations = useConversationStore()
const notifications = useNotification()
const message = useMessage()
const { openTaskSource } = useTaskSource()

watch(() => conversations.notifications.length, () => {
  for (const item of conversations.notifications.splice(0)) {
    const { title, body, taskId, conversationId, runId } = item
    const notice = notifications.info({
      title,
      content: body,
      duration: 8000,
      keepAliveOnHover: true,
      action: conversationId || taskId ? () => h(NButton, {
        size: 'tiny',
        secondary: true,
        onClick: async () => {
          try {
            if (await openTaskSource(conversationId, runId, taskId)) notice.destroy()
          } catch (cause: unknown) {
            message.error(cause instanceof Error ? cause.message : '无法打开任务来源')
          }
        },
      }, { default: () => conversationId ? '查看来源' : '查看任务' }) : undefined,
    })
  }
}, { immediate: true })
</script>
