/* MessageOutputs：助手消息中的生成文件与固定产物版本卡片。 */
<template>
  <div v-if="error" class="message-outputs-error" role="alert">
    <Icon name="alert" />
    <span>未能读取本次生成的文件。</span>
    <button type="button" @click="emit('retry')">重试</button>
  </div>
  <section v-if="changes.length" class="change-summary" aria-label="本轮文件变更">
    <header>
      <button type="button" class="fold" :aria-expanded="!folded" @click="folded = !folded">
        <Icon :name="folded ? 'chevron-right' : 'chevron-down'" />
        {{ changeSummaryLabel }}
      </button>
      <DiffCount v-if="total" v-bind="total" />
      <span v-if="undoLater" class="undo-later">结束后可撤销</span>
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
        <span v-else class="output-meta">无快照</span>
        <Icon name="chevron-right" class="output-open" />
      </button>
      <button v-if="changes.length > 5" type="button" class="more" @click="expanded = !expanded">
        {{ expanded ? '收起列表' : '展开其余 ' + (changes.length - 5) + ' 个文件' }}
      </button>
    </div>
  </section>
  <div v-if="unrecorded.length" class="change-warning" role="status">
    <Icon name="alert" />
    <div>
      <strong>部分文件已写入，但变更记录暂不可用</strong>
      <p class="change-warning-paths">{{ unrecordedPaths }}</p>
      <p>文件内容不受影响，本次会话暂不提供差异和撤销。</p>
    </div>
  </div>
  <ul v-if="!error && outputs.length" class="message-outputs" aria-label="本次生成的文件">
    <li class="outputs-heading">
      <span>本次生成</span>
      <span>{{ outputs.length }} 项</span>
    </li>
    <li v-if="!changes.length && canUndo && outputs.length > 1" class="undo-exports">
      <button type="button" class="undo" @click="emit('undo')">撤销本轮</button>
    </li>
    <li v-for="item in outputs" :key="item.id" class="delivery">
      <button
        v-if="item.kind === 'artifact' || !item.outsideWorkspace"
        type="button"
        class="message-output"
        :aria-label="openLabel(item)"
        :title="outputTooltip(item)"
        :disabled="!!busyOutputId"
        @click="open(item)"
      >
        <span class="output-icon"><Icon :name="item.icon" /></span>
        <span class="output-main">
          <span class="output-title" :title="outputTooltip(item)">{{ outputTitle(item) }}</span>
          <span class="output-meta">{{ metaLabel(item) }}</span>
        </span>
        <Icon name="chevron-right" class="output-open" />
      </button>
      <div v-else class="message-output is-disabled" title="项目外文件无法从右侧工作区打开">
        <span class="output-icon"><Icon :name="item.icon" /></span>
        <span class="output-main">
          <span class="output-title" :title="item.title">{{ outputTitle(item) }}</span>
          <span class="output-meta">{{ metaLabel(item) }}</span>
        </span>
        <span class="output-note">项目外文件</span>
      </div>
      <template v-if="item.kind === 'file' && !item.outsideWorkspace">
        <button v-if="!running && item.file.source === 'file_write' && item.file.undoState === 'available'" type="button" class="undo" :aria-label="'撤销 ' + item.path" @click="emit('undo', item.path)">撤销</button>
        <small v-else-if="!running && item.file.source === 'file_write' && undoLabel(item.file.undoState)" class="output-note" :title="undoBlocker(item.file.undoState)">{{ undoLabel(item.file.undoState) }}</small>
        <div v-if="canShowOutputSideAction(item)" class="output-menu-wrap">
          <button
            type="button"
            class="output-menu-trigger"
            :class="{ 'is-exported': exportedId === item.id }"
            :disabled="busyOutputId !== null"
            :aria-label="'更多操作 ' + item.path"
            :title="exportedId === item.id ? '已导出，更多操作' : '更多操作'"
            aria-haspopup="menu"
            :aria-expanded="openMenuId === item.id"
            @click.stop="toggleOutputMenu(item.id)"
          >
            <Icon :name="exportedId === item.id ? 'check' : 'dots'" />
          </button>
          <div
            v-show="openMenuId === item.id"
            class="output-menu"
            role="menu"
            :aria-label="'文件操作 ' + item.path"
            @click.stop
          >
            <button type="button" role="menuitem" data-action="export"
              :disabled="busyOutputId !== null" @click="onExport(item); closeOutputMenu()">
              <Icon name="download" />
              <span>{{ busyAction === 'export' && busyOutputId === item.id ? '导出中…' : '另存为' }}</span>
            </button>
            <button type="button" role="menuitem" data-action="reveal"
              :disabled="busyOutputId !== null" @click="onReveal(item); closeOutputMenu()">
              <Icon name="folder" />
              <span>在文件夹中</span>
            </button>
          </div>
        </div>
      </template>
    </li>
  </ul>
  <p v-if="actionError" class="message-outputs-error" role="alert">{{ actionError }}</p>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { useWorkspaceStore } from '@/stores/workspace'
import {
  canShowOutputSideAction,
  exportMessageOutputFile,
  hasPatch,
  isReviewFile,
  openMessageOutputFile,
  revealMessageOutputFile,
  undoLabel,
  undoBlocker,
  type DeliverableActionDeps,
  type FileChangeSummary,
  type MessageOutputItem,
} from '@/composables/messageOutputs'
import DiffCount from './DiffCount.vue'
import Icon from './Icon.vue'

const props = withDefaults(defineProps<{
  items: MessageOutputItem[]
  runId: string
  conversationId?: string | null
  error?: string
  running?: boolean
  unrecorded?: FileChangeSummary[]
}>(), { running: false, unrecorded: () => [] })
const emit = defineEmits<{ (e: 'retry'): void; (e: 'undo', path?: string): void }>()
const workspaceStore = useWorkspaceStore()
const folded = ref(true)
const expanded = ref(false)
const busyOutputId = ref<string | null>(null)
const busyAction = ref<'open' | 'export' | 'reveal' | null>(null)
const exportedId = ref<string | null>(null)
const openMenuId = ref<string | null>(null)
const actionError = ref('')
const conversationId = computed(() => props.conversationId || workspaceStore.activeConversationId || '')
const actionDeps = computed<DeliverableActionDeps>(() => ({ conversationId: conversationId.value }))
const blocked = computed(() => {
  const item = props.items.find(item => item.kind === 'file' && item.file.source === 'file_write' && undoBlocker(item.file.undoState))
  if (item?.kind !== 'file') return ''
  return props.items.some(other => other.kind === 'file' && other.file.source === 'file_write' && other.file.undoState === 'available')
    ? '部分文件不能撤销，其余可单独撤销。'
    : undoBlocker(item.file.undoState)
})
const canUndo = computed(() => !props.running && !blocked.value && props.items.some(item => item.kind === 'file' && !item.outsideWorkspace && item.file.source === 'file_write' && item.file.undoState === 'available'))
const changes = computed(() => props.items.filter((item): item is Extract<MessageOutputItem, { kind: 'file' }> =>
  !!props.runId && item.kind === 'file' && isReviewFile(item.file) && item.file.diffState !== 'unchanged'))
const outputs = computed(() => props.items.filter(item => item.kind === 'artifact' || !props.runId || !isReviewFile(item.file)))
const visibleFiles = computed(() => expanded.value ? changes.value : changes.value.slice(0, 5))
const unrecordedPaths = computed(() => props.unrecorded.map(file => file.relativePath).join('、'))
const changeSummaryLabel = computed(() => props.running
  ? `本轮文件变更 · ${changes.value.length} 个文件`
  : changes.value.every(({ file }) => hasPatch(file))
    ? `新增/修改 ${changes.value.length} 个文件`
    : `已写入 ${changes.value.length} 个文件`)
const selected = computed(() => {
  const tab = workspaceStore.activeTab
  return workspaceStore.open && tab?.kind === 'diff' && tab.runId === props.runId ? tab.path : ''
})
const total = computed(() => {
  if (!changes.value.every(({ file }) => hasPatch(file))) return null
  return changes.value.reduce((sum, { file }) => ({
    added: sum.added + (file.added ?? 0), removed: sum.removed + (file.removed ?? 0),
  }), { added: 0, removed: 0 })
})
// 运行中不逐张卡片重复「结束后可撤销」，只在汇总行提示一次。
const undoLater = computed(() => props.running && changes.value.some(({ file }) => hasPatch(file)))

function metaLabel(item: MessageOutputItem): string {
  const version = item.kind === 'artifact' ? ` · v${item.version}` : ''
  return `${item.label}${version} · ${item.timeLabel}`
}

function openLabel(item: MessageOutputItem): string {
  const version = item.kind === 'artifact' ? `，版本 ${item.version}` : ''
  return `打开${item.kind === 'artifact' ? '产物' : '文件'}：${item.title}，${item.label}${version}`
}

function outputTitle(item: MessageOutputItem): string {
  return item.kind === 'file' ? (item.path.split('/').pop() || item.path) : item.title
}

function outputTooltip(item: MessageOutputItem): string {
  return item.kind === 'file' ? item.path : item.title
}

function toggleOutputMenu(id: string): void {
  openMenuId.value = openMenuId.value === id ? null : id
}

function closeOutputMenu(): void {
  openMenuId.value = null
}

function handleGlobalKeydown(event: KeyboardEvent): void {
  if (event.key === 'Escape') closeOutputMenu()
}

onMounted(() => {
  document.addEventListener('click', closeOutputMenu)
  document.addEventListener('keydown', handleGlobalKeydown)
})
onBeforeUnmount(() => {
  document.removeEventListener('click', closeOutputMenu)
  document.removeEventListener('keydown', handleGlobalKeydown)
})

async function performOutputAction(item: MessageOutputItem, action: 'open' | 'export' | 'reveal', run: () => Promise<string | null>): Promise<void> {
  if (busyOutputId.value) return
  busyOutputId.value = item.id
  busyAction.value = action
  actionError.value = ''
  if (action === 'export') exportedId.value = null
  try {
    const error = await run()
    if (error) actionError.value = error
  } finally {
    if (busyOutputId.value === item.id) {
      busyOutputId.value = null
      busyAction.value = null
    }
  }
}

async function open(item: MessageOutputItem): Promise<void> {
  if (item.kind === 'artifact') {
    workspaceStore.openArtifact(item.artifactId, item.version, item.title, item.label)
    return
  }
  if (item.outsideWorkspace) return
  await performOutputAction(item, 'open', () => openMessageOutputFile(
    item,
    actionDeps.value,
    path => workspaceStore.openPrimaryFile(path),
  ))
}

async function onExport(item: MessageOutputItem): Promise<void> {
  if (item.kind !== 'file') return
  await performOutputAction(item, 'export', async () => {
    const result = await exportMessageOutputFile(item, actionDeps.value)
    if (result.exported) exportedId.value = item.id
    return result.error
  })
}

async function onReveal(item: MessageOutputItem): Promise<void> {
  if (item.kind !== 'file') return
  await performOutputAction(item, 'reveal', () => revealMessageOutputFile(item, actionDeps.value))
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
.change-summary .undo-later { color: var(--w-color-text-3); font-size: var(--w-font-size-xs); white-space: nowrap; }
.undo-note { margin: 0; padding: var(--w-space-2) var(--w-space-3); color: var(--w-color-text-2); font-size: var(--w-font-size-sm); }
.change-file .blocked { color: var(--w-color-warning-text); }
.delivery, .undo-exports { display: flex; align-items: center; gap: var(--w-space-2); min-width: 0; }
.delivery { position: relative; }
.delivery .message-output { min-width: 0; }
.change-summary .more { margin-right: auto; }
.change-files { padding: 4px; border-top: 1px solid var(--w-color-border); }
.change-summary .change-file { width: 100%; padding: var(--w-space-2); border-radius: var(--w-radius-sm); }
.change-file:hover, .change-file[aria-current="true"] { background: var(--w-color-primary-soft); }
.change-file .output-title { font-size: var(--w-font-size-sm); font-weight: 500; }
.change-file .output-meta { font-size: var(--w-font-size-xs); white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
.change-file .w-icon { flex-shrink: 0; }
.message-outputs { display: grid; gap: 6px; list-style: none; margin: var(--w-space-3) 0 0; padding: 0; }
.outputs-heading { display: flex; align-items: center; justify-content: space-between; padding: 0 2px; color: var(--w-color-text-3); font-size: var(--w-font-size-xs); }
.message-output {
  display: flex;
  flex: 1;
  align-items: center;
  gap: 10px;
  width: auto;
  min-width: 0;
  min-height: 48px;
  padding: 8px 10px;
  border: 1px solid var(--w-color-border);
  border-radius: var(--w-radius-sm);
  background: var(--w-color-surface);
  color: inherit;
  font: inherit;
  text-align: left;
  cursor: pointer;
  transition: border-color 0.15s ease, background-color 0.15s ease;
}
.message-output:hover:not(:disabled) { border-color: var(--w-color-primary); background: var(--w-color-primary-soft); }
.message-output:disabled { cursor: default; }
.output-menu-wrap { position: relative; flex-shrink: 0; margin-left: auto; }
.undo + .output-menu-wrap, .output-note + .output-menu-wrap { margin-left: 0; }
.output-menu-trigger {
  display: grid;
  place-items: center;
  width: 28px;
  height: 28px;
  padding: 0;
  border: 0;
  border-radius: var(--w-radius-sm);
  background: transparent;
  color: var(--w-color-text-3);
  cursor: pointer;
}
.output-menu-trigger:hover:not(:disabled), .output-menu-trigger[aria-expanded="true"] { background: var(--w-color-surface-2); color: var(--w-color-link); }
.output-menu-trigger.is-exported { color: var(--w-color-success-text); }
.output-menu-trigger:disabled { opacity: 0.5; cursor: default; }
.output-menu-trigger:focus-visible { outline: 1px solid var(--w-color-primary); outline-offset: 2px; }
.output-menu {
  position: absolute;
  top: calc(100% + 4px);
  right: 0;
  z-index: 20;
  min-width: 144px;
  padding: 4px;
  border: 1px solid var(--w-color-border);
  border-radius: var(--w-radius-md);
  background: var(--w-color-surface);
  box-shadow: 0 8px 24px rgb(0 0 0 / 14%);
}
.output-menu button { display: flex; align-items: center; gap: 8px; width: 100%; padding: 7px 9px; border: 0; border-radius: var(--w-radius-sm); background: transparent; color: var(--w-color-text); font: inherit; font-size: var(--w-font-size-sm); text-align: left; cursor: pointer; }
.output-menu button:hover:not(:disabled) { background: var(--w-color-surface-2); color: var(--w-color-link); }
.output-menu button:disabled { opacity: 0.5; cursor: default; }
.output-menu button:focus-visible { outline: 1px solid var(--w-color-primary); outline-offset: -1px; }
.output-menu .w-icon { flex-shrink: 0; color: var(--w-color-text-3); }
.message-output:focus-visible { outline: 1px solid var(--w-color-primary); outline-offset: 2px; }
.output-icon {
  display: grid;
  place-items: center;
  width: 28px;
  height: 28px;
  flex-shrink: 0;
  border-radius: var(--w-radius-sm);
  background: var(--w-color-primary-soft);
  color: var(--w-color-primary);
  font-size: 16px;
}
.output-main { display: flex; flex: 1; min-width: 0; flex-direction: column; gap: 2px; }
.output-title { overflow: hidden; color: var(--w-color-text); font-size: var(--w-font-size-sm); font-weight: 600; text-overflow: ellipsis; white-space: nowrap; }
.output-meta { overflow: hidden; color: var(--w-color-text-3); font-size: var(--w-font-size-xs); text-overflow: ellipsis; white-space: nowrap; }
.output-open { flex-shrink: 0; color: var(--w-color-text-3); font-size: 14px; }
.message-output:hover .output-open { color: var(--w-color-link); }
.message-output.is-disabled { cursor: default; }
.is-disabled .output-icon { background: var(--w-color-surface-2); color: var(--w-color-text-3); }
.output-note { flex-shrink: 0; color: var(--w-color-text-3); font-size: var(--w-font-size-sm); }
@media (max-width: 640px) {
  .delivery { gap: 4px; }
  .message-output { gap: 8px; padding: 7px 8px; }
  .output-icon, .output-menu-trigger { width: 26px; height: 26px; }
  .output-open { display: none; }
}
.change-warning { display: flex; align-items: flex-start; gap: var(--w-space-2); margin-top: var(--w-space-3); padding: var(--w-space-2) var(--w-space-3); border: 1px solid var(--w-color-warning); border-radius: var(--w-radius-md); background: var(--w-color-surface-2); color: var(--w-color-warning-text); font-size: var(--w-font-size-sm); }
.change-warning .w-icon { flex-shrink: 0; margin-top: 2px; }
.change-warning p { margin: 4px 0 0; overflow-wrap: anywhere; }
.message-outputs-error { display: flex; align-items: center; gap: var(--w-space-2); margin-top: var(--w-space-3); color: var(--w-color-text-2); font-size: var(--w-font-size-sm); }
.message-outputs-error button { padding: 2px 4px; border: 0; border-radius: var(--w-radius-sm); background: transparent; color: var(--w-color-link); font: inherit; cursor: pointer; }
.message-outputs-error button:focus-visible { outline: 1px solid var(--w-color-primary); outline-offset: 2px; }
</style>
