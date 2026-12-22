/* ApprovalModal：高风险工具审批弹层。风险标签 + 参数 JSON +
 * 拒绝 / 允许一次 / 本对话总是允许。 */
<template>
  <n-modal
    :show="!!current && current.toolCallId !== store.deferredApprovalId"
    preset="card"
    style="width: min(520px, calc(100vw - 32px))"
    :bordered="false"
    size="small"
    :closable="false"
    :mask-closable="false"
  >
    <template #header>
      <div class="approval-header">
        <n-tag size="small" :bordered="false" :type="riskType">{{ current?.risk === 'high' ? '高风险操作' : '工具审批' }}</n-tag>
        <span class="tool-name">{{ current?.toolName }}</span>
      </div>
    </template>

    <div class="approval-body">
      <section class="approval-source" aria-label="审批来源">
        <div class="source-heading">
          <span>来源对话</span>
          <n-button v-if="current?.conversationId" size="tiny" quaternary :loading="locating" @click="locateSource">查看来源</n-button>
        </div>
        <strong class="source-title">{{ sourceTitle }}</strong>
        <dl class="source-meta">
          <div><dt>项目</dt><dd :title="projectLabel">{{ projectLabel }}</dd></div>
          <div><dt>工作目录</dt><dd :title="current?.workspace">{{ workspaceLabel }}</dd></div>
          <div><dt>工具身份</dt><dd :title="toolIdentityLabel">{{ toolIdentityLabel }}</dd></div>
        </dl>
      </section>
      <p v-if="sourceIssues.length" class="source-issue" role="alert">
        来源信息不完整：{{ sourceIssues.join('；') }}。{{ sourceIssueNote }}
      </p>
      <p class="desc">Agent 请求执行以下操作，需要你确认：</p>
      <p class="scope-note">{{ scopeNote }}</p>
      <pre class="args">{{ formattedInput }}</pre>
    </div>

    <template #footer>
      <div class="approval-footer">
        <n-button size="small" quaternary :disabled="deciding" @click="defer">稍后处理</n-button>
        <n-button size="small" quaternary type="error" :disabled="deciding" @click="decide(false, false)">拒绝</n-button>
        <n-button size="small" type="primary" :disabled="deciding || !sourceComplete" @click="decide(true, false)">允许一次</n-button>
        <n-button
          size="small"
          secondary
          title="仅适用于当前请求所属对话中的这个工具"
          :disabled="deciding || !sourceComplete"
          @click="decide(true, true)"
        >{{ rememberLabel }}</n-button>
      </div>
    </template>
  </n-modal>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { useMessage } from 'naive-ui'
import { approvalSourceIssues } from '@/composables/approvalLabels'
import { useTaskSource } from '@/composables/useTaskSource'
import { useConversationStore } from '@/stores/conversation'
import { useProjectStore } from '@/stores/project'

const store = useConversationStore()
const message = useMessage()
const deciding = ref(false)
const locating = ref(false)
const projects = useProjectStore()
const { openTaskSource } = useTaskSource()
const current = computed(() => store.currentApproval)
const rememberLabel = computed(() => current.value?.rememberScope === 'run' ? '本轮内总是允许' : '本对话总是允许')
const scopeNote = computed(() => current.value?.rememberScope === 'run'
  ? '允许一次仅适用于此请求；本轮内总是允许仅适用于当前执行，续作时需要重新授权。'
  : '允许一次仅适用于此请求；本对话总是允许仅适用于当前请求所属对话中的这个工具，并绑定上方工作目录。')

const riskType = computed(() => (current.value?.risk === 'high' ? 'error' : 'warning'))
const sourceIssues = computed(() => approvalSourceIssues(current.value))
const sourceComplete = computed(() => sourceIssues.value.length === 0)
const sourceIssueNote = computed(() => current.value?.conversationId
  ? '已暂停允许操作，仍可查看来源或拒绝。'
  : '已暂停允许操作，仍可拒绝。')
const sourceConversation = computed(() => {
  const id = current.value?.conversationId
  return store.conversationDetails?.[id ?? ''] ?? store.conversations.find((item) => item.id === id)
})
const sourceTitle = computed(() => {
  const id = current.value?.conversationId
  return sourceConversation.value?.title || id || '来源未知'
})
const projectLabel = computed(() => {
  const conversation = sourceConversation.value
  const projectId = current.value?.projectId || conversation?.projectId || ''
  if (!projectId) return '未分组'
  return projects.projects.find((item) => item.id === projectId)?.name || projectId
})
const workspaceLabel = computed(() => current.value?.workspace || '未绑定工作目录')
const toolIdentityLabel = computed(() => {
  const identity = current.value?.toolIdentity || '未提供工具身份'
  const version = current.value?.toolVersion
  const revision = current.value?.toolRevision
  return [identity, version, revision ? `修订 ${revision}` : ''].filter(Boolean).join(' · ')
})

async function locateSource(): Promise<void> {
  const request = current.value
  if (!request?.conversationId || locating.value) return
  locating.value = true
  try {
    await openTaskSource(request.conversationId, request.runId || undefined)
  } catch (error: unknown) {
    message.error(error instanceof Error ? error.message : '无法打开审批来源')
  } finally {
    locating.value = false
  }
}

function defer(): void {
  if (current.value && !deciding.value) store.deferApproval(current.value.toolCallId)
}

const formattedInput = computed(() => {
  try {
    return JSON.stringify(current.value?.input ?? {}, null, 2)
  } catch {
    return String(current.value?.input ?? '')
  }
})

async function decide(allow: boolean, remember: boolean) {
  if (!current.value || deciding.value || (allow && !sourceComplete.value)) return
  deciding.value = true
  try {
    await store.resolveApproval(current.value.toolCallId, allow, remember)
  } catch (error: unknown) {
    message.error(error instanceof Error ? error.message : '提交审批失败')
  } finally {
    deciding.value = false
  }
}
</script>

<style scoped>
.approval-header { display: flex; align-items: center; gap: var(--w-space-2); }
.tool-name { font-family: var(--w-font-mono); font-weight: 600; }
.approval-body { display: flex; flex-direction: column; gap: var(--w-space-3); }
.approval-source {
  display: flex;
  flex-direction: column;
  gap: var(--w-space-2);
  padding: var(--w-space-3);
  border: 1px solid var(--w-color-border);
  border-radius: var(--w-radius-sm);
  background: var(--w-color-surface-2);
}
.source-heading { display: flex; align-items: center; justify-content: space-between; color: var(--w-color-text-3); font-size: var(--w-font-size-sm); }
.source-title { overflow: hidden; color: var(--w-color-text); font-size: var(--w-font-size); text-overflow: ellipsis; white-space: nowrap; }
.source-meta { display: grid; gap: var(--w-space-1); margin: 0; }
.source-meta > div { display: grid; grid-template-columns: 64px minmax(0, 1fr); gap: var(--w-space-2); }
.source-meta dt { color: var(--w-color-text-3); font-size: var(--w-font-size-sm); }
.source-meta dd { margin: 0; overflow: hidden; color: var(--w-color-text-2); font-family: var(--w-font-mono); font-size: var(--w-font-size-sm); text-overflow: ellipsis; white-space: nowrap; }
.desc { color: var(--w-color-text-2); font-size: var(--w-font-size-sm); }
.scope-note { margin: 0; color: var(--w-color-text-3); font-size: var(--w-font-size-sm); line-height: var(--w-line-height); }
.source-issue { margin: 0; padding: var(--w-space-2); border-radius: var(--w-radius-sm); background: var(--w-color-surface-2); color: var(--w-color-danger-text); font-size: var(--w-font-size-sm); line-height: var(--w-line-height); }
.args {
  font-family: var(--w-font-mono);
  font-size: var(--w-font-size-sm);
  background: var(--w-color-surface-2);
  border-left: 3px solid var(--w-color-danger);
  padding: var(--w-space-3);
  border-radius: var(--w-radius-sm);
  max-height: 240px;
  overflow: auto;
  white-space: pre-wrap;
  word-break: break-all;
}
.approval-footer { display: flex; flex-wrap: wrap; justify-content: flex-end; gap: var(--w-space-2); }
</style>
