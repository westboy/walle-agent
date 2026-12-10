<template>
  <section class="gitdiff-panel" aria-label="当前工作区变更">
    <header class="diff-toolbar">
      <div class="diff-title">
        <strong>当前工作区变更</strong>
        <span v-if="store.snapshot?.version" class="live-label">实时 · {{ shortVersion(store.snapshot.version) }}</span>
      </div>
      <n-button size="tiny" quaternary :loading="store.loading" @click="store.refresh">
        <template #icon><Icon name="refresh" /></template>
        刷新
      </n-button>
    </header>

    <p v-if="store.error" class="diff-error" role="alert">{{ store.error }}</p>
    <p v-if="store.loading" class="diff-state">正在读取 Git 变更…</p>
    <div v-else-if="store.snapshot && !store.snapshot.available" class="diff-state">
      <Icon name="git" class="state-icon" />
      <p>{{ store.snapshot.message || '当前目录不是 Git 仓库' }}</p>
    </div>
    <div v-else-if="store.snapshot && store.snapshot.changes.length === 0" class="diff-state">
      <Icon name="check" class="state-icon" />
      <p>当前工作区没有改动。</p>
    </div>
    <div v-else-if="store.snapshot" class="diff-layout">
      <nav class="change-list" aria-label="Git 变更文件">
        <div v-for="group in groupedChanges" :key="group.key" class="change-group">
          <h3>{{ group.label }}</h3>
          <button
            v-for="change in group.items"
            :key="`${change.category}:${change.oldPath ?? ''}:${change.path}`"
            type="button"
            class="change-item"
            :class="{ active: isSelected(change) }"
            @click="store.select(change)"
          >
            <span class="change-status" :class="`status-${change.status.charAt(0).toLowerCase()}`">{{ statusLabel(change.status) }}</span>
            <span class="change-path" :title="change.oldPath ? `${change.oldPath} → ${change.path}` : change.path">
              {{ change.oldPath ? `${change.oldPath} → ${change.path}` : change.path }}
            </span>
          </button>
        </div>
      </nav>

      <section class="diff-pane" aria-label="逐文件差异">
        <header v-if="store.selected" class="diff-file-header">
          <div>
            <strong :title="store.selected.path">{{ store.selected.path }}</strong>
            <span>{{ categoryLabel(store.selected.category) }}</span>
          </div>
          <span v-if="store.diff?.version" class="diff-version">{{ shortVersion(store.diff.version) }}</span>
        </header>
        <p v-if="!store.selected" class="diff-state">选择一个变更文件查看当前差异。</p>
        <p v-else-if="store.diffLoading && !store.diff" class="diff-state">正在读取差异…</p>
        <p v-else-if="store.diff?.binary" class="diff-state">{{ store.diff.message }}</p>
        <p v-else-if="store.diff?.message" class="diff-state">{{ store.diff.message }}</p>
        <pre v-else-if="store.diff" class="diff-content"><code><span v-for="(line, index) in diffLines" :key="index" :class="lineClass(line)">{{ line }}</span></code></pre>
        <div v-if="store.diff?.truncated" class="diff-more">
          <n-button size="tiny" type="primary" secondary :loading="store.diffLoading" @click="store.loadMore">加载更多</n-button>
        </div>
      </section>
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed, watch } from 'vue'
import type { GitChangeDTO } from '@/api'
import { useGitDiffStore } from '@/stores/gitdiff'
import { useConversationStore } from '@/stores/conversation'
import Icon from './Icon.vue'

const store = useGitDiffStore()
const conversationStore = useConversationStore()
const groupedChanges = computed(() => {
  const changes = store.snapshot?.changes ?? []
  return [
    { key: 'staged', label: '已暂存', items: changes.filter((change) => change.category === 'staged') },
    { key: 'unstaged', label: '未暂存', items: changes.filter((change) => change.category === 'unstaged') },
    { key: 'untracked', label: '未跟踪', items: changes.filter((change) => change.category === 'untracked') },
  ].filter((group) => group.items.length > 0)
})
const diffLines = computed(() => store.diff?.content ? store.diff.content.split('\n') : [])

watch(conversationStore.activeId, () => { void store.load() }, { immediate: true })

function isSelected(change: GitChangeDTO): boolean {
  const selected = store.selected
  return !!selected && selected.category === change.category && selected.path === change.path && selected.oldPath === change.oldPath
}

function categoryLabel(category: string): string {
  if (category === 'staged') return '已暂存'
  if (category === 'unstaged') return '未暂存'
  return '未跟踪'
}

function statusLabel(status: string): string {
  switch (status.charAt(0)) {
    case 'M': return '修改'
    case 'A': return '新增'
    case 'D': return '删除'
    case 'R': return '重命名'
    case 'C': return '复制'
    case '?': return '新增'
    default: return status || '变更'
  }
}

function lineClass(line: string): string {
  if (line.startsWith('+') && !line.startsWith('+++')) return 'diff-add'
  if (line.startsWith('-') && !line.startsWith('---')) return 'diff-del'
  if (line.startsWith('@@')) return 'diff-hunk'
  return ''
}

function shortVersion(version: string): string {
  return version ? version.slice(0, 8) : ''
}
</script>

<style scoped>
.gitdiff-panel { display: flex; flex-direction: column; height: 100%; min-height: 0; }
.diff-toolbar { display: flex; align-items: center; justify-content: space-between; gap: var(--w-space-2); padding: var(--w-space-2) var(--w-space-3); border-bottom: 1px solid var(--w-color-border); }
.diff-title { display: flex; align-items: baseline; gap: var(--w-space-2); min-width: 0; }
.diff-title strong { font-size: var(--w-font-size); }
.live-label, .diff-version { color: var(--w-color-text-3); font-family: var(--w-font-mono); font-size: var(--w-font-size-sm); }
.diff-error { margin: var(--w-space-2) var(--w-space-3) 0; padding: var(--w-space-2); border-radius: var(--w-radius-sm); background: var(--w-color-surface-2); color: var(--w-color-danger); font-size: var(--w-font-size-sm); }
.diff-state { display: flex; flex-direction: column; align-items: center; justify-content: center; gap: var(--w-space-2); flex: 1; margin: 0; padding: var(--w-space-6); color: var(--w-color-text-3); text-align: center; font-size: var(--w-font-size-sm); line-height: var(--w-line-height); }
.state-icon { font-size: 28px; color: var(--w-color-primary); }
.diff-layout { display: grid; grid-template-columns: minmax(180px, 34%) minmax(0, 1fr); flex: 1; min-height: 0; }
.change-list { min-height: 0; overflow: auto; border-right: 1px solid var(--w-color-border); background: var(--w-color-surface); }
.change-group h3 { margin: 0; padding: var(--w-space-2) var(--w-space-3) var(--w-space-1); color: var(--w-color-text-3); font-size: var(--w-font-size-sm); font-weight: var(--w-font-weight-semibold); }
.change-item { display: flex; align-items: center; gap: var(--w-space-2); width: 100%; min-height: 30px; padding: var(--w-space-1) var(--w-space-2); border: 0; background: transparent; color: var(--w-color-text-2); font: inherit; text-align: left; cursor: pointer; }
.change-item:hover { background: var(--w-color-surface-2); }
.change-item.active { background: var(--w-color-primary-soft); color: var(--w-color-primary); }
.change-status { flex-shrink: 0; min-width: 34px; font-size: var(--w-font-size-sm); font-weight: var(--w-font-weight-semibold); }
.status-m, .status-r { color: var(--w-color-warning); }
.status-a, .status-c { color: var(--w-color-success); }
.status-d { color: var(--w-color-danger); }
.change-path { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-family: var(--w-font-mono); font-size: var(--w-font-size-sm); }
.diff-pane { display: flex; flex-direction: column; min-width: 0; min-height: 0; }
.diff-file-header { display: flex; align-items: center; justify-content: space-between; gap: var(--w-space-2); padding: var(--w-space-2) var(--w-space-3); border-bottom: 1px solid var(--w-color-border); }
.diff-file-header > div { display: flex; flex-direction: column; min-width: 0; }
.diff-file-header strong { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-family: var(--w-font-mono); font-size: var(--w-font-size-sm); }
.diff-file-header span { color: var(--w-color-text-3); font-size: var(--w-font-size-sm); }
.diff-content { flex: 1; min-height: 0; margin: 0; padding: var(--w-space-3); overflow: auto; background: var(--w-color-surface); color: var(--w-color-text); font-family: var(--w-font-mono); font-size: var(--w-font-size-sm); line-height: 1.6; white-space: pre-wrap; overflow-wrap: anywhere; }
.diff-content span { display: block; min-height: 1.6em; }
.diff-add { color: var(--w-color-success); background: var(--w-color-primary-soft); }
.diff-del { color: var(--w-color-danger); background: var(--w-color-surface-2); }
.diff-hunk { color: var(--w-color-info); }
.diff-more { display: flex; justify-content: center; padding: var(--w-space-2); border-top: 1px solid var(--w-color-border); }
</style>
