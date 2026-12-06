<template>
  <n-popover
    v-if="conversationId && runId"
    v-model:show="show"
    trigger="click"
    placement="bottom-end"
    :show-arrow="false"
    :content-style="{ padding: '0' }"
  >
    <template #trigger>
      <button
        ref="trigger"
        class="todos-trigger"
        type="button"
        :aria-label="triggerLabel"
        :aria-expanded="show"
        :title="triggerLabel"
        @keydown.esc.stop="close"
      >
        <Icon name="list" />
        <span>任务</span>
        <span v-if="items.length" class="todos-count">{{ completed }}/{{ items.length }}</span>
      </button>
    </template>

    <section class="todos-panel" aria-label="本轮任务清单" :aria-busy="loading" @keydown.esc.stop="close">
      <header class="todos-heading">
        <strong>本轮任务</strong>
        <button class="todos-close" type="button" aria-label="关闭任务清单" @click="close">
          <Icon name="close" />
        </button>
      </header>
      <p v-if="error" class="todos-state" role="alert">
        未能读取本轮任务。
        <button type="button" class="todos-retry" @click="reload">重试</button>
      </p>
      <p v-else-if="!items.length" class="todos-state" role="status">
        {{ loading ? '正在读取任务…' : '本轮暂无任务' }}
      </p>
      <ul v-else class="todos-list">
        <li v-for="item in items" :key="item.id" class="todo-row" :data-status="item.status">
          <Icon :name="statusIcon(item.status)" class="todo-indicator" />
          <div class="todo-content">
            <span class="todo-subject">{{ item.subject }}</span>
            <p v-if="detail(item)" class="todo-detail">{{ detail(item) }}</p>
          </div>
          <span class="todo-status">{{ statusLabel(item.status) }}</span>
        </li>
      </ul>
    </section>
  </n-popover>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { RunResultService, type RunWorkItemDTO } from '@/api'
import { useConversationStore } from '@/stores/conversation'
import Icon from './Icon.vue'

const props = defineProps<{
  conversationId: string | null
  runId: string | null
  running?: boolean
}>()

const conversation = useConversationStore()
const trigger = ref<HTMLButtonElement | null>(null)
const show = ref(false)
const items = ref<RunWorkItemDTO[]>([])
const loading = ref(false)
const error = ref(false)
let request = 0

const completed = computed(() => items.value.filter((item) => item.status === 'completed').length)
const triggerLabel = computed(() => items.value.length
  ? `查看本轮任务，已完成 ${completed.value} 项，共 ${items.value.length} 项`
  : '查看本轮任务')

watch([() => props.conversationId, () => props.runId], () => {
  show.value = false
  items.value = []
  error.value = false
  void reload()
}, { immediate: true })

watch(show, (open) => {
  if (open) void reload()
})

watch(() => props.running, (running, previous) => {
  if (previous && !running) void reload()
})

watch(() => conversation.workItemsChanged, (event) => {
  if (event && event.conversationId === props.conversationId && event.runId === props.runId) {
    void reload()
  }
})

onBeforeUnmount(() => { request++ })

async function reload(): Promise<void> {
  const id = ++request
  const { conversationId, runId } = props
  loading.value = !!(conversationId && runId)
  error.value = false
  if (!conversationId || !runId) return
  const current = () => id === request && conversationId === props.conversationId && runId === props.runId

  try {
    const result = await RunResultService.GetRunWorkItems(conversationId, runId)
    if (current()) items.value = result ?? []
  } catch {
    if (!current()) return
    items.value = []
    error.value = true
  } finally {
    if (current()) loading.value = false
  }
}

function close(): void {
  show.value = false
  trigger.value?.focus()
}

function statusLabel(status: string): string {
  if (status === 'completed') return '已完成'
  if (status === 'in_progress') return '进行中'
  return '待处理'
}

function statusIcon(status: string): string {
  if (status === 'completed') return 'check'
  if (status === 'in_progress') return 'activity'
  return 'clock'
}

function detail(item: RunWorkItemDTO): string {
  if (item.status === 'in_progress' && item.activeForm && item.activeForm !== item.subject) return item.activeForm
  return item.description === item.subject ? '' : item.description
}
</script>

<style scoped>
.todos-trigger,
.todos-close {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: var(--w-space-1);
  min-height: 28px;
  border: 0;
  border-radius: var(--w-radius-sm);
  background: transparent;
  color: var(--w-color-text-2);
  font: inherit;
  white-space: nowrap;
  cursor: pointer;
}
.todos-trigger { padding: 0 var(--w-space-2); font-size: var(--w-font-size-sm); }
.todos-close { width: 28px; font-size: var(--w-font-size-lg); }
.todos-trigger:hover,
.todos-trigger[aria-expanded='true'],
.todos-close:hover {
  background: var(--w-color-surface-2);
  color: var(--w-color-text);
}
.todos-trigger:focus-visible,
.todos-close:focus-visible,
.todos-retry:focus-visible {
  outline: 2px solid var(--w-color-primary);
  outline-offset: 1px;
}
.todos-count { color: var(--w-color-text); font-variant-numeric: tabular-nums; }
.todos-panel {
  width: min(340px, calc(100vw - var(--w-space-8)));
  overflow: hidden;
  border: 1px solid var(--w-color-border);
  border-radius: var(--w-radius-md);
  background: var(--w-color-surface);
  box-shadow: var(--w-shadow-pop);
  color: var(--w-color-text);
}
.todos-heading {
  display: flex;
  align-items: center;
  justify-content: space-between;
  min-height: var(--w-page-header-height);
  padding: 0 var(--w-space-2) 0 var(--w-space-3);
  border-bottom: 1px solid var(--w-color-border);
}
.todos-state { margin: 0; padding: var(--w-space-4) var(--w-space-3); color: var(--w-color-text-2); }
.todos-retry {
  border: 0;
  padding: 0;
  background: transparent;
  color: var(--w-color-primary);
  font: inherit;
  text-decoration: underline;
  cursor: pointer;
}
.todos-list { max-height: min(340px, 54vh); margin: 0; padding: 0; overflow: auto; list-style: none; }
.todo-row {
  display: grid;
  grid-template-columns: auto minmax(0, 1fr) auto;
  gap: var(--w-space-2);
  align-items: start;
  padding: var(--w-space-2) var(--w-space-3);
}
.todo-row + .todo-row { border-top: 1px solid var(--w-color-border); }
.todo-indicator { margin-top: var(--w-space-1); color: var(--w-color-text-2); }
.todo-subject { color: var(--w-color-text); font-weight: 500; overflow-wrap: anywhere; }
.todo-detail { margin: 0; color: var(--w-color-text-2); font-size: var(--w-font-size-sm); overflow-wrap: anywhere; }
.todo-status { color: var(--w-color-text-2); font-size: var(--w-font-size-sm); white-space: nowrap; }
.todo-row[data-status='in_progress'] :is(.todo-indicator, .todo-status) { color: var(--w-color-primary); }
.todo-row[data-status='completed'] :is(.todo-indicator, .todo-status) { color: var(--w-color-success); }
</style>
