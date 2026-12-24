<template>
  <n-modal v-model:show="show" preset="card" title="完全访问权限" style="width: min(520px, calc(100vw - 32px))">
    <p v-if="!access.sessions.length" class="empty">当前没有已授权的会话。</p>
    <ul v-else class="sessions">
      <li v-for="session in access.sessions" :key="session.id" class="session">
        <div class="session-source">
          <strong>{{ sourceLabel(session.conversationId, session.projectId) }}</strong>
          <span>完全访问 · 已授权</span>
        </div>
        <n-button
          size="tiny"
          secondary
          type="error"
          :loading="access.revokingSessions.includes(session.id)"
          @click="revokeSession(session.id)"
        >撤回</n-button>
      </li>
    </ul>
  </n-modal>
</template>

<script setup lang="ts">
import { useMessage } from 'naive-ui'
import { useConversationStore } from '@/stores/conversation'
import { useFullAccessStore } from '@/stores/fullAccess'
import { useProjectStore } from '@/stores/project'

const show = defineModel<boolean>('show', { required: true })
const access = useFullAccessStore()
const conversations = useConversationStore()
const projects = useProjectStore()
const message = useMessage()

function sourceLabel(conversationId: string, projectId?: string): string {
  const conversation = conversations.conversations.find((entry) => entry.id === conversationId)
  const resolvedProjectId = projectId || conversation?.projectId
  const projectName = resolvedProjectId ? projects.projects.find((entry) => entry.id === resolvedProjectId)?.name || resolvedProjectId : '未分组'
  return projectName + ' › ' + (conversation?.title || conversationId)
}

async function revokeSession(sessionId: string): Promise<void> {
  try {
    await access.revokeSession(sessionId)
  } catch (cause: unknown) {
    message.error(cause instanceof Error ? cause.message : String(cause))
  }
}
</script>

<style scoped>
.empty { color: var(--w-color-text-3); font-size: var(--w-font-size-sm); }
.sessions { display: grid; gap: var(--w-space-2); max-height: min(420px, 55vh); overflow: auto; list-style: none; padding: 0; margin: 0; }
.session { display: flex; flex-wrap: wrap; align-items: center; gap: var(--w-space-2); padding: var(--w-space-2); border: 1px solid var(--w-color-border); border-radius: var(--w-radius-sm); }
.session-source { display: grid; flex: 1 1 180px; min-width: 0; gap: var(--w-space-1); overflow-wrap: anywhere; }
.session-source span { color: var(--w-color-text-3); font-size: var(--w-font-size-sm); }
</style>
