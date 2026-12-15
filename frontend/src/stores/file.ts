/* File Store：用户侧文件浏览状态。请求始终携带当前会话 ID，
 * 切换会话时清空视图并拒绝迟到响应。 */
import { computed, ref, watch } from 'vue'
import { defineStore } from 'pinia'
import { FileService, type FileContentDTO, type FileEntryDTO, type FileListResultDTO } from '@/api'
import { useConversationStore } from './conversation'

/** 目录树中的一行可见数据，depth 用于组件按层级缩进。 */
export type FileTreeRow = { entry: FileEntryDTO; depth: number }

function normalizePath(path: string): string {
  return path.replace(/\\/g, '/').replace(/^\/+|\/+$/g, '')
}

function errorMessage(error: unknown): string {
  if (error instanceof Error && error.message) return error.message
  if (typeof error === 'string' && error) return error
  if (typeof error === 'object' && error && 'message' in error) {
    const message = (error as { message?: unknown }).message
    if (typeof message === 'string' && message) return message
  }
  return '文件操作失败，请稍后重试'
}

/** 按已返回内容计算行数，避免把末尾换行误算为空行。 */
function countLines(content: string): number {
  if (!content) return 0
  const lines = content.replace(/\r\n/g, '\n').split('\n')
  if (lines[lines.length - 1] === '') lines.pop()
  return lines.length
}

export const useFileStore = defineStore('file', () => {
  const conversationStore = useConversationStore()
  const conversationId = computed(() => conversationStore.activeId)
  const activeConversation = computed(() =>
    conversationStore.conversations.find((entry) => entry.id === conversationId.value),
  )
  const scopeKey = computed(() => [
    conversationId.value ?? 'none',
    activeConversation.value?.effectiveWorkspace || activeConversation.value?.workspacePath || 'unbound',
    activeConversation.value?.workspaceMode ?? 'unbound', activeConversation.value?.workspaceError ?? '',
  ].join('|'))
  const directories = ref<Record<string, FileEntryDTO[]>>(Object.create(null) as Record<string, FileEntryDTO[]>)
  const directoryListings = ref<Record<string, FileListResultDTO>>(Object.create(null) as Record<string, FileListResultDTO>)
  const expandedPaths = ref<Set<string>>(new Set())
  const currentFile = ref<FileContentDTO | null>(null)
  const requestedPath = ref('')
  const directoryError = ref<string | null>(null)
  const fileError = ref<string | null>(null)
  const error = computed(() => fileError.value ?? directoryError.value)
  const loadingMore = ref(false)
  const loadingDirectories = ref<Set<string>>(new Set())
  const pendingOperations = ref(0)
  const loading = computed(() => pendingOperations.value > 0)
  let fileRequestId = 0
  let conversationGeneration = 0
  const directoryRequests = new Map<string, number>()

  watch(scopeKey, () => {
    conversationGeneration += 1
    fileRequestId += 1
    directoryRequests.clear()
    directories.value = Object.create(null) as Record<string, FileEntryDTO[]>
    directoryListings.value = Object.create(null) as Record<string, FileListResultDTO>
    expandedPaths.value = new Set()
    currentFile.value = null
    requestedPath.value = ''
    directoryError.value = null
    fileError.value = null
    loadingMore.value = false
    loadingDirectories.value = new Set()
  }, { immediate: true })

  function requireConversationId(): string {
    if (!conversationId.value) throw new Error('请先选择对话')
    return conversationId.value
  }

  /** 扁平化当前展开的目录分支，供树组件直接渲染。 */
  const visibleRows = computed<FileTreeRow[]>(() => {
    const rows: FileTreeRow[] = []
    const append = (path: string, depth: number) => {
      const entries = directories.value[path]
      if (!entries) return
      for (const entry of entries) {
        rows.push({ entry, depth })
        if (entry.isDir && expandedPaths.value.has(entry.path)) {
          append(entry.path, depth + 1)
        }
      }
    }
    append('', 0)
    return rows
  })

  /** 加载目录并缓存；空路径代表工作区根目录。 */
  async function loadDirectory(path = '', force = false): Promise<FileEntryDTO[] | null> {
    const id = conversationId.value
    if (!id) {
      directoryError.value = '请先选择对话'
      return null
    }
    const generation = conversationGeneration
    const key = normalizePath(path)
    if (!force && directories.value[key]) return directories.value[key]
    const requestId = (directoryRequests.get(key) ?? 0) + 1
    directoryRequests.set(key, requestId)

    pendingOperations.value += 1
    loadingDirectories.value.add(key)
    directoryError.value = null
    try {
      const listing = await FileService.ListDirectory(id, key)
      if (generation !== conversationGeneration || id !== conversationId.value || directoryRequests.get(key) !== requestId) return null
      const entries = listing?.entries ?? []
      directories.value[key] = entries
      directoryListings.value[key] = listing ?? { entries, truncated: false, stopReason: '' }
      return entries
    } catch (cause) {
      if (generation === conversationGeneration && id === conversationId.value && directoryRequests.get(key) === requestId) {
        directoryError.value = errorMessage(cause)
      }
      return null
    } finally {
      if (generation === conversationGeneration && directoryRequests.get(key) === requestId) {
        loadingDirectories.value.delete(key)
      }
      pendingOperations.value -= 1
    }
  }

  /** 展开时按需加载目录，折叠时不丢弃缓存。 */
  async function toggleDir(path: string): Promise<void> {
    const key = normalizePath(path)
    if (expandedPaths.value.has(key)) {
      expandedPaths.value.delete(key)
      return
    }

    expandedPaths.value.add(key)
    if (!directories.value[key]) {
      const entries = await loadDirectory(key)
      if (!entries) expandedPaths.value.delete(key)
    }
  }

  /** 打开文件并从第一行开始读取默认分页。 */
  async function openFile(path: string): Promise<void> {
    const id = requireConversationId()
    const generation = conversationGeneration
    const requestId = ++fileRequestId
    requestedPath.value = normalizePath(path)
    pendingOperations.value += 1
    fileError.value = null
    currentFile.value = null
    try {
      const file = await FileService.ReadFile(id, normalizePath(path), 1, 500)
      if (requestId !== fileRequestId || generation !== conversationGeneration || id !== conversationId.value) return
      currentFile.value = file
    } catch (cause) {
      if (requestId !== fileRequestId || generation !== conversationGeneration || id !== conversationId.value) return
      fileError.value = errorMessage(cause)
    } finally {
      pendingOperations.value -= 1
    }
  }

  /** 展开目标文件的父目录并打开预览，供全局搜索直接定位文件。 */
  async function revealFile(path: string): Promise<void> {
    const id = requireConversationId()
    const generation = conversationGeneration
    const normalized = normalizePath(path)
    // 标签可能在父目录加载期间切换，旧请求不能再打开此前的文件。
    const requestId = ++fileRequestId
    requestedPath.value = normalized
    currentFile.value = null
    fileError.value = null
    if (!normalized) return
    const parts = normalized.split('/').filter(Boolean)
    let current = ''
    for (let i = 0; i < parts.length - 1; i++) {
      if (requestId !== fileRequestId || generation !== conversationGeneration || id !== conversationId.value) return
      current = current ? `${current}/${parts[i]}` : parts[i]
      expandedPaths.value.add(current)
      await loadDirectory(current)
    }
    if (requestId === fileRequestId && generation === conversationGeneration && id === conversationId.value) await openFile(normalized)
  }

  /** 追加下一页；offset 严格累加已返回行数。 */
  async function loadMore(): Promise<void> {
    const file = currentFile.value
    if (!file || !file.truncated || loadingMore.value) return

    const id = requireConversationId()
    const generation = conversationGeneration
    const requestId = fileRequestId
    const offset = countLines(file.content) + 1
    loadingMore.value = true
    fileError.value = null
    try {
      const next = await FileService.ReadFile(id, file.path, offset, 500)
      if (requestId !== fileRequestId || generation !== conversationGeneration || id !== conversationId.value || currentFile.value?.path !== file.path) return
      const separator = file.content && !file.content.endsWith('\n') && next.content ? '\n' : ''
      currentFile.value = {
        ...next,
        content: file.content + separator + next.content,
      }
    } catch (cause) {
      if (requestId === fileRequestId && generation === conversationGeneration && id === conversationId.value) fileError.value = errorMessage(cause)
    } finally {
      if (generation === conversationGeneration) loadingMore.value = false
    }
  }

  /** 刷新根目录、已展开目录与当前文件，使外部变更可见。 */
  async function refresh(): Promise<void> {
    const id = requireConversationId()
    const generation = conversationGeneration
    const paths = new Set(['', ...expandedPaths.value])
    const filePath = currentFile.value?.path
    await Promise.all([...paths].map((path) => loadDirectory(path, true)))
    if (generation !== conversationGeneration || id !== conversationId.value) return
    if (filePath && currentFile.value?.path === filePath) await openFile(filePath)
  }

  return {
    scopeKey,
    directories,
    directoryListings,
    expandedPaths,
    currentFile,
    requestedPath,
    directoryError,
    fileError,
    error,
    loading,
    loadingMore,
    loadingDirectories,
    visibleRows,
    loadDirectory,
    toggleDir,
    openFile,
    revealFile,
    loadMore,
    refresh,
  }
})
