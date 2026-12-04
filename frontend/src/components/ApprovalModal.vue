/* ApprovalModal：高风险工具审批弹层。风险标签 + 参数 JSON +
 * 拒绝 / 允许一次 / 本会话总是允许。 */
<template>
  <n-modal
    :show="!!current"
    preset="card"
    style="width: 520px"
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
      <p class="desc">Agent 请求执行以下操作，需要你确认：</p>
      <pre class="args">{{ formattedInput }}</pre>
    </div>

    <template #footer>
      <div class="approval-footer">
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
import { useConversationStore, type ApprovalRequest } from '@/stores/conversation'

const store = useConversationStore()
const message = useMessage()
const deciding = ref(false)
const current = computed<ApprovalRequest | undefined>(() => store.pendingApprovals[0])

const riskType = computed(() => (current.value?.risk === 'high' ? 'error' : 'warning'))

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
.approval-footer { display: flex; justify-content: flex-end; gap: var(--w-space-2); }
</style>
