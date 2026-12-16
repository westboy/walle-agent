<template>
  <section v-if="active && (loading || error || results.length)" class="task-results" aria-label="结果与证据" :aria-busy="loading">
    <h4>结果与证据</h4>
    <p v-if="loading" class="result-state">正在读取结果…</p>
    <p v-else-if="error" class="result-error" role="alert">
      {{ error }}
      <n-button quaternary size="tiny" @click="load">重试</n-button>
    </p>
    <ul v-else-if="results.length" class="result-list">
      <li v-for="result in results" :key="result.id">
        <button v-if="result.kind === 'file' && !result.outsideWorkspace" type="button" class="result-link" @click="openFile(result.path)">
          <Icon name="file-text" />
          <span class="result-title">{{ result.title }}<small v-if="result.timeLabel" class="result-time">{{ result.timeLabel }}</small></span>
          <small>当前文件</small>
        </button>
        <div v-else-if="result.kind === 'file'" class="result-row">
          <Icon name="file-text" />
          <span class="result-title">{{ result.title }}<small v-if="result.timeLabel" class="result-time">{{ result.timeLabel }}</small></span>
          <small>项目外</small>
        </div>
        <button v-else-if="result.kind === 'artifact'" type="button" class="result-link" @click="openArtifact(result)">
          <Icon name="layers" />
          <span class="result-title">{{ result.title }}<small v-if="result.timeLabel" class="result-time">{{ result.timeLabel }}</small></span>
          <small>v{{ result.version }}</small>
        </button>
        <div v-else class="result-validation" :data-tone="result.tone">
          <Icon :name="validationIcon(result.status)" />
          <span class="result-title">{{ result.title }}</span>
          <span class="result-status">{{ result.statusLabel }}</span>
          <p v-if="result.summary" class="result-summary">{{ result.summary }}</p>
        </div>
      </li>
    </ul>
  </section>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { RunResultService, type RunDetailDTO } from '@/api'
import { taskOverviewResults } from '@/composables/taskOverview'
import { useConversationTasksStore } from '@/stores/conversationTasks'
import { useWorkspaceStore } from '@/stores/workspace'
import Icon from './Icon.vue'

const props = defineProps<{ conversationId: string; runId: string; active: boolean }>()
const workspaceStore = useWorkspaceStore()
const taskStore = useConversationTasksStore()
const detail = ref<RunDetailDTO | null>(null)
const loading = ref(false)
const error = ref('')
let requestId = 0

const results = computed(() => taskOverviewResults(detail.value))

watch([() => props.conversationId, () => props.runId], () => {
  detail.value = null
  error.value = ''
  if (props.active) void load()
}, { immediate: true })
watch(() => props.active, (active) => { if (active) void load() })
watch(() => taskStore.lastChanged, (change) => {
  if (props.active && change?.conversationId === props.conversationId && change?.runId === props.runId) {
    void load(true)
  }
})

async function load(keepDetails = false): Promise<void> {
  const conversationId = props.conversationId
  const runId = props.runId
  const request = ++requestId
  if (!keepDetails) {
    detail.value = null
    error.value = ''
  }
  loading.value = !!conversationId && !!runId
  if (!conversationId || !runId) return
  try {
    const next = await RunResultService.GetRunDetail(conversationId, runId)
    if (request !== requestId || conversationId !== props.conversationId || runId !== props.runId) return
    detail.value = next
  } catch (cause: unknown) {
    if (request === requestId && conversationId === props.conversationId && runId === props.runId) {
      error.value = cause instanceof Error ? cause.message : String(cause)
    }
  } finally {
    if (request === requestId) loading.value = false
  }
}

function openFile(path: string): void {
  workspaceStore.openPrimaryFile(path)
}

function openArtifact(result: Extract<ReturnType<typeof taskOverviewResults>[number], { kind: 'artifact' }>): void {
  workspaceStore.openArtifact(result.artifactId, result.version, result.title, result.type)
}

function validationIcon(status: string): string {
  if (status === 'passed') return 'check'
  if (status === 'failed') return 'alert'
  if (status === 'cancelled') return 'square'
  return 'clock'
}
</script>

<style scoped>
.task-results { padding: var(--w-space-2) var(--w-space-3); border-top: 1px solid var(--w-color-border); }
.task-results h4 { margin: 0 0 var(--w-space-1); color: var(--w-color-text-2); font-size: var(--w-font-size-sm); font-weight: 500; }
.result-state, .result-error { margin: 0; color: var(--w-color-text-2); font-size: var(--w-font-size-sm); }
.result-error { display: flex; align-items: center; justify-content: space-between; gap: var(--w-space-2); color: var(--w-color-danger-text); }
.result-list { display: grid; gap: var(--w-space-1); max-height: 132px; margin: 0; padding: 0; overflow: auto; list-style: none; }
.result-list li { min-width: 0; }
.result-link, .result-row, .result-validation {
  display: grid;
  grid-template-columns: auto minmax(0, 1fr) auto;
  align-items: center;
  gap: var(--w-space-2);
  width: 100%;
  min-width: 0;
  padding: var(--w-space-1) 0;
  border: 0;
  background: transparent;
  color: var(--w-color-text-2);
  font: inherit;
  font-size: var(--w-font-size-sm);
  text-align: left;
}
.result-link { cursor: pointer; }
.result-link:hover { color: var(--w-color-link); }
.result-link:focus-visible { outline: 1px solid var(--w-color-primary); outline-offset: 2px; }
.result-title { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.result-time { display: block; color: var(--w-color-text-3); font-size: var(--w-font-size-xs); font-weight: 400; }
.result-link small, .result-row small, .result-status { flex-shrink: 0; color: var(--w-color-text-3); font-size: var(--w-font-size-xs); }
.result-validation[data-tone='success'] > .w-icon { color: var(--w-color-success); }
.result-validation[data-tone='success'] .result-status { color: var(--w-color-success-text); }
.result-validation[data-tone='danger'] > .w-icon { color: var(--w-color-danger); }
.result-validation[data-tone='danger'] .result-status { color: var(--w-color-danger-text); }
.result-validation[data-tone='warning'] > .w-icon { color: var(--w-color-warning); }
.result-validation[data-tone='warning'] .result-status { color: var(--w-color-warning-text); }
.result-summary { grid-column: 1 / -1; margin: 0; color: var(--w-color-text-2); font-size: var(--w-font-size-xs); overflow-wrap: anywhere; }
</style>
