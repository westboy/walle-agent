/* ApprovalModal：高风险工具审批弹层。风险标签 + 参数 JSON +
 * 拒绝 / 允许一次 / 本会话总是允许。 */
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
          <span>来源会话</span>
          <n-button v-if="current?.conversationId" size="tiny" quaternary @click="locateSource">定位会话</n-button>
        </div>
        <strong class="source-title">{{ sourceTitle }}</strong>
        <dl class="source-meta">
          <div><dt>工作目录</dt><dd :title="current?.workspace">{{ workspaceLabel }}</dd></div>
          <div><dt>工具身份</dt><dd :title="toolIdentityLabel">{{ toolIdentityLabel }}</dd></div>
          <div><dt>Run</dt><dd :title="current?.runId">{{ shortRunID }}</dd></div>
        </dl>
      </section>
      <p class="desc">Agent 请求执行以下操作，需要你确认：</p>
      <pre class="args">{{ formattedInput }}</pre>
    </div>

    <template #footer>
      <div class="approval-footer">
        <n-button size="small" quaternary :disabled="deciding" @click="defer">稍后处理</n-button>
        <n-button size="small" quaternary type="error" :disabled="deciding" @click="decide(false, false)">拒绝</n-button>
        <n-button size="small" :disabled="deciding" @click="decide(true, false)">允许一次</n-button>
        <n-button size="small" type="primary" :disabled="deciding" @click="decide(true, true)">本会话总是允许</n-button>
      </div>
    </template>
  </n-modal>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { useMessage } from 'naive-ui'
import { useRouter } from 'vue-router'
import { useConversationStore, type ApprovalRequest } from '@/stores/conversation'

const store = useConversationStore()
const router = useRouter()
const message = useMessage()
const deciding = ref(false)
const current = computed<ApprovalRequest | undefined>(() => store.pendingApprovals[0])

const riskType = computed(() => (current.value?.risk === 'high' ? 'error' : 'warning'))
const sourceTitle = computed(() => {
  const id = current.value?.conversationId
  return store.conversations.find((item) => item.id === id)?.title || id || '来源未知'
})
const workspaceLabel = computed(() => current.value?.workspace || '未绑定工作目录')
const toolIdentityLabel = computed(() => {
  const identity = current.value?.toolIdentity || current.value?.toolName || 'unknown'
  const version = current.value?.toolVersion
  return version ? `${identity} · ${version}` : identity
})
const shortRunID = computed(() => {
  const id = current.value?.runId || ''
  return id.length > 12 ? `${id.slice(0, 8)}…${id.slice(-4)}` : id || '未知'
})

async function locateSource(): Promise<void> {
  const id = current.value?.conversationId
  if (!id) return
  await store.selectConversation(id)
  await router.push('/')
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
  if (!current.value || deciding.value) return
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
