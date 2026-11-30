<template>
  <n-drawer v-model:show="visible" :width="480" placement="right">
    <n-drawer-content title="运行轨迹">
      <div class="traj">
        <div class="run-list">
          <span class="run-list-title">近期 Run</span>
          <span
            v-for="id in runIds"
            :key="id"
            class="run-item"
            :class="{ active: id === currentRunId }"
            @click="loadRun(id)"
          >{{ shortId(id) }}</span>
          <span v-if="!runIds.length" class="empty">暂无轨迹</span>
        </div>
        <div class="events">
          <div v-for="ev in events" :key="ev.seq + ev.type" class="event" :class="'ev-' + ev.type">
            <span class="ev-time">{{ ev.createdAt.slice(11) }}</span>
            <span class="ev-type">{{ typeLabel(ev.type) }}</span>
            <span class="ev-desc">{{ describe(ev) }}</span>
          </div>
          <p v-if="currentRunId && !events.length" class="empty">该 Run 无事件</p>
        </div>
      </div>
    </n-drawer-content>
  </n-drawer>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useTrajectoryStore } from '@/stores/trajectory'
import type { RunEventDTO } from '@/api'

const props = defineProps<{ modelValue: boolean; runId?: string | null }>()
const emit = defineEmits<{ (e: 'update:modelValue', v: boolean): void }>()
const traj = useTrajectoryStore()

const visible = computed({
  get: () => props.modelValue,
  set: (v) => emit('update:modelValue', v),
})
const runIds = computed(() => traj.runIds)
const events = computed(() => traj.events)
const currentRunId = computed(() => traj.currentRunId)

watch(visible, async (v) => {
  if (v) {
    await traj.loadEnabled()
    await traj.loadRunIds()
    if (props.runId) await traj.loadRun(props.runId)
  }
})

async function loadRun(id: string) {
  await traj.loadRun(id)
}

function shortId(id: string) {
  return id.length > 16 ? id.slice(0, 8) + '…' + id.slice(-4) : id
}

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
.traj { display: flex; flex-direction: column; gap: var(--w-space-3); height: 100%; }
.run-list { display: flex; flex-wrap: wrap; gap: var(--w-space-1); align-items: center; }
.run-list-title { color: var(--w-color-text-3); font-size: var(--w-font-size-sm); }
.run-item {
  font-family: var(--w-font-mono); font-size: var(--w-font-size-sm);
  padding: 2px var(--w-space-2); border-radius: var(--w-radius-sm);
  background: var(--w-color-surface-2); cursor: pointer;
}
.run-item:hover { background: var(--w-color-primary-soft); }
.run-item.active { background: var(--w-color-primary-soft); color: var(--w-color-primary); }
.events { flex: 1; overflow-y: auto; display: flex; flex-direction: column; gap: 2px; }
.event {
  display: flex; gap: var(--w-space-2); align-items: baseline;
  font-size: var(--w-font-size-sm); padding: var(--w-space-1) var(--w-space-2);
  border-radius: var(--w-radius-sm);
}
.event:hover { background: var(--w-color-surface-2); }
.ev-time { font-family: var(--w-font-mono); color: var(--w-color-text-3); flex-shrink: 0; }
.ev-type { color: var(--w-color-info); flex-shrink: 0; min-width: 56px; }
.ev-error .ev-type { color: var(--w-color-danger); }
.ev-done .ev-type { color: var(--w-color-success); }
.ev-interrupt .ev-type { color: var(--w-color-warning); }
.ev-thinking .ev-type { color: var(--w-color-thinking); }
.ev-desc { color: var(--w-color-text-2); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.empty { color: var(--w-color-text-3); font-size: var(--w-font-size-sm); }
</style>
