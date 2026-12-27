/* FileTreePanel：只读文件浏览。Markdown 默认预览，源码按语言高亮，图片与 SVG 使用独立安全预览。 */
<template>
  <component
    :is="embedded ? 'div' : 'n-drawer'"
    v-bind="embedded ? { class: 'file-embedded' } : { show: visible, width: 560, placement: 'right' }"
    @update:show="(value) => { if (!embedded) visible = value }"
  >
    <component :is="embedded ? 'div' : 'n-drawer-content'" v-bind="embedded ? {} : { title: '文件' }" class="file-drawer-content">
      <div
        ref="fileBrowserEl"
        class="file-browser"
        :class="{ 'is-tree-collapsed': treeCollapsed, 'is-resizing-tree': treeResizing }"
        :style="fileBrowserStyle"
      >
        <nav class="tree-pane" aria-label="工作区文件">
          <header class="pane-toolbar">
            <n-button
              size="tiny"
              quaternary
              :title="treeCollapsed ? '展开文件树' : '收起文件树'"
              :aria-label="treeCollapsed ? '展开文件树' : '收起文件树'"
              :aria-expanded="!treeCollapsed"
              aria-controls="workspace-tree"
              @click="treeCollapsed = !treeCollapsed"
            >
              <template #icon><Icon :name="treeCollapsed ? 'sidebar-expand' : 'sidebar-collapse'" /></template>
            </n-button>
            <WorkspaceRootSelector
              v-if="!treeCollapsed"
              :roots="fileStore.roots"
              :model-value="fileStore.activeRootId"
              :loading="fileStore.rootsLoading"
              @update:model-value="fileStore.selectRoot"
              @add="onAddRoot"
              @revoke="onRevokeRoot"
              @refresh="onRefresh"
              @copy-path="onCopyRootPath"
            />
          </header>
          <p v-if="!treeCollapsed && fileStore.isAdditionalRoot" class="readonly-note">只读目录 · 修改文件请使用完全访问</p>
          <AddWorkspaceRootDialog
            :open="linkDialogOpen"
            :path="linkScope?.absolutePath ?? ''"
            :loading="addingRoot"
            @update:open="linkDialogOpen = $event"
            @confirm="onConfirmLink"
            @open-project="onOpenLinkedProject"
          />

          <div id="workspace-tree" v-show="!treeCollapsed" class="tree-content">
            <div v-if="workspaceError" class="pane-error" role="alert">
              <p>{{ workspaceError }}</p>
              <n-button size="tiny" :loading="rechecking" @click="onRecheck">重新核对</n-button>
            </div>
            <div v-else-if="fileStore.rootError" class="pane-error" role="alert">
              <p>{{ fileStore.rootError }}</p>
              <n-button size="tiny" :loading="fileStore.rootsLoading" @click="fileStore.loadRoots">重试</n-button>
            </div>
            <p v-else-if="fileStore.directoryError" class="pane-error" role="alert">
              {{ fileStore.directoryError }}
            </p>

            <div class="tree-scroll" :aria-busy="treeLoading">
            <div v-if="workspaceUnbound" class="state workspace-state">
              <p>尚未选择工作目录</p>
              <n-button size="tiny" type="primary" secondary :loading="bindingWorkspace" @click="chooseWorkspace">
                选择工作目录
              </n-button>
            </div>
            <p v-else-if="treeLoading" class="state">正在加载目录…</p>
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
                  <span v-if="row.entry.isSymlink" class="link-badge" title="符号链接">链接</span>
                  <span v-if="row.entry.isDir && fileStore.loadingDirectories.has(row.entry.path)" class="dir-status" aria-label="加载中">…</span>
                  <span v-else-if="row.entry.isDir && fileStore.directoryListings[row.entry.path]?.truncated" class="dir-status" title="此目录还有未显示的条目">部分</span>
                </button>
              </li>
              </ul>
              <p v-for="listing in truncatedDirectories" :key="listing.path" class="truncate-note">
                {{ listing.path ? `目录“${listing.path}”` : '工作区目录' }}项目较多，仅显示前 1,000 项。
              </p>
            </div>
          </div>
        </nav>

        <div
          v-if="!treeCollapsed"
          class="tree-resizer"
          role="separator"
          aria-label="调整文件树宽度"
          aria-orientation="vertical"
          :aria-valuemin="MIN_FILE_TREE_WIDTH"
          :aria-valuemax="maxTreeWidth"
          :aria-valuenow="treeWidth"
          tabindex="0"
          title="拖动调整文件树宽度，双击恢复默认"
          @pointerdown="startTreeResize"
          @pointermove="onTreeResize"
          @pointerup="stopTreeResize"
          @pointercancel="stopTreeResize"
          @lostpointercapture="stopTreeResize"
          @keydown.left.prevent="resizeTreeByKeyboard(-8)"
          @keydown.right.prevent="resizeTreeByKeyboard(8)"
          @keydown.home.prevent="setTreeWidth(MIN_FILE_TREE_WIDTH)"
          @keydown.end.prevent="setTreeWidth(maxTreeWidth)"
          @dblclick="resetTreeWidth"
        ></div>

        <section class="preview-pane" aria-label="文件预览">
          <header class="preview-header">
            <div class="preview-heading" :title="currentPath ? `${currentPath} · ${fileSize}` : undefined">
              <h2 class="preview-title">{{ currentName || '文件预览' }}</h2>
              <span v-if="fileSize" class="preview-meta">{{ fileSize }}</span>
            </div>
            <div v-if="isDocument || isSvg" class="preview-modes" role="radiogroup" :aria-label="isSvg ? 'SVG 显示方式' : 'Markdown 显示方式'">
              <label v-for="option in modes" :key="option.value" :title="option.label">
                <input v-model="mode" type="radio" :name="modeGroup" :value="option.value" :aria-label="option.label" />
                <span><Icon :name="option.icon" />{{ option.label }}</span>
              </label>
            </div>
          </header>

          <div :key="previewKey" class="preview-scroll" :class="previewScrollClasses">
            <div v-if="fileStore.fileError" class="preview-error" role="alert">
              <Icon name="alert" class="preview-error-icon" aria-hidden="true" />
              <p>{{ previewError }}</p>
            </div>

            <template v-if="fileStore.currentAsset">
              <div class="preview-content" :class="{ 'is-code': sourcePreview.useEditor }">
                <SvgFilePreview v-if="isSvg && mode === 'preview'" :source="svgSource" :name="currentName" />
                <FileMediaPreview v-else-if="isImage" :src="imageSource" :name="currentName" :content-type="fileStore.currentAsset.contentType" />
                <template v-else>
                  <p v-if="sourcePreview.limited" class="highlight-note">文件较大，已关闭语法高亮。</p>
                  <div v-if="sourcePreview.useEditor" class="file-code-wrapper">
                    <CodeEditor
                      :key="previewKey"
                      :model-value="sourcePreview.content"
                      readonly
                      :language="sourcePreview.language"
                      :aria-label="`${currentName} 源码预览`"
                      :allow-add-to-chat="!!currentPath"
                      :chat-context="currentPath"
                      @add-to-chat="onAddToChat"
                      class="file-code-editor"
                    />
                  </div>
                  <pre v-else class="code-preview"><code v-html="highlightedSource.html"></code></pre>
                </template>
              </div>
            </template>
            <template v-else-if="fileStore.currentFile">
              <div class="preview-content" :class="{ 'is-code': sourcePreview.useEditor }">
                <p v-if="fileStore.currentFile.truncated" class="truncate-note">
                  文件内容较多，当前仅显示部分文本。
                </p>
                <p v-if="!fileStore.currentFile.content" class="empty-file">空文件</p>
                <template v-else>
                  <p v-if="sourcePreview.limited" class="highlight-note">文件较大，已关闭语法高亮。</p>
                  <MarkdownContent v-if="isDocument && mode === 'preview'" ref="markdownContent"
                    as="article" :source="fileStore.currentFile.content" source-type="file"
                    class="file-markdown" aria-label="Markdown 预览"
                    @link-click="onDocumentClick" />
                  <div v-else-if="sourcePreview.useEditor" class="file-code-wrapper">
                    <CodeEditor
                      :key="previewKey"
                      :model-value="sourcePreview.content"
                      readonly
                      :language="sourcePreview.language"
                      :aria-label="`${currentName} 源码预览`"
                      :allow-add-to-chat="!!currentPath"
                      :chat-context="currentPath"
                      @add-to-chat="onAddToChat"
                      class="file-code-editor"
                    />
                  </div>
                  <pre v-else class="code-preview"><code v-html="highlightedSource.html"></code></pre>
                </template>
              </div>
              <div v-if="fileStore.currentFile.truncated" class="load-more-wrap code-load-more">
                <n-button
                  size="tiny"
                  type="primary"
                  secondary
                  :loading="fileStore.loadingMore"
                  @click="fileStore.loadMore"
                >加载更多</n-button>
              </div>
            </template>
            <EmptyState
              v-else-if="workspaceUnbound"
              class="preview-empty"
              icon="folder"
              title="尚未绑定工作目录"
              description="选择工作目录后即可浏览文件。"
            />
            <div v-else-if="fileStore.loading" class="preview-status" role="status">
              <LoadingRing />
              <span>正在读取文件…</span>
            </div>
            <EmptyState
              v-else-if="!fileStore.fileError"
              class="preview-empty"
              icon="file-text"
              title="暂未打开文件"
              description="从左侧文件树选择文件，内容会在这里显示。"
            />
          </div>
        </section>
      </div>
    </component>
  </component>
</template>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, useId, watch } from 'vue'
import { useMessage } from 'naive-ui'
import { Dialogs } from '@/api'
import { codeLanguage, exceedsCodeHighlightLimits, highlightCodeResult } from '@/composables/useCodeHighlight'
import { isCodeMirrorLanguage } from '@/composables/codeMirrorLanguage'
import { decodeBase64Text, fileAssetDataUrl, filePreviewKind } from '@/composables/filePreview'
import { copyDirectoryPath } from '@/composables/directoryMenu'
import { markdownFileLink, openWorkspaceFile } from '@/composables/useWorkspaceFile'
import type { CodeEditorSelection } from '@/composables/codeEditorSelection'
import Icon from '@/components/Icon.vue'
import EmptyState from '@/components/EmptyState.vue'
import LoadingRing from '@/components/LoadingRing.vue'
import FileMediaPreview from '@/components/FileMediaPreview.vue'
import SvgFilePreview from '@/components/SvgFilePreview.vue'
import CodeEditor from '@/components/CodeEditor.vue'
import MarkdownContent from '@/components/MarkdownContent.vue'
import WorkspaceRootSelector from '@/components/WorkspaceRootSelector.vue'
import AddWorkspaceRootDialog from '@/components/AddWorkspaceRootDialog.vue'
import { resolveWorkspaceRootPath, type WorkspaceRootScope } from '@/composables/workspaceRootPath'
import { useFileStore, type FileTreeRow } from '@/stores/file'
import { useConversationStore } from '@/stores/conversation'
import { useProjectStore } from '@/stores/project'
import {
  DEFAULT_FILE_TREE_WIDTH,
  DEFAULT_WORKSPACE_WIDTH,
  MIN_FILE_TREE_WIDTH,
  useWorkspaceStore,
} from '@/stores/workspace'

const props = defineProps<{ show: boolean; embedded?: boolean; path?: string }>()
const emit = defineEmits<{
  (e: 'update:show', value: boolean): void
  (e: 'open-file', path: string): void
}>()

const fileStore = useFileStore()
const conversationStore = useConversationStore()
const projectStore = useProjectStore()
const workspaceStore = useWorkspaceStore()
const message = useMessage()
const bindingWorkspace = ref(false)
const rechecking = ref(false)
const linkDialogOpen = ref(false)
const linkScope = ref<WorkspaceRootScope | null>(null)
const addingRoot = ref(false)

watch(() => fileStore.scopeKey, () => {
  linkDialogOpen.value = false
  linkScope.value = null
})
const treeCollapsed = computed({
  get: () => workspaceStore.state.fileTreeCollapsed,
  set: (value) => workspaceStore.setFileTreeCollapsed(value),
})
const fileBrowserEl = ref<HTMLElement>()
const fileBrowserWidth = ref(DEFAULT_WORKSPACE_WIDTH)
const treeResizerWidth = 8
const minPreviewWidth = 240
let treeResizeObserver: ResizeObserver | undefined
const treeResizing = ref(false)
let treeDrag: { pointerId: number; startX: number; startWidth: number; handle: HTMLElement } | undefined
const visible = computed({
  get: () => props.show,
  set: (value) => emit('update:show', value),
})

const activeConversation = computed(() => conversationStore.activeConversation)
const workspaceUnbound = computed(() => activeConversation.value?.workspaceMode === 'unbound')
const workspaceError = computed(() => activeConversation.value?.workspaceError ?? '')
const hasRootDirectory = computed(() => fileStore.directories[''] !== undefined)
const treeLoading = computed(() => !workspaceUnbound.value && !workspaceError.value && fileStore.loading && !hasRootDirectory.value)
const treeEmpty = computed(() => hasRootDirectory.value && fileStore.visibleRows.length === 0)
const maxTreeWidth = computed(() => Math.max(
  MIN_FILE_TREE_WIDTH,
  fileBrowserWidth.value - treeResizerWidth - minPreviewWidth,
))
const treeWidth = computed(() => Math.max(
  MIN_FILE_TREE_WIDTH,
  Math.min(workspaceStore.state.fileTreeWidth || DEFAULT_FILE_TREE_WIDTH, maxTreeWidth.value),
))
const fileBrowserStyle = computed(() => ({
  '--file-tree-width': `${treeWidth.value}px`,
  '--file-tree-resizer-width': `${treeResizerWidth}px`,
}))
const truncatedDirectories = computed(() => Object.entries(fileStore.directoryListings ?? {})
  .filter(([, listing]) => listing.truncated)
  .map(([path]) => ({ path }))
  .sort((left, right) => left.path.localeCompare(right.path)))
const currentPath = computed(() => fileStore.currentFile?.path ?? fileStore.currentAsset?.path ?? '')
const currentName = computed(() => currentPath.value.split('/').filter(Boolean).pop() ?? '')
const fileSize = computed(() => {
  const size = fileStore.currentFile?.totalSize ?? fileStore.currentAsset?.totalSize
  return size === undefined ? '' : formatSize(size)
})
const previewKind = computed(() => filePreviewKind(currentPath.value))
const modes = [
  { value: 'preview', label: '预览', icon: 'eye' },
  { value: 'source', label: '源码', icon: 'code' },
] as const
const modeGroup = useId()
const mode = ref<'preview' | 'source'>('preview')
const markdownContent = ref<InstanceType<typeof MarkdownContent> | null>(null)
const documentBody = computed(() => markdownContent.value?.body ?? null)
const isDocument = computed(() => previewKind.value === 'markdown')
const isImage = computed(() => previewKind.value === 'image')
const isSvg = computed(() => previewKind.value === 'svg')
const svgSource = computed(() => {
  const asset = fileStore.currentAsset
  return isSvg.value && asset ? decodeBase64Text(asset.data) : ''
})
const imageSource = computed(() => {
  const asset = fileStore.currentAsset
  return isImage.value && asset ? fileAssetDataUrl(asset.contentType, asset.data) : ''
})
const sourcePreview = computed(() => {
  if (isImage.value || ((isDocument.value || isSvg.value) && mode.value === 'preview')) {
    return { content: '', path: '', language: '', limited: false, useEditor: false }
  }
  const file = fileStore.currentFile
  const content = isSvg.value ? svgSource.value : file?.content ?? ''
  const path = isSvg.value ? currentPath.value : file?.path ?? currentPath.value
  const language = codeLanguage(path)
  const limited = exceedsCodeHighlightLimits(content)
  return {
    content,
    path,
    language,
    limited,
    useEditor: !!language && isCodeMirrorLanguage(language) && !limited,
  }
})
const previewScrollClasses = computed(() => ({
  'is-code': sourcePreview.value.useEditor,
  'is-empty': !fileStore.currentAsset && !fileStore.currentFile && !fileStore.loading && !fileStore.fileError,
  'is-loading': !fileStore.currentAsset && !fileStore.currentFile && fileStore.loading && !fileStore.fileError,
  'is-error': !!fileStore.fileError,
}))
const highlightedSource = computed(() => sourcePreview.value.useEditor
  ? { html: '', language: sourcePreview.value.language, limited: false }
  : highlightCodeResult(sourcePreview.value.content, sourcePreview.value.path))
const previewKey = computed(() => `${fileStore.scopeKey}:${currentPath.value}`)
watch([() => fileStore.scopeKey, currentPath], () => { mode.value = 'preview' })

function updateFileBrowserWidth(): void {
  const width = fileBrowserEl.value?.getBoundingClientRect().width
  if (width && Number.isFinite(width)) fileBrowserWidth.value = width
}

onMounted(() => {
  updateFileBrowserWidth()
  if (typeof ResizeObserver === 'undefined') return
  treeResizeObserver = new ResizeObserver(updateFileBrowserWidth)
  if (fileBrowserEl.value) treeResizeObserver.observe(fileBrowserEl.value)
})

onBeforeUnmount(() => {
  treeResizeObserver?.disconnect()
  stopTreeResize()
})

watch([treeCollapsed, () => fileStore.scopeKey], () => stopTreeResize(), { flush: 'sync' })

function startTreeResize(event: PointerEvent): void {
  if (treeCollapsed.value || event.button !== 0 || treeDrag) return
  const handle = event.currentTarget as HTMLElement
  handle.setPointerCapture(event.pointerId)
  treeDrag = { pointerId: event.pointerId, startX: event.clientX, startWidth: treeWidth.value, handle }
  treeResizing.value = true
  event.preventDefault()
}

function onTreeResize(event: PointerEvent): void {
  if (!treeDrag || treeDrag.pointerId !== event.pointerId) return
  setTreeWidth(treeDrag.startWidth + event.clientX - treeDrag.startX)
}

function stopTreeResize(event?: PointerEvent): void {
  const drag = treeDrag
  if (!drag || (event && drag.pointerId !== event.pointerId)) return
  treeDrag = undefined
  treeResizing.value = false
  if (drag.handle.hasPointerCapture(drag.pointerId)) drag.handle.releasePointerCapture(drag.pointerId)
}

function setTreeWidth(value: number): void {
  const nextWidth = Math.max(MIN_FILE_TREE_WIDTH, Math.min(maxTreeWidth.value, Math.round(value)))
  if (nextWidth !== treeWidth.value) workspaceStore.setFileTreeWidth(nextWidth)
}

function resizeTreeByKeyboard(delta: number): void {
  setTreeWidth(treeWidth.value + delta)
}

function resetTreeWidth(): void {
  setTreeWidth(DEFAULT_FILE_TREE_WIDTH)
}

async function onDocumentClick(href: string) {
  const current = fileStore.currentFile
  if (!current) return
  const target = markdownFileLink(current.path, href)
  if (!target) {
    message.warning('仅支持工作区内的相对路径和网页链接')
    return
  }
  if (target.directory) {
    if (target.path && !fileStore.expandedPaths.has(target.path)) await fileStore.toggleDir(target.path)
    return
  }
  const scope = fileStore.scopeKey
  if (target.path !== current.path) await openWorkspaceFile(target.path)
  if (!target.anchor) return
  await nextTick()
  if (scope !== fileStore.scopeKey || fileStore.currentFile?.path !== target.path || !documentBody.value) return
  const headings = documentBody.value.querySelectorAll('h1,h2,h3,h4,h5,h6')
  const heading = Array.from(headings).find(el =>
    el.textContent?.trim().toLowerCase().replace(/[^\p{L}\p{N}\s_-]/gu, '').replace(/\s+/g, '-') === target.anchor.toLowerCase())
  if (heading) heading.scrollIntoView({ block: 'start' })
  else message.info('当前已加载内容中未找到该章节')
}
const previewError = computed(() => {
  const text = fileStore.fileError ?? ''
  return /binary|二进制|nul|utf-?8/i.test(text)
    ? '该文件是二进制文件，无法进行文本预览。'
    : text
})

watch([visible, () => fileStore.scopeKey, () => props.path], ([show, , path]) => {
  if (!show || workspaceUnbound.value || workspaceError.value) return
  if (!hasRootDirectory.value) void fileStore.loadDirectory()
  if (path !== undefined && fileStore.requestedPath !== path) void fileStore.revealFile(path)
}, { immediate: true })

async function onRecheck(): Promise<void> {
  if (rechecking.value) return
  rechecking.value = true
  try {
    await conversationStore.recheckWorkspace()
    if (!activeConversation.value?.workspaceError) await fileStore.refresh()
  } catch (error: unknown) {
    message.error(error instanceof Error ? error.message : '重新核对工作区失败，请重试')
  } finally {
    rechecking.value = false
  }
}

async function chooseWorkspace(): Promise<void> {
  const id = conversationStore.activeId
  if (!id || bindingWorkspace.value) return
  bindingWorkspace.value = true
  try {
    const updated = await projectStore.chooseAndBind(id)
    if (!updated) return
    const target = conversationStore.conversations.find((item) => item.id === id)
    if (target) Object.assign(target, updated)
    await fileStore.refresh()
    message.success('工作目录已绑定')
  } catch (error: unknown) {
    message.error(error instanceof Error ? error.message : '选择工作目录失败')
  } finally {
    bindingWorkspace.value = false
  }
}

async function onAddRoot(): Promise<void> {
  const id = conversationStore.activeId
  if (!id) return
  try {
    const path = await Dialogs.OpenFile({
      Title: '添加只读工作区',
      Message: '选择允许当前对话读取的本地目录',
      CanChooseDirectories: true,
      CanChooseFiles: false,
      AllowsMultipleSelection: false,
    })
    if (path) await fileStore.addRoot(path)
  } catch (error: unknown) {
    message.error(error instanceof Error ? error.message : '添加工作区失败')
  }
}

async function onConfirmLink(): Promise<void> {
  const scope = linkScope.value
  if (!scope || addingRoot.value) return
  addingRoot.value = true
  try {
    await fileStore.addRoot(scope.absolutePath, scope)
    linkDialogOpen.value = false
    linkScope.value = null
    message.success('已添加只读目录')
  } catch (error: unknown) {
    message.error(error instanceof Error ? error.message : '添加工作区失败')
  } finally {
    addingRoot.value = false
  }
}

async function onOpenLinkedProject(): Promise<void> {
  const scope = linkScope.value
  if (!scope) return
  try {
    if (scope.conversationId !== conversationStore.activeId || scope.rootId !== fileStore.activeRootId || scope.scopeKey !== fileStore.scopeKey) {
      throw new Error('工作区已切换，请重新确认')
    }
    await projectStore.open(scope.absolutePath)
    linkDialogOpen.value = false
    linkScope.value = null
  } catch (error: unknown) {
    message.error(error instanceof Error ? error.message : '打开项目失败')
  }
}

async function onRevokeRoot(rootID: string): Promise<void> {
  try {
    await fileStore.revokeRoot(rootID)
    message.success('已移除只读目录')
  } catch (error: unknown) {
    message.error(error instanceof Error ? error.message : '移除只读目录失败')
  }
}

function treeIndent(row: FileTreeRow): Record<string, string> {
  return { '--tree-indent': `${row.depth * 12}px` }
}

function entryIcon(row: FileTreeRow): string {
  if (!row.entry.isDir) {
    const kind = filePreviewKind(row.entry.path)
    if (kind === 'image' || kind === 'svg') return 'file-image'
    if (kind === 'markdown') return 'file-markdown'
    if (kind === 'css') return 'file-code'
    return 'file-text'
  }
  return fileStore.expandedPaths.has(row.entry.path) ? 'folder-open' : 'folder'
}

function isCurrent(path: string): boolean {
  return currentPath.value === path
}

function onAddToChat(selection: CodeEditorSelection): void {
  workspaceStore.addCodeSelectionToComposer({
    ...selection,
    source: selection.source || currentPath.value,
  })
}

async function onEntryClick(entry: FileTreeRow['entry']): Promise<void> {
  if (entry.isSymlink) {
    const rootPath = fileStore.currentRoot?.path || activeConversation.value?.effectiveWorkspace || activeConversation.value?.workspacePath || ''
    linkScope.value = {
      conversationId: conversationStore.activeId ?? '',
      rootId: fileStore.activeRootId,
      scopeKey: fileStore.scopeKey,
      absolutePath: resolveWorkspaceRootPath(rootPath, entry.path),
    }
    linkDialogOpen.value = true
    return
  }
  if (entry.isDir) {
    await fileStore.toggleDir(entry.path)
    return
  }
  emit('open-file', entry.path)
}

async function onRefresh(): Promise<void> {
  await fileStore.refresh()
}

async function onCopyRootPath(path: string): Promise<void> {
  try {
    await copyDirectoryPath(path)
    message.success('目录路径已复制')
  } catch (error: unknown) {
    message.error(error instanceof Error ? error.message : '复制目录路径失败')
  }
}

function formatSize(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`
}
</script>

<style scoped>
.readonly-note {
  margin: 0;
  padding: 0 var(--w-space-2) var(--w-space-1);
  color: var(--w-color-text-2);
  font-size: var(--w-font-size-sm);
}
.link-badge {
  margin-left: var(--w-space-1);
  color: var(--w-color-text-2);
  font-size: var(--w-font-size-sm);
}
.file-embedded { height: 100%; min-height: 0; }
.file-drawer-content { display: flex; flex-direction: column; height: 100%; min-height: 0; }
.file-drawer-content :deep(.n-drawer-content-content) { flex: 1; min-height: 0; overflow: hidden; }
.file-browser {
  display: grid;
  grid-template-columns: var(--file-tree-width, 260px) var(--file-tree-resizer-width, 8px) minmax(0, 1fr);
  height: 100%;
  min-height: 0;
}
.file-browser.is-tree-collapsed { grid-template-columns: 40px minmax(0, 1fr); }
.file-browser.is-resizing-tree { cursor: col-resize; user-select: none; }
.tree-resizer {
  position: relative;
  z-index: 2;
  min-width: 0;
  cursor: col-resize;
  touch-action: none;
  user-select: none;
  background: transparent;
}
.tree-resizer::before {
  content: '';
  position: absolute;
  inset-block: 0;
  left: 50%;
  border-left: 1px solid var(--w-color-border);
  transform: translateX(-50%);
  transition: border-color 120ms ease;
}
.tree-resizer::after {
  content: '';
  position: absolute;
  top: 50%;
  left: 50%;
  width: 3px;
  height: 24px;
  border-radius: 999px;
  background: var(--w-divider-handle);
  transform: translate(-50%, -50%);
  transition: background-color 120ms ease, box-shadow 120ms ease;
}
.tree-resizer:hover,
.tree-resizer:active,
.tree-resizer:focus-visible {
  background: transparent;
  outline: none;
}
.tree-resizer:hover::before,
.tree-resizer:active::before,
.tree-resizer:focus-visible::before { border-color: var(--w-color-primary); }
.tree-resizer:hover::after,
.tree-resizer:active::after,
.tree-resizer:focus-visible::after { background: var(--w-color-primary); }
.tree-resizer:focus-visible::after { box-shadow: 0 0 0 3px color-mix(in srgb, var(--w-color-primary) 16%, transparent); }
.tree-pane {
  display: flex;
  flex-direction: column;
  container-type: inline-size;
  min-width: 0;
  min-height: 0;
}
.file-browser.is-tree-collapsed .tree-pane { border-right: 1px solid var(--w-color-border); }
.pane-toolbar, .preview-header {
  display: flex;
  flex: 0 0 var(--w-page-header-height);
  align-items: center;
  justify-content: space-between;
  gap: var(--w-space-2);
  padding: 0 var(--w-space-3);
  border-bottom: 1px solid var(--w-color-border);
}
.pane-toolbar { padding-inline: 0; }
.tree-content { display: flex; flex: 1; min-height: 0; flex-direction: column; }
.file-browser.is-tree-collapsed .pane-toolbar { justify-content: center; }
.pane-error {
  padding: var(--w-space-2) var(--w-space-3);
  color: var(--w-color-danger-text);
  font-size: var(--w-font-size-sm);
  line-height: var(--w-line-height);
}
.pane-error p { margin: 0 0 var(--w-space-2); }
.tree-scroll {
  --tree-scroll-thumb: transparent;
  flex: 1;
  min-height: 0;
  overflow: auto;
  padding: var(--w-space-1) var(--w-space-2);
  scrollbar-width: thin;
  scrollbar-gutter: stable;
  scrollbar-color: var(--tree-scroll-thumb) transparent;
  transition: scrollbar-color 0.2s ease;
}
.tree-scroll:is(:hover, :focus-within, :active) { --tree-scroll-thumb: var(--w-scrollbar-thumb); }
.tree-scroll::-webkit-scrollbar { width: var(--w-scrollbar-size); height: var(--w-scrollbar-size); }
.tree-scroll::-webkit-scrollbar-track { background: transparent; }
.tree-scroll::-webkit-scrollbar-button { display: none; width: 0; height: 0; }
.tree-scroll::-webkit-scrollbar-thumb { background: var(--tree-scroll-thumb); border-radius: 999px; }
.tree-scroll:hover::-webkit-scrollbar-thumb,
.tree-scroll:focus-within::-webkit-scrollbar-thumb,
.tree-scroll:active::-webkit-scrollbar-thumb { background: var(--w-scrollbar-thumb); }
@media (forced-colors: active) {
  .tree-scroll { scrollbar-width: auto; scrollbar-color: auto; }
  .tree-scroll::-webkit-scrollbar-thumb { background: ButtonText; }
}
.truncate-note { margin: 0; padding: var(--w-space-2); color: var(--w-color-text-3); font-size: var(--w-font-size-xs); line-height: var(--w-line-height); overflow-wrap: anywhere; }
.workspace-state { display: flex; flex-direction: column; align-items: center; gap: var(--w-space-3); text-align: center; }
.workspace-state p { margin: 0; }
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
.tree-item:hover { background: var(--w-workspace-hover-bg); color: var(--w-color-text); }
.tree-item.is-current { background: var(--w-workspace-active-bg); color: var(--w-color-selected-text); font-weight: var(--w-font-weight-medium); }
.tree-item:focus-visible { outline: 2px solid var(--w-color-primary); outline-offset: -2px; }
.tree-item .w-icon { color: var(--w-color-text-3); font-size: var(--w-font-size-lg); }
.tree-item.is-current .w-icon { color: var(--w-color-primary); }
.item-name { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.dir-status { margin-left: auto; color: var(--w-color-text-3); }
.preview-pane { display: flex; flex-direction: column; min-width: 0; min-height: 0; container-type: inline-size; background: var(--w-color-surface); }
.preview-heading { display: flex; align-items: center; min-width: 0; gap: var(--w-space-2); }
.preview-title {
  margin: 0;
  overflow: hidden;
  color: var(--w-color-text);
  font-size: var(--w-font-size-sm);
  font-weight: var(--w-font-weight-semibold);
  text-overflow: ellipsis;
  white-space: nowrap;
}
.preview-meta { flex: none; color: var(--w-color-text-3); font-size: var(--w-font-size-xs); font-variant-numeric: tabular-nums; }
.preview-meta::before { content: '·'; margin-right: var(--w-space-2); }
.preview-modes {
  display: flex;
  flex: none;
  padding: 2px;
  border: 1px solid var(--w-color-border);
  border-radius: var(--w-radius-sm);
  background: color-mix(in srgb, var(--w-color-surface-2) 55%, var(--w-color-surface));
}
.preview-modes label { position: relative; }
.preview-modes input { position: absolute; inset: 0; width: 100%; height: 100%; opacity: 0; cursor: pointer; }
.preview-modes span {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: var(--w-space-1);
  height: 24px;
  padding: 0 var(--w-space-2);
  border-radius: var(--w-radius-sm);
  color: var(--w-color-text-2);
  font-size: var(--w-font-size-xs);
  white-space: nowrap;
}
.preview-modes .w-icon { font-size: var(--w-font-size); }
.preview-modes label:hover span { color: var(--w-color-text); }
.preview-modes input:checked + span {
  background: var(--w-color-surface);
  color: var(--w-color-selected-text);
  font-weight: var(--w-font-weight-semibold);
}
.preview-modes input:focus-visible + span { outline: 2px solid var(--w-color-primary); outline-offset: 1px; }
@container (max-width: 340px) {
  .preview-modes .w-icon { display: none; }
  .preview-header { padding-inline: var(--w-space-2); }
}
@container (max-width: 265px) {
  .preview-meta { display: none; }
}
.preview-scroll {
  --preview-scroll-thumb: transparent;
  flex: 1;
  min-height: 0;
  overflow: auto;
  padding: var(--w-space-3);
  overscroll-behavior: contain;
  scrollbar-width: thin;
  scrollbar-color: var(--preview-scroll-thumb) transparent;
  transition: scrollbar-color 0.2s ease;
}
.preview-scroll:not(.is-code):not(.is-empty):not(.is-loading):not(.is-error) { scrollbar-gutter: stable; }
.preview-scroll:is(:hover, :focus-within, :active) { --preview-scroll-thumb: var(--w-scrollbar-thumb); }
.preview-scroll::-webkit-scrollbar { width: var(--w-scrollbar-size); height: var(--w-scrollbar-size); }
.preview-scroll::-webkit-scrollbar-track { background: transparent; }
.preview-scroll::-webkit-scrollbar-button { display: none; width: 0; height: 0; }
.preview-scroll::-webkit-scrollbar-thumb { background: var(--preview-scroll-thumb); border-radius: 999px; transition: background 0.2s ease; }
.preview-scroll:hover::-webkit-scrollbar-thumb,
.preview-scroll:focus-within::-webkit-scrollbar-thumb,
.preview-scroll:active::-webkit-scrollbar-thumb { background: var(--w-scrollbar-thumb); }
.preview-scroll.is-empty, .preview-scroll.is-loading, .preview-scroll.is-error { overflow: hidden; scrollbar-color: transparent transparent; }
@media (forced-colors: active) {
  .preview-scroll { scrollbar-width: auto; scrollbar-color: auto; }
  .preview-scroll::-webkit-scrollbar-thumb { background: ButtonText; }
}
.preview-error {
  display: flex;
  align-items: flex-start;
  gap: var(--w-space-2);
  max-width: 420px;
  margin: var(--w-space-4) auto;
  padding: var(--w-space-3);
  border: 1px solid color-mix(in srgb, var(--w-color-danger) 22%, var(--w-color-border));
  border-radius: var(--w-radius-md);
  background: var(--w-color-danger-soft);
  color: var(--w-color-danger-text);
  font-size: var(--w-font-size-sm);
  line-height: var(--w-line-height);
}
.preview-error p { margin: 0; }
.preview-error-icon { flex: none; margin-top: 3px; font-size: var(--w-font-size-lg); }
.preview-content { display: flex; flex-direction: column; gap: var(--w-space-3); min-height: 100%; }
.preview-scroll.is-code {
  display: flex;
  flex-direction: column;
  overflow: hidden;
  /* 外层不预留间距；滚动条通过 CM6 自身的加宽命中区避开 Windows 原生缩放边框。 */
  padding: 0;
}
.preview-scroll.is-error { padding: var(--w-space-3); }
.preview-content.is-code { flex: 1; height: auto; min-height: 0; padding: 0; }
.code-load-more { flex: 0 0 auto; padding: var(--w-space-2) 0 0; }
.preview-content.is-code .highlight-note,
.preview-content.is-code .truncate-note,
.preview-content.is-code .load-more-wrap { flex: 0 0 auto; }
.file-code-wrapper { flex: 1; min-height: 120px; overflow: hidden; }
.file-code-editor { height: 100%; min-height: 0; }
.file-markdown {
  min-width: 0;
  width: 100%;
  max-width: 820px;
  margin: 0 auto;
  padding: var(--w-space-1);
  font-size: var(--w-font-size);
  line-height: 1.75;
  overflow-wrap: anywhere;
}
.file-markdown :deep(h1) { font-size: 1.6em; }
.file-markdown :deep(h2) { font-size: 1.3em; }
.file-markdown :deep(h3) { font-size: 1.12em; }
.file-markdown :deep(h1), .file-markdown :deep(h2) {
  margin-bottom: var(--w-space-3);
  padding-bottom: var(--w-space-2);
  border-bottom: 1px solid var(--w-color-border);
}
.file-markdown :deep(hr) { border: 0; border-top: 1px solid var(--w-color-border); margin: var(--w-space-4) 0; }
.file-markdown :deep(table) { display: block; max-width: 100%; overflow-x: auto; }
.file-markdown :deep(th), .file-markdown :deep(td) { min-width: 5em; vertical-align: top; text-align: left; }
.file-markdown :deep(.image-alt) {
  display: inline-block;
  margin: 2px;
  padding: 1px 6px;
  background: var(--w-color-surface-2);
  border-radius: var(--w-radius-sm);
  color: var(--w-color-text-2);
  font-size: var(--w-font-size-xs);
}
.truncate-note { margin: 0; color: var(--w-color-warning-text); font-size: var(--w-font-size-sm); }
.highlight-note { margin: 0; color: var(--w-color-text-3); font-size: var(--w-font-size-xs); line-height: var(--w-line-height); }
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

.preview-empty {
  min-height: 100%;
  padding: var(--w-space-6);
}

.preview-empty :deep(.empty-icon) {
  width: 44px;
  height: 44px;
  border: 1px solid var(--w-color-border);
  background: transparent;
  color: var(--w-color-text-3);
  font-size: 22px;
}

.preview-empty :deep(.empty-title) {
  color: var(--w-color-text-2);
  font-weight: var(--w-font-weight-medium);
}

.preview-empty :deep(.empty-desc) {
  max-width: 30ch;
}

.preview-status {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: var(--w-space-2);
  min-height: 100%;
  color: var(--w-color-text-3);
  font-size: var(--w-font-size-sm);
}

.preview-status .loading-ring { color: var(--w-color-primary); }
</style>
