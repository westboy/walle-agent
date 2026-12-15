<template>
  <div class="trajectory-panel-body" aria-label="当次 Run 的诊断轨迹" :aria-busy="loading">
    <p v-if="loading" class="empty">正在读取诊断轨迹…</p>
    <p v-else-if="error" class="empty" role="alert">{{ error }}</p>
    <p v-else-if="!events.length" class="empty">该 Run 无诊断轨迹</p>
    <div v-else class="events">
      <div v-for="(ev, index) in events" :key="index" class="event" :class="'ev-' + ev.type">
        <span class="ev-time">{{ ev.createdAt.slice(11) }}</span>
        <span class="ev-type">{{ typeLabel(ev.type) }}</span>
        <span class="ev-desc">{{ describe(ev) }}</span>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { ref, watch } from 'vue'
import { RunResultService, type RunEventDTO } from '@/api'

const props = defineProps<{ conversationId: string | null; runId: string }>()
const events = ref<RunEventDTO[]>([])
const error = ref('')
const loading = ref(false)

watch([() => props.conversationId, () => props.runId], async ([conversationId, runId], _, onCleanup) => {
  events.value = []
  error.value = ''
  loading.value = !!conversationId && !!runId
  if (!conversationId || !runId) return

  let current = true
  onCleanup(() => { current = false })
  try {
    const rows = await RunResultService.GetRunEvents(conversationId, runId)
    if (current) events.value = rows
  } catch (cause: unknown) {
    if (current) error.value = cause instanceof Error ? cause.message : String(cause)
  } finally {
    if (current) loading.value = false
  }
}, { immediate: true })

function typeLabel(t: string) {
  const map: Record<string, string> = {
    delta: '文本', thinking: '思考', tool_call: '工具调用', tool_result: '工具结果',
    interrupt: '审批', usage: '用量', done: '完成', error: '错误',
    goal_progress: 'Goal', subagent_start: '子任务开始', subagent_end: '子任务结束', task_notify: '任务通知',
  }
  return map[t] ?? t
}

function describe(ev: RunEventDTO): string {
  const p = ev.payload as any
  switch (ev.type) {
    case 'delta': return (p?.text ?? '').slice(0, 60)
    case 'tool_call': return `${p?.name ?? ''}`
    case 'tool_result': return `${p?.name ?? ''} → ${String(p?.output ?? '').slice(0, 50)}`
    case 'interrupt': return `审批：${p?.toolName ?? ''}`
    case 'usage': return `in ${p?.inputTokens ?? 0} / out ${p?.outputTokens ?? 0}`
    case 'done': return `状态 ${p?.status ?? ''}`
    case 'error': return p?.message ?? ''
    case 'goal_progress': return `#${p?.turn ?? 0} ${p?.status ?? ''} ${p?.detail ?? ''}`
    case 'subagent_start': return p?.brief ?? ''
    case 'subagent_end': return String(p?.summary ?? '').slice(0, 50)
    case 'task_notify': return `${p?.type ?? ''} ${p?.status ?? ''}`
    default: return ''
  }
}
</script>

<style scoped>
.trajectory-panel-body { min-height: 0; padding: var(--w-space-3); }
.events { display: flex; flex-direction: column; gap: 2px; }
.event {
  display: flex; gap: var(--w-space-2); align-items: baseline;
  font-size: var(--w-font-size-sm); padding: var(--w-space-1) var(--w-space-2);
  border-radius: var(--w-radius-sm);
}
.event:hover { background: var(--w-color-surface-2); }
.ev-time { font-family: var(--w-font-mono); color: var(--w-color-text-3); flex-shrink: 0; }
.ev-type { color: var(--w-color-info-text); flex-shrink: 0; min-width: 56px; }
.ev-error .ev-type { color: var(--w-color-danger-text); }
.ev-done .ev-type { color: var(--w-color-success-text); }
.ev-interrupt .ev-type { color: var(--w-color-warning-text); }
.ev-thinking .ev-type { color: var(--w-color-thinking); }
.ev-desc { color: var(--w-color-text-2); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.empty { color: var(--w-color-text-3); font-size: var(--w-font-size-sm); }
</style>
