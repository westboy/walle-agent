/* File Store：用户侧文件浏览状态。目录缓存与展开集合独立于会话，
 * 便于后续在同一接口上接入会话级工作区。 */
import { computed, ref } from 'vue'
import { defineStore } from 'pinia'
import { FileService, type FileContentDTO, type FileEntryDTO } from '@/api'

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
  const directories = ref<Record<string, FileEntryDTO[]>>(Object.create(null) as Record<string, FileEntryDTO[]>)
  const expandedPaths = ref<Set<string>>(new Set())
  const currentFile = ref<FileContentDTO | null>(null)
  const directoryError = ref<string | null>(null)
  const fileError = ref<string | null>(null)
  const error = computed(() => fileError.value ?? directoryError.value)
  const loadingMore = ref(false)
  const loadingDirectories = ref<Set<string>>(new Set())
  const pendingOperations = ref(0)
  const loading = computed(() => pendingOperations.value > 0)
  let fileRequestId = 0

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
    const key = normalizePath(path)
    if (!force && directories.value[key]) return directories.value[key]

    pendingOperations.value += 1
    loadingDirectories.value.add(key)
    directoryError.value = null
    try {
      const entries = await FileService.ListDirectory(key)
      directories.value[key] = entries
      return entries
    } catch (cause) {
      directoryError.value = errorMessage(cause)
      return null
    } finally {
      loadingDirectories.value.delete(key)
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
    const requestId = ++fileRequestId
    pendingOperations.value += 1
    fileError.value = null
    currentFile.value = null
    try {
      const file = await FileService.ReadFile(normalizePath(path), 1, 500)
      if (requestId !== fileRequestId) return
      currentFile.value = file
    } catch (cause) {
      if (requestId !== fileRequestId) return
      fileError.value = errorMessage(cause)
    } finally {
      pendingOperations.value -= 1
    }
  }

  /** 展开目标文件的父目录并打开预览，供全局搜索直接定位文件。 */
  async function revealFile(path: string): Promise<void> {
    const normalized = normalizePath(path)
    const parts = normalized.split('/').filter(Boolean)
    let current = ''
    for (let i = 0; i < parts.length - 1; i++) {
      current = current ? `${current}/${parts[i]}` : parts[i]
      expandedPaths.value.add(current)
      await loadDirectory(current)
    }
    await openFile(normalized)
  }

  /** 追加下一页；offset 严格累加已返回行数。 */
  async function loadMore(): Promise<void> {
    const file = currentFile.value
    if (!file || !file.truncated || loadingMore.value) return

    const requestId = fileRequestId
    const offset = countLines(file.content) + 1
    loadingMore.value = true
    fileError.value = null
    try {
      const next = await FileService.ReadFile(file.path, offset, 500)
      if (requestId !== fileRequestId || currentFile.value?.path !== file.path) return
      const separator = file.content && !file.content.endsWith('\n') && next.content ? '\n' : ''
      currentFile.value = {
        ...next,
        content: file.content + separator + next.content,
      }
    } catch (cause) {
      if (requestId === fileRequestId) fileError.value = errorMessage(cause)
    } finally {
      loadingMore.value = false
    }
  }

  /** 刷新根目录、已展开目录与当前文件，使外部变更可见。 */
  async function refresh(): Promise<void> {
    const paths = new Set(['', ...expandedPaths.value])
    const filePath = currentFile.value?.path
    await Promise.all([...paths].map((path) => loadDirectory(path, true)))
    if (filePath && currentFile.value?.path === filePath) await openFile(filePath)
  }

  return {
    directories,
    expandedPaths,
    currentFile,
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
