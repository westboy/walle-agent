<template>
  <details v-if="runId || code" class="diagnostics" @toggle="loadPhase">
    <summary>技术详情</summary>
    <div class="diagnostic-fields">
      <dl>
        <template v-if="code"><dt>错误代码</dt><dd>{{ code }}</dd></template>
        <template v-if="phase"><dt>执行阶段</dt><dd>{{ phase }}</dd></template>
        <template v-if="runId"><dt>诊断编号</dt><dd :title="runId">{{ shortID }}</dd></template>
      </dl>
      <n-button v-if="runId" size="tiny" secondary @click="copy">
        <template #icon><Icon name="copy" /></template>
        复制诊断信息
      </n-button>
    </div>
  </details>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { useMessage } from 'naive-ui'
import { RunResultService } from '@/api'
import { taskFailureDescription } from '@/composables/taskPresentation'
import Icon from './Icon.vue'

const props = defineProps<{ conversationId: string | null; runId: string; failureCode?: string }>()
const toast = useMessage()
const code = computed(() => taskFailureDescription(props.failureCode ?? '') ? props.failureCode : '')
const shortID = computed(() => props.runId.length <= 22 ? props.runId : props.runId.slice(0, 12) + '…' + props.runId.slice(-8))
const phase = ref('')
const labels = new Map([
  ['model.open', '模型准备'], ['tools.prepare', '工具准备'], ['agent.prepare', '智能体准备'],
  ['agent.snapshot', '执行快照'], ['agent.run', '智能体执行'], ['adk.event', '智能体执行'],
  ['task.resume', '任务恢复'], ['task.segment', '任务推进'], ['history.load', '会话历史'],
  ['plan.check', '计划模式检查'], ['usage.commit', '用量记录'], ['message.flush', '消息保存'],
  ['prepare', '启动准备'],
  ['run_error', '智能体执行'], ['provider_error', '模型准备'], ['agent_error', '智能体准备'],
  ['tools_error', '工具准备'], ['history_error', '会话历史'], ['task_context', '任务恢复'],
  ['persistence_error', '保存记录'], ['usage_persistence', '用量记录'], ['conversation_progress', '执行进度'],
  ['context_compression_failed', '上下文整理'], ['context_window_exceeded', '上下文检查'],
  ['implementation_not_started', '计划启动检查'], ['recovery', '启动恢复'], ['shutdown', '应用停机'],
])

// 只在展开时回查阶段。即使查询失败，已有的持久编号仍可复制。
async function loadPhase(event: Event) {
  const { conversationId, runId } = props
  if (!(event.target as HTMLDetailsElement).open || !conversationId || !runId || phase.value) return
  try {
    const detail = await RunResultService.GetRunDetail(conversationId, runId)
    if (props.conversationId === conversationId && props.runId === runId && detail?.runId === runId) {
      phase.value = labels.get(detail.failurePhase) ?? ''
    }
  } catch {
    // 旧版 Run 可能缺少详情，保留本条消息提供的诊断信息。
  }
}

async function copy() {
  const lines = ['run_id=' + props.runId]
  if (code.value) lines.push('failure_code=' + code.value)
  if (phase.value) lines.push('执行阶段=' + phase.value)
  try {
    await navigator.clipboard.writeText(lines.join('\n'))
    toast.success('已复制诊断信息')
  } catch {
    toast.error('复制失败')
  }
}
</script>

<style scoped>
.diagnostics { margin: var(--w-space-2) 0 0 var(--w-space-6); font-size: var(--w-font-size-sm); color: var(--w-color-text-2); }
summary { cursor: pointer; width: fit-content; }
.diagnostic-fields { display: flex; flex-wrap: wrap; align-items: flex-end; gap: var(--w-space-2); margin-top: var(--w-space-2); }
dl { display: grid; grid-template-columns: auto minmax(0, 1fr); gap: var(--w-space-1) var(--w-space-3); margin: 0; min-width: 0; }
dd { margin: 0; font-family: var(--w-font-mono); color: var(--w-color-text); overflow-wrap: anywhere; }
</style>
