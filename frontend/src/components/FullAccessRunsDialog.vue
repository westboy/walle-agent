<template>
  <n-modal v-model:show="show" preset="card" title="完全访问权限" style="width: min(560px, calc(100vw - 32px))">
    <p v-if="!access.sessions.length && !access.runs.length" class="empty">当前没有使用完全访问权限的会话或运行。</p>
    <section v-if="access.sessions.length" class="access-section" aria-label="会话授权">
      <h3>会话授权</h3>
      <ul class="runs">
        <li v-for="session in access.sessions" :key="session.id" class="run">
          <div class="run-source">
            <strong>{{ sourceLabel(session.conversationId, session.projectId) }}</strong>
            <span class="run-id">会话授权 · 无固定时限</span>
            <span class="run-id">确认于 {{ outputTimeLabel(session.confirmedAt) }}</span>
          </div>
          <div class="run-actions">
            <n-button v-if="activeRunId(session)" size="tiny" quaternary @click="locateRun(session.conversationId, activeRunId(session))">查看运行</n-button>
            <n-button v-else size="tiny" quaternary @click="openConversation(session.conversationId)">打开对话</n-button>
            <n-button
              size="tiny"
              secondary
              type="error"
              :loading="access.revokingSessions.includes(session.id)"
              @click="revokeSession(session.id)"
            >撤回</n-button>
          </div>
        </li>
      </ul>
    </section>

    <section v-if="access.runs.length" class="access-section" aria-label="运行回执">
      <h3>运行回执</h3>
      <ul class="runs">
        <li v-for="run in access.runs" :key="run.runId" class="run">
          <div class="run-source">
            <strong>{{ sourceLabel(run.conversationId, run.projectId) }}</strong>
            <span class="run-id" :title="run.runId">Run {{ run.runId }}</span>
            <span v-if="run.state !== 'active'" class="status" role="status">{{ fullAccessStatus(run) }}</span>
          </div>
          <div class="run-actions">
            <n-button size="tiny" quaternary @click="locateRun(run.conversationId, run.runId)">查看运行</n-button>
            <n-button
              v-if="run.state === 'active'"
              size="tiny"
              secondary
              type="error"
              :loading="access.revoking.includes(run.runId)"
              @click="revokeRun(run.runId)"
            >撤回</n-button>
            <n-button v-else-if="run.state === 'ended'" size="tiny" quaternary @click="access.dismissResult(run.runId)">关闭提示</n-button>
          </div>
        </li>
      </ul>
    </section>
  </n-modal>
</template>

<script setup lang="ts">
import { useMessage } from 'naive-ui'
import { useRouter } from 'vue-router'
import { outputTimeLabel } from '@/composables/messageOutputs'
import { useTaskSource } from '@/composables/useTaskSource'
import { useConversationStore } from '@/stores/conversation'
import { fullAccessStatus, useFullAccessStore, type FullAccessSession } from '@/stores/fullAccess'
import { useProjectStore } from '@/stores/project'

const show = defineModel<boolean>('show', { required: true })
const access = useFullAccessStore()
const conversations = useConversationStore()
const projects = useProjectStore()
const router = useRouter()
const message = useMessage()
const { openTaskSource: openRunSource } = useTaskSource()

function activeRunId(session: FullAccessSession): string {
  return session.activeRunId ?? ''
}

function sourceLabel(conversationId: string, projectId?: string): string {
  const conversation = conversations.conversations.find((entry) => entry.id === conversationId)
  const resolvedProjectId = projectId || conversation?.projectId
  const projectName = resolvedProjectId ? projects.projects.find((entry) => entry.id === resolvedProjectId)?.name || resolvedProjectId : '未分组'
  const title = conversation?.title || conversationId
  return projectName + ' › ' + title
}

async function locateRun(conversationId: string, runId: string): Promise<void> {
  try {
    if (await openRunSource(conversationId, runId)) show.value = false
  } catch (cause: unknown) {
    message.error(cause instanceof Error ? cause.message : String(cause))
  }
}

async function openConversation(conversationId: string): Promise<void> {
  try {
    await router.push('/')
    conversations.selectConversation(conversationId)
    show.value = false
  } catch (cause: unknown) {
    message.error(cause instanceof Error ? cause.message : String(cause))
  }
}

async function revokeSession(sessionId: string): Promise<void> {
  try {
    await access.revokeSession(sessionId)
  } catch (cause: unknown) {
    message.error(cause instanceof Error ? cause.message : String(cause))
  }
}

async function revokeRun(runId: string): Promise<void> {
  try {
    await access.revoke(runId)
  } catch (cause: unknown) {
    message.error(cause instanceof Error ? cause.message : String(cause))
  }
}
</script>

<style scoped>
.empty, .run-id { color: var(--w-color-text-3); font-size: var(--w-font-size-sm); }
.access-section { display: grid; gap: var(--w-space-2); }
.access-section + .access-section { margin-top: var(--w-space-4); }
.access-section h3 { margin: 0; font-size: var(--w-font-size-sm); color: var(--w-color-text-2); }
.runs { display: grid; gap: var(--w-space-2); max-height: min(420px, 55vh); overflow: auto; list-style: none; padding: 0; margin: 0; }
.run {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--w-space-2);
  padding: var(--w-space-2);
  border: 1px solid var(--w-color-border);
  border-radius: var(--w-radius-sm);
}
.run-source { display: grid; flex: 1 1 180px; min-width: 0; gap: var(--w-space-1); overflow-wrap: anywhere; }
.run-id { font-family: var(--w-font-mono); }
.status { color: var(--w-color-danger-text); }
.run-actions { display: flex; flex-wrap: wrap; gap: var(--w-space-1); margin-left: auto; }
</style>
