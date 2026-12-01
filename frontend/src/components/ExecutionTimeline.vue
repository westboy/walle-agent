<template>
  <section v-if="steps.length" class="execution-timeline" aria-label="执行过程">
    <header class="timeline-title">执行过程</header>
    <div
      v-for="step in steps"
      :key="step.key"
      class="timeline-step"
      :class="[step.kind, { open: openSteps.has(step.key) }]"
    >
      <span class="step-node" :class="step.status"></span>
      <button type="button" class="step-header" @click="toggle(step.key)">
        <Icon :name="step.icon" class="step-icon" />
        <span class="step-heading">
          <span class="step-name">{{ step.title }}</span>
          <span v-if="step.subtitle" class="step-subtitle">{{ step.subtitle }}</span>
        </span>
        <Icon name="chevron-down" class="step-caret" />
      </button>
      <div v-if="openSteps.has(step.key)" class="step-detail">
        <pre v-if="step.detail" class="step-code" v-html="step.detail"></pre>
        <p v-else class="step-empty">暂无详细信息</p>
      </div>
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { TrajectoryService, type RunEventDTO } from '@/api'
import type { SubagentState, ToolCallState } from '@/stores/conversation'
import { highlightJson } from '@/composables/useMarkdown'
import Icon from './Icon.vue'

const props = defineProps<{
  thinkingText?: string
  toolList: ToolCallState[]
  subagents: SubagentState[]
  runId?: string
}>()

const historicalTools = ref<ToolCallState[]>([])
const openSteps = ref(new Set<string>())
const userToggled = ref(new Set<string>())

watch(() => props.runId, async (runId) => {
  historicalTools.value = []
  if (!runId || props.toolList.length) return
  try {
    const events = await TrajectoryService.GetRunEvents(runId)
    historicalTools.value = toolsFromEvents(events)
  } catch {
    historicalTools.value = []
  }
}, { immediate: true })

function toolsFromEvents(events: RunEventDTO[]): ToolCallState[] {
  const calls = new Map<string, ToolCallState>()
  for (const event of events) {
    const payload = event.payload as any
    if (event.type === 'tool_call') {
      const id = String(payload?.toolCallId ?? '')
      if (!id) continue
      calls.set(id, {
        toolCallId: id,
        name: String(payload?.name ?? ''),
        input: payload?.input,
        status: payload?.status === 'done' ? 'done' : 'running',
      })
    } else if (event.type === 'tool_result') {
      const id = String(payload?.toolCallId ?? '')
      const call = calls.get(id)
      if (!call) continue
      call.status = payload?.error ? 'error' : 'done'
      call.output = payload?.output == null ? '' : String(payload.output)
      call.error = payload?.error == null ? '' : String(payload.error)
      call.durationMs = payload?.durationMs
    }
  }
  return [...calls.values()]
}

const tools = computed(() => props.toolList.length ? props.toolList : historicalTools.value)

type Step = {
  key: string
  kind: 'thinking' | 'tool' | 'subagent'
  status: string
  icon: string
  title: string
  subtitle?: string
  detail?: string
}

const hasToolSteps = computed(() => tools.value.length > 0 || props.subagents.length > 0)

const steps = computed<Step[]>(() => {
  const result: Step[] = []
  if (props.thinkingText && hasToolSteps.value) {
    result.push({
      key: 'thinking',
      kind: 'thinking',
      status: 'done',
      icon: 'brain',
      title: '思考',
      subtitle: `${props.thinkingText.length} 字`,
      detail: highlightJson(props.thinkingText),
    })
  }
  for (const call of tools.value) {
    const fileChange = /file_write|write_file|create_file|edit|apply_patch/.test(call.name)
    const path = typeof call.input === 'object' && call.input
      ? String(call.input.path ?? call.input.file_path ?? call.input.filePath ?? '')
      : ''
    result.push({
      key: `tool:${call.toolCallId}`,
      kind: 'tool',
      status: call.status,
      icon: fileChange ? 'file' : 'zap',
      title: fileChange ? '改动内容' : call.name,
      subtitle: path || statusLabel(call.status),
      detail: highlightJson(JSON.stringify(call.input ?? {}, null, 2)) +
        (call.output ? `\n\n${highlightJson(call.output)}` : ''),
    })
  }
  for (const subagent of props.subagents) {
    result.push({
      key: `subagent:${subagent.childRunId}`,
      kind: 'subagent',
      status: subagent.status,
      icon: 'git',
      title: subagent.brief,
      subtitle: subagent.status === 'running' ? '执行中' : '已完成',
      detail: subagent.summary ? highlightJson(subagent.summary) : undefined,
    })
  }
  return result
})

function statusLabel(status: string): string {
  return ({ pending: '等待中', running: '运行中', done: '已完成', error: '失败' } as Record<string, string>)[status] ?? status
}

function toggle(key: string) {
  if (openSteps.value.has(key)) openSteps.value.delete(key)
  else openSteps.value.add(key)
  userToggled.value.add(key)
  openSteps.value = new Set(openSteps.value)
}

watch(steps, (list) => {
  for (const step of list) {
    if (step.kind === 'tool' && step.title === '改动内容' && !userToggled.value.has(step.key)) {
      openSteps.value.add(step.key)
    }
  }
  openSteps.value = new Set(openSteps.value)
}, { immediate: true })
</script>

<style scoped>
.execution-timeline {
  min-width: 0;
  border-left: 1px solid var(--w-color-border);
  margin-left: 6px;
  padding-left: var(--w-space-4);
}
.timeline-title {
  margin-bottom: var(--w-space-3);
  color: var(--w-color-text-3);
  font-size: 11px;
  font-weight: 600;
  letter-spacing: .06em;
  text-transform: uppercase;
}
.timeline-step { position: relative; padding-bottom: var(--w-space-3); }
.step-node {
  position: absolute;
  left: -21px;
  top: 7px;
  width: 8px;
  height: 8px;
  border-radius: 50%;
  background: var(--w-color-text-3);
  border: 2px solid var(--w-chat-bg);
  box-sizing: content-box;
}
.step-node.running { background: var(--w-color-info); }
.step-node.done { background: var(--w-color-success); }
.step-node.error { background: var(--w-color-danger); }
.step-header {
  width: 100%;
  display: flex;
  align-items: flex-start;
  gap: var(--w-space-2);
  padding: 0;
  border: 0;
  background: transparent;
  color: var(--w-color-text-2);
  font: inherit;
  text-align: left;
  cursor: pointer;
}
.step-header:hover { color: var(--w-color-text); }
.step-icon { margin-top: 2px; color: var(--w-color-text-3); font-size: 14px; }
.step-heading { flex: 1; min-width: 0; display: flex; flex-direction: column; gap: 2px; }
.step-name { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-weight: 500; }
.step-subtitle { color: var(--w-color-text-3); font-size: var(--w-font-size-sm); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.step-caret { margin-top: 3px; color: var(--w-color-text-3); font-size: 12px; transition: transform .15s ease; }
.timeline-step.open .step-caret { transform: rotate(180deg); }
.step-detail {
  margin-top: var(--w-space-2);
  overflow: hidden;
  border: 1px solid var(--w-color-border);
  border-radius: var(--w-radius-sm);
  background: var(--w-color-surface-2);
}
.step-code {
  margin: 0;
  padding: var(--w-space-3);
  max-height: 280px;
  overflow: auto;
  white-space: pre-wrap;
  word-break: break-word;
  font-family: var(--w-font-mono);
  font-size: 12px;
  line-height: 1.6;
}
.step-empty { margin: 0; padding: var(--w-space-3); color: var(--w-color-text-3); font-size: var(--w-font-size-sm); }
</style>
