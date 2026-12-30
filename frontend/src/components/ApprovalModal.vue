/* ApprovalModal：高风险工具审批弹层。风险标签 + 中文工具名 + 结构化参数预览（长文本默认折叠，可展开完整 JSON）+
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
        <span class="tool-name">{{ toolDisplayName(current?.toolName, current?.input) }}</span>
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
      <div v-if="structuredArgs" class="args-structured">
        <p v-for="field in structuredArgs.shortFields" :key="field.key" class="args-field-line">
          <span class="args-field-label">{{ field.label }}：</span><span class="args-field-value">{{ field.value }}</span>
        </p>
        <template v-for="field in structuredArgs.textFields" :key="field.key">
          <details v-if="field.long" class="args-field args-field-long">
            <summary>
              <Icon name="chevron-right" class="args-field-chevron" />
              <span class="args-field-label">{{ field.label }}</span>
              <span class="args-field-meta">{{ field.meta }}</span>
              <span class="args-field-more">展开</span>
              <span class="args-field-less">收起</span>
            </summary>
            <pre class="args-content">{{ field.value }}</pre>
          </details>
          <div v-else class="args-field">
            <span class="args-field-label">{{ field.label }}</span>
            <pre class="args-content">{{ field.value }}</pre>
          </div>
        </template>
      </div>
      <pre v-else class="args">{{ formattedInput }}</pre>
      <details class="args-raw">
        <summary>完整参数 JSON</summary>
        <pre class="args">{{ formattedInput }}</pre>
      </details>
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
import { longTextPreview } from '@/composables/longText'
import { toolDisplayName } from '@/composables/toolPresentation'
import { useTaskSource } from '@/composables/useTaskSource'
import { useConversationStore } from '@/stores/conversation'
import { useProjectStore } from '@/stores/project'
import Icon from './Icon.vue'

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

const parsedInput = computed<Record<string, unknown> | null>(() => {
  const raw: unknown = current.value?.input
  if (typeof raw === 'string') {
    try {
      const parsed: unknown = JSON.parse(raw)
      return parsed && typeof parsed === 'object' && !Array.isArray(parsed) ? parsed as Record<string, unknown> : null
    } catch {
      return null
    }
  }
  if (raw && typeof raw === 'object' && !Array.isArray(raw)) return raw as Record<string, unknown>
  return null
})

const ARGS_FIELD_LABELS: Record<string, string> = {
  path: '路径',
  content: '新内容',
  newText: '新内容',
  oldText: '原文',
  command: '命令',
  query: '查询',
  pattern: '匹配模式',
}

interface ApprovalTextField {
  key: string
  label: string
  value: string
  long: boolean
  meta: string
}

// 多行或长文本字段（尤其 file_write 的路径/原文/新内容）按真实换行展示，避免 JSON 转义成 \n 单行。
const structuredArgs = computed(() => {
  const input = parsedInput.value
  if (!input) return null
  const isFileWrite = current.value?.toolName === 'file_write'
  const keys = isFileWrite
    ? ['path', 'oldText', 'newText', 'content']
    : Object.keys(input).filter((key) => {
      const value = input[key]
      return typeof value === 'string' && (value.includes('\n') || value.length > 120)
    })
  const shortFields: Array<{ key: string; label: string; value: string }> = []
  const textFields: ApprovalTextField[] = []
  if (isFileWrite) {
    const mode = input.append === true
      ? '追加到文件末尾'
      : typeof input.oldText === 'string' && input.oldText
        ? '替换指定原文'
        : '覆盖写入'
    shortFields.push({ key: 'writeMode', label: '写入方式', value: mode })
  }
  for (const key of keys) {
    const value = input[key]
    if (typeof value !== 'string' || !value) continue
    const label = ARGS_FIELD_LABELS[key] ?? key
    if (key === 'path' && !value.includes('\n')) shortFields.push({ key, label, value })
    else {
      const preview = longTextPreview(value)
      textFields.push({
        key,
        label,
        value,
        long: preview.truncated,
        meta: preview.lines > 1 ? `${preview.lines} 行 · ${preview.chars} 字符` : `${preview.chars} 字符`,
      })
    }
  }
  return shortFields.length || textFields.length ? { shortFields, textFields } : null
})

const formattedInput = computed(() => {
  const raw: unknown = current.value?.input ?? {}
  if (typeof raw === 'string') {
    try {
      return JSON.stringify(JSON.parse(raw), null, 2)
    } catch {
      return raw
    }
  }
  try {
    return JSON.stringify(raw, null, 2)
  } catch {
    return String(raw)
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
.tool-name { font-weight: 600; }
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
  border: 1px solid var(--w-color-border);
  padding: var(--w-space-3);
  border-radius: var(--w-radius-sm);
  max-height: 240px;
  margin: 0;
  overflow: auto;
  white-space: pre-wrap;
  word-break: break-word;
}
.args-structured { display: flex; flex-direction: column; gap: var(--w-space-2); }
.args-field { display: flex; flex-direction: column; gap: var(--w-space-1); min-width: 0; }
.args-field-label { color: var(--w-color-text-3); font-size: var(--w-font-size-xs); }
.args-field-line { margin: 0; color: var(--w-color-text-2); font-size: var(--w-font-size-sm); overflow-wrap: anywhere; }
.args-field-value { color: var(--w-color-text); font-family: var(--w-font-mono); }
.args-content {
  font-family: var(--w-font-mono);
  font-size: var(--w-font-size-sm);
  background: var(--w-color-surface-2);
  border: 1px solid var(--w-color-border);
  padding: var(--w-space-3);
  border-radius: var(--w-radius-sm);
  max-height: 200px;
  margin: 0;
  overflow: auto;
  white-space: pre-wrap;
  word-break: break-word;
}
.args-field-long { display: block; overflow: hidden; border: 1px solid var(--w-color-border); border-radius: var(--w-radius-sm); background: var(--w-color-surface-2); }
.args-field-long summary { display: flex; align-items: center; gap: var(--w-space-2); min-height: 34px; padding: var(--w-space-2) var(--w-space-3); color: var(--w-color-text-2); cursor: pointer; list-style: none; }
.args-field-long summary::-webkit-details-marker { display: none; }
.args-field-long summary:hover { background: color-mix(in srgb, var(--w-color-text) 4%, transparent); }
.args-field-long summary:focus-visible { outline: 1px solid var(--w-color-primary); outline-offset: -2px; }
.args-field-long .args-field-label { color: var(--w-color-text-2); font-size: var(--w-font-size-sm); }
.args-field-chevron { flex-shrink: 0; color: var(--w-color-text-3); font-size: 12px; transition: transform 120ms ease-out; }
.args-field-long[open] .args-field-chevron { transform: rotate(90deg); }
.args-field-meta { margin-left: auto; color: var(--w-color-text-3); font-size: var(--w-font-size-xs); font-variant-numeric: tabular-nums; }
.args-field-more, .args-field-less { flex-shrink: 0; color: var(--w-color-link); font-size: var(--w-font-size-xs); }
.args-field-less { display: none; }
.args-field-long[open] .args-field-more { display: none; }
.args-field-long[open] .args-field-less { display: inline; }
.args-field-long .args-content { max-height: 320px; border: 0; border-top: 1px solid var(--w-color-border); border-radius: 0; }
@media (prefers-reduced-motion: reduce) {
  .args-field-chevron { transition: none; }
}
.args-raw summary { cursor: pointer; color: var(--w-color-text-3); font-size: var(--w-font-size-xs); }
.args-raw[open] summary { margin-bottom: var(--w-space-2); }
.approval-footer { display: flex; flex-wrap: wrap; justify-content: flex-end; gap: var(--w-space-2); }
</style>
