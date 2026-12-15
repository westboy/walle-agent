<template>
  <n-modal v-model:show="show" preset="card" title="完全访问权限" style="width: min(520px, calc(100vw - 32px))">
    <p v-if="!access.runs.length" class="empty">当前没有使用完全访问权限的运行。</p>
    <ul v-else class="runs">
      <li v-for="run in access.runs" :key="run.runId" class="run">
        <div class="run-source">
          <strong>{{ sourceLabel(run) }}</strong>
          <span class="run-id" :title="run.runId">Run {{ run.runId }}</span>
          <span v-if="run.state !== 'active'" class="status" role="status">{{ fullAccessStatus(run) }}</span>
        </div>
        <div class="run-actions">
          <n-button size="tiny" quaternary @click="locate(run)">查看运行</n-button>
          <n-button
            v-if="run.state === 'active'"
            size="tiny"
            secondary
            type="error"
            :loading="access.revoking.includes(run.runId)"
            @click="revoke(run.runId)"
          >撤回</n-button>
          <n-button v-else-if="run.state === 'ended'" size="tiny" quaternary @click="access.dismissResult(run.runId)">关闭提示</n-button>
        </div>
      </li>
    </ul>
  </n-modal>
</template>

<script setup lang="ts">
import { useMessage } from 'naive-ui'
import { useTaskSource } from '@/composables/useTaskSource'
import { useConversationStore } from '@/stores/conversation'
import { fullAccessStatus, useFullAccessStore, type FullAccessRun } from '@/stores/fullAccess'
import { useProjectStore } from '@/stores/project'

const show = defineModel<boolean>('show', { required: true })
const access = useFullAccessStore()
const conversations = useConversationStore()
const projects = useProjectStore()
const message = useMessage()
const { openTaskSource: openRunSource } = useTaskSource()

function sourceLabel(run: FullAccessRun): string {
  const conversation = conversations.conversations.find((entry) => entry.id === run.conversationId)
  const projectId = run.projectId || conversation?.projectId
  const projectName = projectId ? projects.projects.find((entry) => entry.id === projectId)?.name || projectId : '未分组'
  const title = conversation?.title || run.conversationId
  return projectName + ' › ' + title
}

async function locate(run: FullAccessRun): Promise<void> {
  try {
    if (await openRunSource(run.conversationId, run.runId)) show.value = false
  } catch (cause: unknown) {
    message.error(cause instanceof Error ? cause.message : String(cause))
  }
}

async function revoke(runId: string): Promise<void> {
  try {
    await access.revoke(runId)
  } catch (cause: unknown) {
    message.error(cause instanceof Error ? cause.message : String(cause))
  }
}
</script>

<style scoped>
.empty, .run-id { color: var(--w-color-text-3); font-size: var(--w-font-size-sm); }
.runs { display: grid; gap: var(--w-space-2); max-height: min(460px, 60vh); overflow: auto; list-style: none; }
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
