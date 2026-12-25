/* File Store：用户侧文件浏览状态。请求始终携带当前会话 ID，
 * 切换会话、工作区根或标签时清空视图并拒绝迟到响应。 */
import { computed, nextTick, ref, watch } from 'vue'
import { defineStore } from 'pinia'
import { FileService, ProjectService, type FileAssetDTO, type FileContentDTO, type FileEntryDTO, type FileListResultDTO, type WorkspaceRootDTO } from '@/api'
import { useConversationStore } from './conversation'
import { useWorkspaceStore } from './workspace'
import type { WorkspaceRootScope } from '@/composables/workspaceRootPath'
import { filePreviewKind, normalizeFileReference, shouldAutoLoadTextFile } from '@/composables/filePreview'

const FILE_PAGE_LIMIT = 500
const AUTO_LOAD_PAGE_LIMIT = 2000

/** 目录树中的一行可见数据，depth 用于组件按层级缩进。 */
export type FileTreeRow = { entry: FileEntryDTO; depth: number }

function normalizePath(path: string): string {
  return path.replace(/\\/g, '/').replace(/^\/+|\/+$/g, '')
}

/** 优先精确根相对路径，其次按路径后缀或文件名定位聊天中的文件引用。 */
function resolveFileReference(path: string, entries: FileEntryDTO[]): string {
  const expected = path.toLowerCase()
  const candidates = entries.map(entry => normalizePath(entry.path)).filter(Boolean)
  const exact = candidates.find(candidate => candidate.toLowerCase() === expected)
  if (exact) return exact
  const matches = candidates.filter(candidate => {
    const normalized = candidate.toLowerCase()
    return normalized.endsWith('/' + expected) ||
      (!expected.includes('/') && normalized.split('/').pop() === expected)
  })
  if (matches.length === 1) return matches[0]
  if (matches.length > 1) {
    throw new Error(`找到多个匹配“${path}”的文件，请使用完整路径或在文件树中选择`)
  }
  return ''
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
  const workspaceStore = useWorkspaceStore()
  const conversationId = computed(() => conversationStore.activeId)
  const activeConversation = computed(() => conversationStore.activeConversation)
  const roots = ref<WorkspaceRootDTO[]>([])
  const activeRootId = ref('primary')
  const rootsLoading = ref(false)
  const rootError = ref('')
  const currentRoot = computed(() => roots.value.find((root) => root.id === activeRootId.value) ?? null)
  const isAdditionalRoot = computed(() => activeRootId.value !== 'primary')
  const rootScopeKey = computed(() => [
    conversationId.value ?? 'none',
    activeConversation.value?.effectiveWorkspace || activeConversation.value?.workspacePath || 'unbound',
    activeConversation.value?.workspaceMode ?? 'unbound', activeConversation.value?.workspaceError ?? '',
  ].join('|'))
  const scopeKey = computed(() => `${rootScopeKey.value}|${activeRootId.value}`)
  const directories = ref<Record<string, FileEntryDTO[]>>(Object.create(null) as Record<string, FileEntryDTO[]>)
  const directoryListings = ref<Record<string, FileListResultDTO>>(Object.create(null) as Record<string, FileListResultDTO>)
  const expandedPaths = ref<Set<string>>(new Set())
  const currentFile = ref<FileContentDTO | null>(null)
  const currentAsset = ref<FileAssetDTO | null>(null)
  const requestedPath = ref('')
  const directoryError = ref<string | null>(null)
  const fileError = ref<string | null>(null)
  const error = computed(() => fileError.value ?? directoryError.value ?? rootError.value)
  const loadingMore = ref(false)
  const loadingDirectories = ref<Set<string>>(new Set())
  const pendingOperations = ref(0)
  const loading = computed(() => pendingOperations.value > 0)
  let fileRequestId = 0
  let rootsRequestId = 0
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
    currentAsset.value = null
    requestedPath.value = ''
    directoryError.value = null
    fileError.value = null
    loadingMore.value = false
    loadingDirectories.value = new Set()
    workspaceStore.setSelectedRoot(activeRootId.value)
  }, { immediate: true })

  watch(rootScopeKey, async () => {
    rootsRequestId += 1
    roots.value = []
    rootError.value = ''
    activeRootId.value = 'primary'
    await loadRoots()
  }, { immediate: true })

  watch(() => workspaceStore.selectedRootId, (rootID) => {
    if (activeRootId.value !== rootID) activeRootId.value = rootID || 'primary'
  })

  function requireConversationId(): string {
    if (!conversationId.value) throw new Error('请先选择对话')
    return conversationId.value
  }

  async function loadRoots(): Promise<void> {
    const id = conversationId.value
    if (!id || activeConversation.value?.workspaceMode === 'unbound' || activeConversation.value?.workspaceError) {
      roots.value = []
      rootError.value = ''
      return
    }
    const requestId = ++rootsRequestId
    const scope = rootScopeKey.value
    rootsLoading.value = true
    try {
      const result = await ProjectService.ListWorkspaceRoots(id)
      if (id !== conversationId.value || requestId !== rootsRequestId || scope !== rootScopeKey.value) return
      roots.value = result ?? []
      if (activeRootId.value !== 'primary' && !roots.value.some((root) => root.id === activeRootId.value)) {
        activeRootId.value = 'primary'
      }
      rootError.value = ''
    } catch (cause) {
      if (id === conversationId.value && requestId === rootsRequestId && scope === rootScopeKey.value) rootError.value = errorMessage(cause)
    } finally {
      if (id === conversationId.value && requestId === rootsRequestId && scope === rootScopeKey.value) rootsLoading.value = false
    }
  }

  async function selectRoot(rootID: string): Promise<void> {
    if (rootID !== 'primary' && !roots.value.some((root) => root.id === rootID)) return
    if (activeRootId.value === rootID) return
    activeRootId.value = rootID
    workspaceStore.setSelectedRoot(rootID)
    await nextTick()
    await loadDirectory()
  }

  async function addRoot(path: string, expected?: WorkspaceRootScope): Promise<WorkspaceRootDTO | null> {
    const id = requireConversationId()
    if (expected && (expected.conversationId !== id || expected.rootId !== activeRootId.value || expected.scopeKey !== scopeKey.value)) {
      throw new Error('目录已切换，请重新确认添加')
    }
    const root = await ProjectService.AddWorkspaceRoot(id, path)
    await loadRoots()
    if (root) await selectRoot(root.id)
    return root
  }

  async function revokeRoot(rootID: string): Promise<void> {
    const id = requireConversationId()
    await ProjectService.RevokeWorkspaceRoot(id, rootID)
    workspaceStore.removeRootState(id, activeConversation.value?.effectiveWorkspace || activeConversation.value?.workspacePath || 'unbound', rootID)
    if (activeRootId.value === rootID) activeRootId.value = 'primary'
    await loadRoots()
    await nextTick()
    await loadDirectory()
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
    const rootID = activeRootId.value
    if (!force && directories.value[key]) return directories.value[key]
    const requestId = (directoryRequests.get(key) ?? 0) + 1
    directoryRequests.set(key, requestId)

    pendingOperations.value += 1
    loadingDirectories.value.add(key)
    directoryError.value = null
    try {
      const listing = rootID === 'primary'
        ? await FileService.ListDirectory(id, key)
        : await FileService.ListDirectoryAtRoot(id, rootID, key)
      if (generation !== conversationGeneration || id !== conversationId.value || rootID !== activeRootId.value || directoryRequests.get(key) !== requestId) return null
      const entries = listing?.entries ?? []
      directories.value[key] = entries
      directoryListings.value[key] = listing ?? { entries, truncated: false, stopReason: '' }
      return entries
    } catch (cause) {
      if (generation === conversationGeneration && id === conversationId.value && rootID === activeRootId.value && directoryRequests.get(key) === requestId) {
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

    const generation = conversationGeneration
    const rootID = activeRootId.value
    expandedPaths.value.add(key)
    if (!directories.value[key]) {
      const entries = await loadDirectory(key)
      if (!entries && generation === conversationGeneration && rootID === activeRootId.value) expandedPaths.value.delete(key)
    }
  }

  /** 打开文件并从第一行开始读取默认分页。 */
  async function openFile(path: string): Promise<void> {
    const id = requireConversationId()
    const generation = conversationGeneration
    const rootID = activeRootId.value
    const requestId = ++fileRequestId
    loadingMore.value = false
    requestedPath.value = normalizePath(path)
    pendingOperations.value += 1
    fileError.value = null
    currentFile.value = null
    currentAsset.value = null
    try {
      const normalized = normalizePath(path)
      const kind = filePreviewKind(normalized)
      if (kind === 'image' || kind === 'svg') {
        const asset = rootID === 'primary'
          ? await FileService.ReadFileAsset(id, normalized)
          : await FileService.ReadFileAssetAtRoot(id, rootID, normalized)
        if (requestId !== fileRequestId || generation !== conversationGeneration || id !== conversationId.value || rootID !== activeRootId.value) return
        currentAsset.value = asset
        return
      }
      const file = rootID === 'primary'
        ? await FileService.ReadFile(id, normalized, 1, FILE_PAGE_LIMIT)
        : await FileService.ReadFileAtRoot(id, rootID, normalized, 1, FILE_PAGE_LIMIT)
      if (requestId !== fileRequestId || generation !== conversationGeneration || id !== conversationId.value || rootID !== activeRootId.value) return
      currentFile.value = file
      if (file.truncated && shouldAutoLoadTextFile(file.path, file.totalSize)) await loadMore()
    } catch (cause) {
      if (requestId === fileRequestId && generation === conversationGeneration && id === conversationId.value && rootID === activeRootId.value) {
        fileError.value = errorMessage(cause)
      }
    } finally {
      pendingOperations.value -= 1
    }
  }

  /** 打开回复中的文件引用；裸文件名先在工作区内定位，避免误当成根目录文件。 */
  async function openFileReference(reference: string): Promise<void> {
    const path = normalizeFileReference(reference)
    if (!path) return
    const id = requireConversationId()
    const generation = conversationGeneration
    const rootID = activeRootId.value
    const result = rootID === 'primary'
      ? await FileService.SearchFiles(id, path)
      : await FileService.SearchFilesAtRoot(id, rootID, path)
    if (generation !== conversationGeneration || id !== conversationId.value || rootID !== activeRootId.value) return
    let resolved = resolveFileReference(path, result?.entries ?? [])
    if (!resolved) {
      if (!path.includes('/')) throw new Error(`工作区中未找到文件：${reference}`)
      resolved = path
    }
    if (generation !== conversationGeneration || id !== conversationId.value || rootID !== activeRootId.value) return
    workspaceStore.openFile(resolved)
    await revealFile(resolved)
  }

  /** 展开目标文件的父目录并打开预览，供全局搜索直接定位文件。 */
  async function revealFile(path: string): Promise<void> {
    const id = requireConversationId()
    const generation = conversationGeneration
    const rootID = activeRootId.value
    const normalized = normalizePath(path)
    const requestId = ++fileRequestId
    loadingMore.value = false
    requestedPath.value = normalized
    currentFile.value = null
    currentAsset.value = null
    fileError.value = null
    if (!normalized) return
    const parts = normalized.split('/').filter(Boolean)
    let current = ''
    for (let i = 0; i < parts.length - 1; i++) {
      if (requestId !== fileRequestId || generation !== conversationGeneration || id !== conversationId.value || rootID !== activeRootId.value) return
      current = current ? `${current}/${parts[i]}` : parts[i]
      expandedPaths.value.add(current)
      await loadDirectory(current)
    }
    if (requestId === fileRequestId && generation === conversationGeneration && id === conversationId.value && rootID === activeRootId.value) await openFile(normalized)
  }

  /** 追加下一页；小体积代码/纯文本自动续页至完整，大文件仍由用户手动加载。 */
  async function loadMore(): Promise<void> {
    const initial = currentFile.value
    if (!initial || !initial.truncated || loadingMore.value) return

    const id = requireConversationId()
    const generation = conversationGeneration
    const rootID = activeRootId.value
    const requestId = fileRequestId
    let file = initial
    loadingMore.value = true
    fileError.value = null
    try {
      do {
        const offset = countLines(file.content) + 1
        const limit = shouldAutoLoadTextFile(file.path, file.totalSize) ? AUTO_LOAD_PAGE_LIMIT : FILE_PAGE_LIMIT
        const next = rootID === 'primary'
          ? await FileService.ReadFile(id, file.path, offset, limit)
          : await FileService.ReadFileAtRoot(id, rootID, file.path, offset, limit)
        if (requestId !== fileRequestId || generation !== conversationGeneration || id !== conversationId.value || rootID !== activeRootId.value || currentFile.value?.path !== initial.path) return
        const separator = file.content && !file.content.endsWith('\n') && next.content ? '\n' : ''
        const content = file.content + separator + next.content
        if (content === file.content) break
        file = { ...next, content }
        currentFile.value = file
      } while (file.truncated && shouldAutoLoadTextFile(file.path, file.totalSize))
    } catch (cause) {
      if (requestId === fileRequestId && generation === conversationGeneration && id === conversationId.value && rootID === activeRootId.value) fileError.value = errorMessage(cause)
    } finally {
      if (requestId === fileRequestId && generation === conversationGeneration) loadingMore.value = false
    }
  }

  /** 刷新根目录、已展开目录与当前文件，使外部变更可见。 */
  async function refresh(): Promise<void> {
    const id = requireConversationId()
    const generation = conversationGeneration
    const paths = new Set(['', ...expandedPaths.value])
    const filePath = currentFile.value?.path ?? currentAsset.value?.path
    await Promise.all([...paths].map((path) => loadDirectory(path, true)))
    if (generation !== conversationGeneration || id !== conversationId.value) return
    if (filePath && (currentFile.value?.path === filePath || currentAsset.value?.path === filePath)) await openFile(filePath)
  }

  return {
    scopeKey, roots, activeRootId, currentRoot, isAdditionalRoot, rootsLoading, rootError,
    loadRoots, selectRoot, addRoot, revokeRoot,
    directories, directoryListings, expandedPaths, currentFile, currentAsset, requestedPath,
    directoryError, fileError, error, loading, loadingMore, loadingDirectories, visibleRows,
    loadDirectory, toggleDir, openFile, openFileReference, revealFile, loadMore, refresh,
  }
})
