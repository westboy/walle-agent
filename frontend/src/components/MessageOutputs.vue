/* MessageOutputs：助手消息中的生成文件与固定产物版本卡片。 */
<template>
  <div v-if="error" class="message-outputs-error" role="alert">
    <Icon name="alert" />
    <span>未能读取本次生成的文件。</span>
    <button type="button" @click="emit('retry')">重试</button>
  </div>
  <section v-else-if="changes.length" class="change-summary" aria-label="本轮文件变更">
    <header>
      <button type="button" class="fold" :aria-expanded="!folded" @click="folded = !folded">
        <Icon :name="folded ? 'chevron-right' : 'chevron-down'" />
        {{ changeSummaryLabel }}
      </button>
      <DiffCount v-if="total" v-bind="total" />
      <button v-if="canUndo" type="button" class="undo" @click="emit('undo')">撤销本轮</button>
      <button type="button" class="open-changes" @click="workspaceStore.openRunDiff(runId)">查看变更</button>
    </header>
    <p v-if="blocked" class="undo-note">{{ blocked }}</p>
    <div v-if="!folded" class="change-files">
      <button v-for="item in visibleFiles" :key="item.id" type="button" class="change-file"
        :aria-current="selected === item.path" :title="item.path" @click="workspaceStore.openRunDiff(runId, item.path)">
        <Icon :name="item.icon" />
        <span class="output-main">
          <span class="output-title">{{ item.path.split('/').pop() }}</span>
          <span v-if="item.path.includes('/')" class="output-meta">{{ item.path.slice(0, item.path.lastIndexOf('/') + 1) }}</span>
        </span>
        <span v-if="undoLabel(item.file.undoState)" class="output-meta" :class="{ blocked: undoBlocker(item.file.undoState) }">{{ undoLabel(item.file.undoState) }}</span>
        <DiffCount v-if="hasPatch(item.file)" :added="item.file.added" :removed="item.file.removed" />
        <span v-else class="output-meta">{{ item.file.diffState === 'unchanged' ? '无变化' : '无快照' }}</span>
        <Icon name="chevron-right" class="output-open" />
      </button>
      <button v-if="changes.length > 5" type="button" class="more" @click="expanded = !expanded">
        {{ expanded ? '收起列表' : '展开其余 ' + (changes.length - 5) + ' 个文件' }}
      </button>
    </div>
  </section>
  <ul v-if="!error && outputs.length" class="message-outputs" aria-label="本次生成的文件">
    <li v-if="!changes.length && canUndo && outputs.length > 1" class="undo-exports">
      <button type="button" class="undo" @click="emit('undo')">撤销本轮</button>
    </li>
    <li v-for="item in outputs" :key="item.id" class="delivery">
      <button
        v-if="item.kind === 'artifact' || !item.outsideWorkspace"
        type="button"
        class="message-output"
        :aria-label="openLabel(item)"
        @click="open(item)"
      >
        <span class="output-icon"><Icon :name="item.icon" /></span>
        <span class="output-main">
          <span class="output-title" :title="item.title">{{ item.title }}</span>
          <span class="output-meta">{{ metaLabel(item) }}</span>
        </span>
        <Icon name="chevron-right" class="output-open" />
      </button>
      <div v-else class="message-output is-disabled" title="项目外文件无法从右侧工作区打开">
        <span class="output-icon"><Icon :name="item.icon" /></span>
        <span class="output-main">
          <span class="output-title" :title="item.title">{{ item.title }}</span>
          <span class="output-meta">{{ metaLabel(item) }}</span>
        </span>
        <span class="output-note">项目外文件</span>
      </div>
      <template v-if="item.kind === 'file' && !item.outsideWorkspace">
        <button v-if="item.file.undoState === 'available'" type="button" class="undo" :aria-label="'撤销 ' + item.path" @click="emit('undo', item.path)">撤销</button>
        <small v-else-if="undoLabel(item.file.undoState)" class="output-note" :title="undoBlocker(item.file.undoState)">{{ undoLabel(item.file.undoState) }}</small>
      </template>
    </li>
  </ul>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { useWorkspaceStore } from '@/stores/workspace'
import { hasPatch, isReviewFile, undoLabel, undoBlocker, type MessageOutputItem } from '@/composables/messageOutputs'
import DiffCount from './DiffCount.vue'
import Icon from './Icon.vue'

const props = defineProps<{ items: MessageOutputItem[]; runId: string; error?: string }>()
const emit = defineEmits<{ (e: 'retry'): void; (e: 'undo', path?: string): void }>()
const workspaceStore = useWorkspaceStore()
const folded = ref(false)
const expanded = ref(false)
const blocked = computed(() => {
  const item = props.items.find(item => item.kind === 'file' && undoBlocker(item.file.undoState))
  if (item?.kind !== 'file') return ''
  return props.items.some(other => other.kind === 'file' && other.file.undoState === 'available')
    ? '部分文件无法安全撤销。其他文件仍可单独撤销。'
    : undoBlocker(item.file.undoState)
})
const canUndo = computed(() => !blocked.value && props.items.some(item => item.kind === 'file' && !item.outsideWorkspace && item.file.undoState === 'available'))
const changes = computed(() => props.items.filter((item): item is Extract<MessageOutputItem, { kind: 'file' }> =>
  !!props.runId && item.kind === 'file' && isReviewFile(item.file)))
const outputs = computed(() => props.items.filter(item => item.kind === 'artifact' || !props.runId || !isReviewFile(item.file)))
const visibleFiles = computed(() => expanded.value ? changes.value : changes.value.slice(0, 5))
const changeSummaryLabel = computed(() => changes.value.every(({ file }) => hasPatch(file))
  ? `新增/修改 ${changes.value.length} 个文件`
  : `已写入 ${changes.value.length} 个文件`)
const selected = computed(() => {
  const tab = workspaceStore.activeTab
  return workspaceStore.open && tab?.kind === 'diff' && tab.runId === props.runId ? tab.path : ''
})
const total = computed(() => {
  if (!changes.value.every(({ file }) => hasPatch(file) || file.diffState === 'unchanged')) return null
  return changes.value.reduce((sum, { file }) => ({
    added: sum.added + (file.added ?? 0), removed: sum.removed + (file.removed ?? 0),
  }), { added: 0, removed: 0 })
})

function metaLabel(item: MessageOutputItem): string {
  const version = item.kind === 'artifact' ? ` · v${item.version}` : ''
  return `${item.label}${version} · ${item.timeLabel}`
}

function openLabel(item: MessageOutputItem): string {
  const version = item.kind === 'artifact' ? `，版本 ${item.version}` : ''
  return `打开${item.kind === 'artifact' ? '产物' : '文件'}：${item.title}，${item.label}${version}`
}

function open(item: MessageOutputItem): void {
  if (item.kind === 'artifact') {
    workspaceStore.openArtifact(item.artifactId, item.version, item.title, item.label)
  } else if (!item.outsideWorkspace) {
    workspaceStore.openPrimaryFile(item.path)
  }
}
</script>

<style scoped>
.change-summary { border: 1px solid var(--w-color-border); border-radius: var(--w-radius-md); margin-top: var(--w-space-3); overflow: hidden; }
.change-summary header, .change-summary button { display: flex; align-items: center; gap: var(--w-space-2); }
.change-summary header { padding: var(--w-space-2) var(--w-space-3); flex-wrap: wrap; background: var(--w-color-surface-2); }
.change-summary button { border: 0; background: transparent; color: inherit; cursor: pointer; font: inherit; font-size: var(--w-font-size-sm); text-align: left; padding: 4px 0; }
.change-summary button:focus-visible { outline: 2px solid var(--w-color-primary); outline-offset: -2px; }
.change-summary .fold { font-weight: 600; }
.change-summary .open-changes, .change-summary .more { margin-left: auto; color: var(--w-color-link); }
.change-summary .undo, .message-outputs .undo { margin-left: auto; color: var(--w-color-text-2); background: transparent; border: 0; white-space: nowrap; font-size: var(--w-font-size-sm); cursor: pointer; }
.change-summary .undo:hover, .message-outputs .undo:hover { color: var(--w-color-danger-text); }
.change-summary .undo + .open-changes { margin-left: var(--w-space-1); }
.undo-note { margin: 0; padding: var(--w-space-2) var(--w-space-3); color: var(--w-color-text-2); font-size: var(--w-font-size-sm); }
.change-file .blocked { color: var(--w-color-warning-text); }
.delivery, .undo-exports { display: flex; align-items: center; gap: var(--w-space-2); min-width: 0; }
.delivery .message-output { min-width: 0; }
.change-summary .more { margin-right: auto; }
.change-files { padding: 4px; border-top: 1px solid var(--w-color-border); }
.change-summary .change-file { width: 100%; padding: var(--w-space-2); border-radius: var(--w-radius-sm); }
.change-file:hover, .change-file[aria-current="true"] { background: var(--w-color-primary-soft); }
.change-file .output-title { font-size: var(--w-font-size-sm); font-weight: 500; }
.change-file .output-meta { font-size: var(--w-font-size-xs); white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
.change-file .w-icon { flex-shrink: 0; }
.message-outputs { display: grid; gap: var(--w-space-2); list-style: none; margin: var(--w-space-3) 0 0; padding: 0; }
.message-output {
  display: flex;
  align-items: center;
  gap: var(--w-space-3);
  width: 100%;
  min-height: 56px;
  padding: var(--w-space-3);
  border: 1px solid var(--w-color-border);
  border-radius: var(--w-radius-md);
  background: var(--w-color-surface);
  color: inherit;
  font: inherit;
  text-align: left;
  cursor: pointer;
  transition: border-color 0.15s ease, background-color 0.15s ease;
}
.message-output:hover { border-color: var(--w-color-primary); background: var(--w-color-primary-soft); }
.message-output:focus-visible { outline: 1px solid var(--w-color-primary); outline-offset: 2px; }
.output-icon {
  display: grid;
  place-items: center;
  width: 32px;
  height: 32px;
  flex-shrink: 0;
  border-radius: var(--w-radius-sm);
  background: var(--w-color-primary-soft);
  color: var(--w-color-primary);
  font-size: 18px;
}
.output-main { display: flex; flex: 1; min-width: 0; flex-direction: column; gap: 2px; }
.output-title { overflow: hidden; color: var(--w-color-text); font-size: var(--w-font-size); font-weight: 600; text-overflow: ellipsis; white-space: nowrap; }
.output-meta { color: var(--w-color-text-3); font-size: var(--w-font-size-sm); }
.output-open { color: var(--w-color-text-3); font-size: 16px; }
.message-output:hover .output-open { color: var(--w-color-link); }
.message-output.is-disabled { cursor: default; }
.is-disabled .output-icon { background: var(--w-color-surface-2); color: var(--w-color-text-3); }
.output-note { flex-shrink: 0; color: var(--w-color-text-3); font-size: var(--w-font-size-sm); }
.message-outputs-error { display: flex; align-items: center; gap: var(--w-space-2); margin-top: var(--w-space-3); color: var(--w-color-text-2); font-size: var(--w-font-size-sm); }
.message-outputs-error button { padding: 2px 4px; border: 0; border-radius: var(--w-radius-sm); background: transparent; color: var(--w-color-link); font: inherit; cursor: pointer; }
.message-outputs-error button:focus-visible { outline: 1px solid var(--w-color-primary); outline-offset: 2px; }
</style>
