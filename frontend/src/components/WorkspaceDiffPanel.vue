<template>
  <section class="review" aria-label="文件变更审阅">
    <header class="toolbar">
      <div class="summary" :class="{ 'with-modes': tab.runId }">
        <div class="summary-context">
          <select v-if="rounds.length" :value="tab.runId ?? ''" aria-label="切换变更轮次" @change="switchRun">
            <option v-if="!tab.runId" value="">当前工作区</option>
            <option v-for="round in rounds" :key="round.id" :value="round.id">第 {{ round.turn }} 轮</option>
          </select>
          <span v-if="!historical" class="source live">实时</span>
          <small v-if="files.length" class="file-count">{{ files.length }} 个文件</small>
        </div>
        <div v-if="tab.runId" class="modes" role="group" aria-label="变更范围">
          <button type="button" :aria-pressed="historical" @click="chooseScope('snapshot')">本轮快照</button>
          <button type="button" :aria-pressed="scope === 'related'" @click="chooseScope('related')">本轮文件 · 实时</button>
          <button type="button" :aria-pressed="scope === 'all'" @click="chooseScope('all')">全部变更</button>
        </div>
        <div class="summary-actions">
          <DiffCount v-if="total" v-bind="total" />
          <button class="icon-button" type="button" :title="wrap ? '关闭自动换行' : '开启自动换行'"
            aria-label="自动换行" :aria-pressed="wrap" @click="workspace.toggleDiffWrap(tab.id)"><Icon name="wrap" /></button>
          <button v-if="!historical" class="icon-button" type="button" title="刷新 Git 变更" aria-label="刷新 Git 变更"
            :disabled="store.loading" @click="refresh"><Icon name="refresh" /></button>
        </div>
      </div>
    </header>
    <div ref="list" class="files" @scroll="rememberScroll">
      <div v-if="problem" class="problem-block">
        <p class="hint" role="alert">{{ problem }}</p>
        <n-button v-if="workspaceError" size="tiny" :loading="rechecking" @click="onRecheck">重新核对</n-button>
      </div>
      <div v-else-if="loading" class="review-state" role="status">
        <LoadingRing />
        <span>正在读取变更…</span>
      </div>
      <EmptyState
        v-else-if="!historical && !store.snapshot?.available"
        class="review-empty"
        icon="git"
        title="当前目录不是 Git 仓库"
        :description="store.snapshot?.message || '仍可查看本轮快照、当前文件和产物版本。'"
      />
      <EmptyState
        v-else-if="!files.length"
        class="review-empty"
        icon="check"
        title="没有文件变更"
        :description="historical ? '该轮没有记录可审阅的文件。' : scope === 'related' ? '本轮涉及的文件当前没有 Git 变更。' : '当前工作区没有改动。'"
      />
      <template v-else>
        <article v-for="file in files" :key="fileKey(file)" :class="{ chosen: isOpen(file), focused: file.path === tab.path && file.category === tab.category }">
          <div class="file-head">
            <button class="file-name" type="button" :aria-expanded="isOpen(file)" :title="file.path" @click="toggle(file)">
              <Icon :name="isOpen(file) ? 'chevron-down' : 'chevron-right'" />
              <Icon class="type" :name="documentPresentation(file.path).icon" />
              <span class="path">
                <strong>{{ file.path.split('/').pop() }}</strong>
                <small v-if="file.oldPath || file.path.includes('/')">{{ file.oldPath ? file.oldPath + ' → ' + file.path : file.path.slice(0, file.path.lastIndexOf('/') + 1) }}</small>
              </span>
              <small v-if="file.category !== 'snapshot'">{{ categoryLabel(file.category) }}</small>
              <small v-if="file.status !== 'M'">{{ statusLabel(file.status) }}</small>
              <DiffCount v-if="file.added != null && file.removed != null" :added="file.added" :removed="file.removed" />
            </button>
            <button v-if="historical && entry && file.undoState === 'available'" class="undo" type="button"
              :aria-label="'撤销 ' + file.path" @click="outputs.requestUndo(entry, file.path)">撤销</button>
            <small v-else-if="historical && undoLabel(file.undoState)">{{ undoLabel(file.undoState) }}</small>
            <button v-if="file.status !== 'D'" type="button" class="icon-button" title="打开当前工作区文件"
              :aria-label="'打开当前文件 ' + file.path" @click="workspace.openPrimaryFile(file.path)"><Icon name="file" /></button>
          </div>
          <template v-if="isOpen(file)">
            <p v-if="historical && undoBlocker(file.undoState)" class="hint">{{ undoBlocker(file.undoState) }}下方为当时记录的差异。</p>
            <p v-if="file.notice" class="hint">{{ file.notice }}</p>
            <DiffBody v-else :file="file" :conversation-id="conversationId" :run-id="tab.runId" :wrap="wrap" @ready="restorePosition" />
          </template>
        </article>
      </template>
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue'
import { useMessage } from 'naive-ui'
import { useConversationStore } from '@/stores/conversation'
import { useGitDiffStore } from '@/stores/gitdiff'
import { useMessageOutputsStore } from '@/stores/messageOutputs'
import { useWorkspaceStore, type DiffTab } from '@/stores/workspace'
import { documentPresentation, isReviewFile, undoLabel, undoBlocker } from '@/composables/messageOutputs'
import { relatedChanges, snapshotFiles, type ReviewFile } from '@/composables/reviewDiff'
import DiffBody from './DiffBody.vue'
import DiffCount from './DiffCount.vue'
import EmptyState from './EmptyState.vue'
import LoadingRing from './LoadingRing.vue'
import Icon from './Icon.vue'

const { tab } = defineProps<{ tab: DiffTab }>()
const workspace = useWorkspaceStore()
const conversation = useConversationStore()
const outputs = useMessageOutputsStore()
const store = useGitDiffStore()
const message = useMessage()
const list = ref<HTMLElement>()
const rechecking = ref(false)
const conversationId = workspace.activeConversationId ?? ''
const scope = computed(() => tab.scope ?? 'all')
const historical = computed(() => scope.value === 'snapshot')
const wrap = computed(() => tab.wrap ?? false)
const rounds = computed(() => workspace.reviewTurns.filter(round =>
  outputs.entries[conversationId + ':' + round.messageId]?.files.some(isReviewFile)))
const entry = computed(() => {
  const round = workspace.reviewTurns.find(item => item.id === tab.runId)
  return round ? outputs.entries[conversationId + ':' + round.messageId] : undefined
})
const snapshots = computed(() => snapshotFiles(entry.value?.files ?? []))
const files = computed<ReviewFile[]>(() => {
  if (historical.value) return snapshots.value
  const changes = store.snapshot?.changes ?? []
  return scope.value === 'related' ? relatedChanges(changes, snapshots.value) : changes
})
const total = computed(() => {
  if (!files.value.length || files.value.some(f => f.added == null || f.removed == null)) return null
  return files.value.reduce((n, f) => ({ added: n.added + (f.added ?? 0), removed: n.removed + (f.removed ?? 0) }), { added: 0, removed: 0 })
})
const loading = computed(() => historical.value ? entry.value?.loading : store.loading)
const workspaceError = computed(() => conversation.conversations.find(c => c.id === conversationId)?.workspaceError)
const problem = computed(() => workspaceError.value ||
  (historical.value ? entry.value?.error : store.error))
function switchRun(e: Event) {
  const id = (e.target as HTMLSelectElement).value
  if (id) workspace.openRunDiff(id)
}
function chooseScope(value: DiffTab['scope']) {
  if (value === scope.value) return
  Object.assign(tab, { scope: value, expanded: undefined, scrollTop: 0 })
}
function refresh() {
  return store.load()
}
async function onRecheck(): Promise<void> {
  if (rechecking.value) return
  rechecking.value = true
  try {
    await conversation.recheckWorkspace()
    if (!workspaceError.value && !historical.value) await refresh()
  } catch (error: unknown) {
    message.error(error instanceof Error ? error.message : '重新核对工作区失败，请重试')
  } finally {
    rechecking.value = false
  }
}
function fileKey(file: ReviewFile) {
  return file.category + ':' + file.path
}
function isOpen(file: ReviewFile) {
  return tab.expanded?.includes(fileKey(file)) ?? false
}
function toggle(file: ReviewFile) {
  const key = fileKey(file)
  const expanded = new Set(tab.expanded)
  if (expanded.has(key)) expanded.delete(key)
  else expanded.add(key)
  tab.expanded = [...expanded]
  if (expanded.has(key)) {
    tab.path = file.path
    tab.category = file.category
  } else if (tab.path === file.path && tab.category === file.category) tab.path = ''
}

// 记录每个审阅标签的展开项和纵向位置。异步差异撑开列表后再还原。
let restoring = true
function rememberScroll() {
  if (list.value && !loading.value && !restoring) tab.scrollTop = list.value.scrollTop
}
async function restorePosition() {
  await nextTick()
  if (!list.value || !restoring) return
  const focused = list.value.querySelector<HTMLElement>('.focused')
  list.value.scrollTop = tab.scrollTop || focused?.offsetTop || 0
  if (!list.value.querySelector('[aria-busy="true"]')) restoring = false
}
watch([files, () => tab.navigation, loading], ([items, nav], previous) => {
  if (loading.value || !items.length) return
  const preferred = items.find(f => f.path === tab.path && f.category === tab.category) ??
    items.find(f => f.path === tab.path) ?? items[0]
  if (!tab.expanded || (previous.length && nav !== previous[1])) {
    Object.assign(tab, { path: preferred.path, category: preferred.category })
    tab.expanded = [...new Set([...(tab.expanded ?? []), fileKey(preferred)])]
  }
  restoring = true
  void restorePosition()
}, { immediate: true })
watch([scope, workspaceError], () => {
  if (historical.value) store.reset()
  else if (!workspaceError.value) void refresh()
}, { immediate: true })
onBeforeUnmount(store.reset)

function categoryLabel(category: string) {
  return category === 'staged' ? '已暂存' : category === 'unstaged' ? '未暂存' : '未跟踪'
}
function statusLabel(status: string) {
  return ({ A: '新增', D: '删除', R: '重命名', C: '复制' } as Record<string, string>)[status[0]] ?? status
}
</script>

<style scoped>
.review { display: flex; flex-direction: column; height: 100%; min-height: 0; font-size: var(--w-font-size-sm); color: var(--w-color-text); }
.toolbar { flex: none; display: grid; gap: var(--w-space-2); padding: var(--w-space-2) var(--w-space-4); border-bottom: 1px solid var(--w-color-border); }
.summary, .summary-context, .modes, .file-head, .file-name { display: flex; align-items: center; gap: 8px; min-width: 0; }
.summary, .summary-context, .modes { flex-wrap: wrap; }
.summary-context { flex: none; }
.summary-actions { display: flex; align-items: center; gap: 8px; margin-inline-start: auto; }
.summary.with-modes .summary-actions { margin-inline-start: 0; }
.review button, .review select { color: inherit; background: none; border: none; cursor: pointer; font: inherit; }
.review button:focus-visible, .review select:focus-visible { outline: 2px solid var(--w-color-primary); outline-offset: -2px; }
.review select { padding: 5px 8px; background: var(--w-color-surface-2); border-radius: var(--w-radius-sm); font-size: var(--w-font-size-xs); }
.review select option { background: var(--w-color-surface); }
.source, small, .hint { color: var(--w-color-text-2); font-size: var(--w-font-size-xs); }
.source { display: inline-flex; align-items: center; gap: 5px; white-space: nowrap; }
.file-count { white-space: nowrap; }
.problem-block { display: flex; align-items: center; gap: var(--w-space-2); padding-right: var(--w-space-3); }
.problem-block .hint { flex: 1; }
.live::before { content: ''; width: 6px; height: 6px; background: var(--w-color-success); border-radius: 50%; }
.modes { width: fit-content; gap: 2px; margin-inline: auto; padding: 3px; background: var(--w-color-surface-2); border: 1px solid var(--w-color-border); border-radius: var(--w-radius-sm); }
.modes button { padding: 4px 8px; color: var(--w-color-text-2); border-radius: calc(var(--w-radius-sm) - 2px); font-size: var(--w-font-size-xs); white-space: nowrap; }
.modes button[aria-pressed="true"] { color: var(--w-color-selected-text); background: var(--w-workspace-active-bg); font-weight: 600; }
.files { flex: 1; min-height: 0; overflow: auto; position: relative; overflow-anchor: none; scrollbar-width: thin; scrollbar-color: var(--w-scrollbar-thumb) transparent; }
.file-head { padding-right: 8px; gap: 4px; border-bottom: 1px solid var(--w-color-border); }
.file-head > small, .file-head .undo { flex-shrink: 0; color: var(--w-color-text-2); font-size: var(--w-font-size-xs); }
.file-head .undo:hover { color: var(--w-color-danger-text); }
.file-head:hover, .chosen .file-head { background: var(--w-workspace-hover-bg); }
.file-name { flex: 1; text-align: left; padding: 10px 4px 10px 10px; }
.file-name > :not(.path) { flex-shrink: 0; }
.path { min-width: 0; flex: 1; line-height: 1.5; }
.path strong, .path small { display: block; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.path strong { font-weight: 500; }
.type { color: var(--w-color-link); }
.icon-button { display: grid; place-items: center; width: 26px; height: 26px; border-radius: 5px; flex: none; }
.icon-button[aria-pressed="true"] { color: var(--w-color-selected-text); background: var(--w-color-primary-soft); }
.icon-button:hover, .modes button:hover { background: var(--w-color-primary-soft); }
.review-empty { min-height: 100%; padding: var(--w-space-6); }
.review-empty :deep(.empty-icon) { width: 40px; height: 40px; border: 1px solid var(--w-color-border); background: transparent; font-size: 20px; }
.review-state { display: flex; align-items: center; justify-content: center; gap: var(--w-space-2); min-height: 120px; color: var(--w-color-text-3); font-size: var(--w-font-size-sm); }
.review-state .loading-ring { color: var(--w-color-primary); }
.hint { padding: var(--w-space-3); margin: 0; overflow-wrap: anywhere; }
</style>
