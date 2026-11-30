/* FileTreePanel：工作区文件浏览抽屉。左侧按层级展示目录，右侧以只读
 * 等宽文本预览文件；分页加载由 File Store 统一管理。 */
<template>
  <n-drawer v-model:show="visible" :width="560" placement="right">
    <n-drawer-content title="文件" class="file-drawer-content">
      <div class="file-browser">
        <nav class="tree-pane" aria-label="工作区文件">
          <header class="pane-toolbar">
            <span class="pane-title">工作区</span>
            <n-button
              size="tiny"
              quaternary
              title="刷新文件列表"
              :loading="fileStore.loading"
              @click="onRefresh"
            >
              <template #icon><Icon name="refresh" /></template>
              刷新
            </n-button>
          </header>

          <p v-if="fileStore.directoryError" class="pane-error" role="alert">
            {{ fileStore.directoryError }}
          </p>

          <div class="tree-scroll" :aria-busy="treeLoading">
            <p v-if="treeLoading" class="state">正在加载目录…</p>
            <p v-else-if="treeEmpty" class="state">工作区为空</p>
            <ul v-else-if="fileStore.visibleRows.length" class="tree-list">
              <li v-for="row in fileStore.visibleRows" :key="row.entry.path">
                <button
                  type="button"
                  class="tree-item"
                  :class="{ 'is-current': !row.entry.isDir && isCurrent(row.entry.path) }"
                  :style="treeIndent(row)"
                  :title="row.entry.path"
                  :aria-expanded="row.entry.isDir ? fileStore.expandedPaths.has(row.entry.path) : undefined"
                  :aria-pressed="row.entry.isDir ? undefined : isCurrent(row.entry.path)"
                  @click="onEntryClick(row.entry)"
                >
                  <Icon :name="entryIcon(row)" />
                  <span class="item-name">{{ row.entry.name }}</span>
                  <span v-if="row.entry.isDir && fileStore.loadingDirectories.has(row.entry.path)" class="dir-status" aria-label="加载中">…</span>
                </button>
              </li>
            </ul>
          </div>
        </nav>

        <section class="preview-pane" aria-label="文件预览">
          <header class="preview-header">
            <div class="preview-heading">
              <h2 class="preview-title" :title="fileStore.currentFile?.path">
                {{ currentName || '文件预览' }}
              </h2>
              <p v-if="fileStore.currentFile" class="preview-meta">
                {{ formatSize(fileStore.currentFile.totalSize) }}
              </p>
            </div>
          </header>

          <div class="preview-scroll">
            <p v-if="fileStore.fileError" class="preview-error" role="alert">{{ previewError }}</p>

            <template v-if="fileStore.currentFile">
              <div class="preview-content">
                <p v-if="fileStore.currentFile.truncated" class="truncate-note">
                  文件内容较多，当前仅显示部分文本。
                </p>
                <p v-if="!fileStore.currentFile.content" class="empty-file">空文件</p>
                <pre class="code-preview"><code>{{ fileStore.currentFile.content }}</code></pre>
                <div v-if="fileStore.currentFile.truncated" class="load-more-wrap">
                  <n-button
                    size="tiny"
                    type="primary"
                    secondary
                    :loading="fileStore.loadingMore"
                    @click="fileStore.loadMore"
                  >加载更多</n-button>
                </div>
              </div>
            </template>
            <p v-else-if="fileStore.loading" class="state">正在读取文件…</p>
            <p v-else class="state">选择一个文本文件查看内容</p>
          </div>
        </section>
      </div>
    </n-drawer-content>
  </n-drawer>
</template>

<script setup lang="ts">
import { computed, watch } from 'vue'
import Icon from '@/components/Icon.vue'
import { useFileStore, type FileTreeRow } from '@/stores/file'

const props = defineProps<{ show: boolean }>()
const emit = defineEmits<{ (e: 'update:show', value: boolean): void }>()

const fileStore = useFileStore()
const visible = computed({
  get: () => props.show,
  set: (value) => emit('update:show', value),
})

const hasRootDirectory = computed(() => fileStore.directories[''] !== undefined)
const treeLoading = computed(() => fileStore.loading && !hasRootDirectory.value)
const treeEmpty = computed(() => hasRootDirectory.value && fileStore.visibleRows.length === 0)
const currentName = computed(() => {
  const path = fileStore.currentFile?.path ?? ''
  return path.split('/').filter(Boolean).pop() ?? ''
})
const previewError = computed(() => {
  const message = fileStore.fileError ?? ''
  return /binary|二进制|nul|utf-?8/i.test(message)
    ? '该文件是二进制文件，无法进行文本预览。'
    : message
})

watch(visible, (show) => {
  if (show && !hasRootDirectory.value) void fileStore.loadDirectory()
}, { immediate: true })

function treeIndent(row: FileTreeRow): Record<string, string> {
  return { '--tree-indent': `${row.depth * 12}px` }
}

function entryIcon(row: FileTreeRow): string {
  if (!row.entry.isDir) return 'file-text'
  return fileStore.expandedPaths.has(row.entry.path) ? 'folder-open' : 'folder'
}

function isCurrent(path: string): boolean {
  return fileStore.currentFile?.path === path
}

async function onEntryClick(entry: FileTreeRow['entry']): Promise<void> {
  if (entry.isDir) {
    await fileStore.toggleDir(entry.path)
    return
  }
  await fileStore.openFile(entry.path)
}

async function onRefresh(): Promise<void> {
  await fileStore.refresh()
}

function formatSize(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`
}
</script>

<style scoped>
.file-drawer-content { display: flex; flex-direction: column; height: 100%; }
.file-drawer-content :deep(.n-drawer-content-content) { flex: 1; min-height: 0; overflow: hidden; }
.file-browser {
  display: grid;
  grid-template-columns: minmax(0, 36%) minmax(0, 1fr);
  height: 100%;
  min-height: 0;
}
.tree-pane {
  display: flex;
  flex-direction: column;
  min-width: 0;
  min-height: 0;
  border-right: 1px solid var(--w-color-border);
  background: var(--w-color-surface);
}
.pane-toolbar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--w-space-2);
  padding: var(--w-space-2) var(--w-space-3);
  border-bottom: 1px solid var(--w-color-border);
}
.pane-title { color: var(--w-color-text-2); font-size: var(--w-font-size-sm); font-weight: 600; }
.pane-error {
  padding: var(--w-space-2) var(--w-space-3);
  color: var(--w-color-danger);
  font-size: var(--w-font-size-sm);
  line-height: var(--w-line-height);
}
.tree-scroll { flex: 1; min-height: 0; overflow: auto; padding: var(--w-space-1); }
.tree-list { list-style: none; margin: 0; padding: 0; }
.tree-item {
  display: flex;
  align-items: center;
  gap: var(--w-space-2);
  width: 100%;
  min-block-size: 28px;
  padding: var(--w-space-1) var(--w-space-2);
  padding-inline-start: calc(var(--w-space-2) + var(--tree-indent));
  border: 0;
  border-radius: var(--w-radius-sm);
  background: transparent;
  color: var(--w-color-text-2);
  font: inherit;
  text-align: left;
  cursor: pointer;
}
.tree-item:hover { background: var(--w-color-surface-2); color: var(--w-color-text); }
.tree-item.is-current { background: var(--w-color-primary-soft); color: var(--w-color-primary); }
.tree-item:focus-visible { outline: 2px solid var(--w-color-primary); outline-offset: -2px; }
.tree-item .w-icon { font-size: var(--w-font-size-lg); }
.item-name { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.dir-status { margin-left: auto; color: var(--w-color-text-3); }
.preview-pane { display: flex; flex-direction: column; min-width: 0; min-height: 0; }
.preview-header {
  padding: var(--w-space-2) var(--w-space-3);
  border-bottom: 1px solid var(--w-color-border);
}
.preview-heading { min-width: 0; }
.preview-title {
  margin: 0;
  overflow: hidden;
  color: var(--w-color-text);
  font-size: var(--w-font-size);
  font-weight: 600;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.preview-meta { margin: var(--w-space-1) 0 0; color: var(--w-color-text-3); font-size: var(--w-font-size-sm); }
.preview-scroll { flex: 1; min-height: 0; overflow: auto; padding: var(--w-space-3); }
.preview-error {
  margin: 0 0 var(--w-space-3);
  padding: var(--w-space-2) var(--w-space-3);
  border-radius: var(--w-radius-sm);
  background: var(--w-color-surface-2);
  color: var(--w-color-danger);
  font-size: var(--w-font-size-sm);
  line-height: var(--w-line-height);
}
.preview-content { display: flex; flex-direction: column; gap: var(--w-space-3); min-height: 100%; }
.truncate-note { margin: 0; color: var(--w-color-warning); font-size: var(--w-font-size-sm); }
.empty-file { margin: 0; color: var(--w-color-text-3); font-size: var(--w-font-size-sm); }
.code-preview {
  flex: 1;
  margin: 0;
  padding: var(--w-space-3);
  border-radius: var(--w-radius-sm);
  background: var(--w-color-surface-2);
  color: var(--w-color-text);
  font-family: var(--w-font-mono);
  font-size: var(--w-font-size-sm);
  line-height: var(--w-line-height);
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}
.load-more-wrap { display: flex; justify-content: center; padding: var(--w-space-2) 0; }
.state {
  padding: var(--w-space-4);
  color: var(--w-color-text-3);
  font-size: var(--w-font-size-sm);
  line-height: var(--w-line-height);
  text-align: center;
}
</style>
