/* FileChangeCard：执行过程中展示单次文件写入的累计摘要，差异正文仅在展开时读取。 */
<template>
  <article class="file-change" :data-path="file.relativePath">
    <div class="change-head">
      <button
        v-if="canReview"
        type="button"
        class="change-toggle"
        :aria-expanded="expanded"
        :title="file.relativePath"
        @click="toggleDiff"
      >
        <Icon :name="file.recorded ? 'check' : 'info'" class="change-icon" :class="{ muted: !file.recorded }" />
        <span v-if="!hideLabel" class="change-label">{{ label }}</span>
        <strong class="change-name">{{ name }}</strong>
        <span v-if="dir" class="change-dir">{{ dir }}</span>
        <DiffCount :added="file.added" :removed="file.removed" />
        <Icon :name="expanded ? 'chevron-down' : 'chevron-right'" class="change-chevron" />
      </button>
      <div v-else class="change-toggle is-static">
        <Icon :name="file.recorded ? 'check' : 'info'" class="change-icon" :class="{ muted: !file.recorded }" />
        <span v-if="!hideLabel" class="change-label">{{ label }}</span>
        <strong class="change-name" :title="file.relativePath">{{ name }}</strong>
        <span v-if="dir" class="change-dir">{{ dir }}</span>
      </div>
      <button v-if="!canReview" type="button" class="change-link" @click="openFile">打开文件</button>
      <button
        v-else-if="undoAvailable"
        type="button"
        class="change-link undo"
        :aria-label="'撤销 ' + file.relativePath"
        @click="emit('undo', file.relativePath)"
      >撤销</button>
    </div>
    <p v-if="notice" class="change-notice">{{ notice }}</p>
    <p v-if="actionError" class="action-error" role="alert">{{ actionError }}</p>
    <div v-if="hasOpened && canReview" v-show="expanded" class="diff-panel">
      <p v-if="stale" class="diff-stale" role="status">
        文件已有新写入，下方仍是上次读取的差异。
        <button type="button" @click="refreshDiff">刷新差异</button>
      </p>
      <DiffBody :key="diffKey" :conversation-id="conversationId" :file="reviewFile" :run-id="runId" />
      <div class="change-actions">
        <button type="button" @click="openFile">打开文件</button>
        <button type="button" @click="openChanges">在变更中查看</button>
      </div>
    </div>
  </article>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import type { RunFileDTO } from '@/api'
import {
  documentPresentation,
  fileChangeLabel,
  fileChangeNotice,
  fileChangeVersion,
  hasPatch,
  openMessageOutputFile,
  type FileChangeSummary,
  type FileOutputItem,
} from '@/composables/messageOutputs'
import type { ReviewFile } from '@/composables/reviewDiff'
import { useWorkspaceStore } from '@/stores/workspace'
import DiffBody from './DiffBody.vue'
import DiffCount from './DiffCount.vue'
import Icon from './Icon.vue'

const props = defineProps<{
  conversationId: string
  runId: string
  file: FileChangeSummary
  running: boolean
  hideLabel?: boolean
}>()
const emit = defineEmits<{ (e: 'undo', path: string): void }>()
const workspace = useWorkspaceStore()
const expanded = ref(false)
const hasOpened = ref(false)
const stale = ref(false)
const diffKey = ref(0)
const loadedVersion = ref('')
const actionError = ref('')
const label = computed(() => fileChangeLabel(props.file))
const notice = computed(() => fileChangeNotice(props.file))
const name = computed(() => props.file.relativePath.split('/').pop() || props.file.relativePath)
const dir = computed(() => {
  const index = props.file.relativePath.lastIndexOf('/')
  return index >= 0 ? props.file.relativePath.slice(0, index + 1) : ''
})
const canReview = computed(() => props.file.recorded && props.file.source === 'file_write' &&
  !props.file.outsideWorkspace && hasPatch(props.file))
const undoAvailable = computed(() => !props.running && props.file.undoState === 'available')
const reviewFile = computed<ReviewFile>(() => ({
  path: props.file.relativePath,
  category: 'snapshot',
  status: props.file.diffState === 'added' ? 'A' : 'M',
  added: props.file.added,
  removed: props.file.removed,
}))

watch(() => fileChangeVersion(props.file), (version) => {
  if (hasOpened.value && version !== loadedVersion.value) stale.value = true
})

function toggleDiff(): void {
  if (!canReview.value) return
  if (!hasOpened.value) {
    hasOpened.value = true
    loadedVersion.value = fileChangeVersion(props.file)
    stale.value = false
  }
  expanded.value = !expanded.value
}

function refreshDiff(): void {
  loadedVersion.value = fileChangeVersion(props.file)
  stale.value = false
  diffKey.value += 1
}

function openChanges(): void {
  workspace.openRunDiff(props.runId, props.file.relativePath)
}

async function openFile(): Promise<void> {
  actionError.value = ''
  const presentation = documentPresentation(props.file.relativePath)
  const file = {
    ...props.file,
    workspacePath: '',
    createdAt: props.file.createdAt ?? '',
  } as RunFileDTO
  const item: FileOutputItem = {
    id: `file:${props.file.relativePath}`,
    kind: 'file',
    file,
    title: props.file.relativePath,
    path: props.file.relativePath,
    createdAt: file.createdAt,
    timeLabel: file.createdAt,
    outsideWorkspace: props.file.outsideWorkspace,
    ...presentation,
  }
  const error = await openMessageOutputFile(item, { conversationId: props.conversationId }, path => workspace.openPrimaryFile(path))
  if (error) actionError.value = error
}
</script>

<style scoped>
.file-change { min-width: 0; }
.change-head { display: flex; align-items: center; gap: var(--w-space-2); min-width: 0; }
.change-toggle {
  display: flex;
  flex: 1 1 auto;
  align-items: center;
  gap: var(--w-space-2);
  min-width: 0;
  min-height: 30px;
  padding: 2px 0;
  border: 0;
  border-radius: var(--w-radius-sm);
  background: transparent;
  color: var(--w-color-text-2);
  font: inherit;
  font-size: var(--w-font-size-sm);
  text-align: left;
}
button.change-toggle { cursor: pointer; }
button.change-toggle:hover .change-name { color: var(--w-color-link); }
button.change-toggle:focus-visible, .change-link:focus-visible { outline: 1px solid var(--w-color-primary); outline-offset: 2px; }
.change-icon { flex-shrink: 0; color: var(--w-color-success-text); }
.change-icon.muted { color: var(--w-color-text-3); }
.change-label { flex-shrink: 0; }
.change-name { min-width: 0; overflow: hidden; color: var(--w-color-text); font-family: var(--w-font-mono); font-weight: 500; text-overflow: ellipsis; white-space: nowrap; }
.change-dir { min-width: 0; overflow: hidden; color: var(--w-color-text-3); font-size: var(--w-font-size-xs); text-overflow: ellipsis; white-space: nowrap; }
.change-toggle .diff-count { margin-inline-start: auto; }
.change-chevron { flex-shrink: 0; color: var(--w-color-text-3); font-size: 14px; }
.change-link { flex-shrink: 0; padding: 2px 0; border: 0; background: transparent; color: var(--w-color-link); font: inherit; font-size: var(--w-font-size-sm); cursor: pointer; }
.change-link.undo { color: var(--w-color-danger-text); }
.change-notice { margin: 0; padding-inline-start: var(--w-space-6); color: var(--w-color-text-2); font-size: var(--w-font-size-xs); line-height: 1.5; overflow-wrap: anywhere; }
.action-error { margin: 0; padding-inline-start: var(--w-space-6); color: var(--w-color-danger-text); font-size: var(--w-font-size-sm); }
.diff-panel { margin: var(--w-space-1) 0 var(--w-space-2); border: 1px solid var(--w-color-border); border-radius: var(--w-radius-sm); overflow: hidden; }
.diff-panel :deep(.code) { max-height: 320px; overflow: auto; }
.change-actions { display: flex; align-items: center; flex-wrap: wrap; gap: var(--w-space-1) var(--w-space-3); padding: var(--w-space-2) var(--w-space-3); }
.change-actions button, .diff-stale button { padding: 2px 0; border: 0; background: transparent; color: var(--w-color-link); font: inherit; font-size: var(--w-font-size-sm); cursor: pointer; }
.change-actions button:focus-visible, .diff-stale button:focus-visible { outline: 1px solid var(--w-color-primary); outline-offset: 2px; }
.diff-stale { margin: 0; padding: var(--w-space-2); background: var(--w-color-surface-2); color: var(--w-color-warning-text); font-size: var(--w-font-size-xs); }
@media (max-width: 640px) {
  .change-dir { display: none; }
}
</style>
