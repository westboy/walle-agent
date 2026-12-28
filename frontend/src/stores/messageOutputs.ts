import { defineStore } from 'pinia'
import { ref } from 'vue'
import type { RunArtifactDTO, RunFileDTO, RunFileChangedPayload, StreamEvent } from '@/api'
import { fileChangeKey, undoBlocker, type FileChangeSummary } from '../composables/messageOutputs'
import { registerMemoryDiagnostics } from '../composables/memoryDiagnostics'
import { BoundedLRU, estimateValueBytes, MEMORY_BUDGETS } from '../composables/memoryBudget'
import { useWorkspaceStore } from './workspace'

export interface MessageOutputsEntry {
  conversationId: string
  runId: string
  messageId: string
  files: RunFileDTO[]
  artifacts: RunArtifactDTO[]
  loading: boolean
  loaded: boolean
  error: string
  running: boolean
  liveFiles: Record<string, FileChangeSummary>
  unrecorded: Record<string, FileChangeSummary>
  lastFileEventSeq: number
}

const emptyEntry = (conversationId: string, runId: string, messageId: string): MessageOutputsEntry => ({
  conversationId, runId, messageId, files: [], artifacts: [], loading: false, loaded: false, error: '',
  running: false, liveFiles: {}, unrecorded: {}, lastFileEventSeq: 0,
})

function sameRun(entry: MessageOutputsEntry | undefined, conversationId: string, runId: string): entry is MessageOutputsEntry {
  return !!entry && entry.conversationId === conversationId && entry.runId === runId
}

const maxTerminalSources = 256

function sameTerminalSource(
  entry: { conversationId: string; runId: string; messageId: string } | undefined,
  conversationId: string,
  runId: string,
  messageId: string,
): boolean {
  return !!entry && entry.conversationId === conversationId && entry.runId === runId && entry.messageId === messageId
}

export const useMessageOutputsStore = defineStore('messageOutputs', () => {
  const workspaceStore = useWorkspaceStore()
  const entries = ref<Record<string, MessageOutputsEntry>>({})
  const requests = new Map<string, object>()
  const refreshTimers = new Map<string, number>()
  const refreshing = new Set<string>()
  const refreshAgain = new Set<string>()
  const pinned = new Set<string>()
  const terminalSources = new Map<string, { conversationId: string; runId: string; messageId: string }>()
  const undoRequest = ref<{ entry: MessageOutputsEntry; files: RunFileDTO[]; single: boolean } | null>(null)
  const undoing = ref(false)

  function outputEntryBytes(entry: MessageOutputsEntry): number {
    return 128 + estimateValueBytes(entry.files) + estimateValueBytes(entry.artifacts) +
      estimateValueBytes(entry.liveFiles) + estimateValueBytes(entry.unrecorded)
  }

  function cacheEntry(key: string, entry: MessageOutputsEntry): void {
    entries.value[key] = entry
    cache.set(key, entry, outputEntryBytes(entry), pinned.has(key))
    if (!cache.has(key)) delete entries.value[key]
  }

  const cache = new BoundedLRU<MessageOutputsEntry>({
    budget: MEMORY_BUDGETS.runOutputs,
    estimateBytes: outputEntryBytes,
    onEvict: (key, entry) => {
      const timer = refreshTimers.get(key)
      if (timer !== undefined) window.clearTimeout(timer)
      refreshTimers.delete(key)
      refreshing.delete(key)
      refreshAgain.delete(key)
      requests.delete(key)
      pinned.delete(key)
      if (undoRequest.value?.entry === entry) undoRequest.value = null
      delete entries.value[key]
    },
  })

  function rememberTerminal(conversationId: string, runId: string, messageId: string): void {
    terminalSources.delete(messageId)
    terminalSources.set(messageId, { conversationId, runId, messageId })
    while (terminalSources.size > maxTerminalSources) {
      const oldest = terminalSources.keys().next().value
      if (oldest === undefined) break
      terminalSources.delete(oldest)
    }
  }

  function requestUndo(entry: MessageOutputsEntry, path?: string) {
    if (entry.running || workspaceStore.selectedRootId !== 'primary' || undoing.value || entry.loading || entry.error) return
    if (path === undefined && entry.files.some(file => undoBlocker(file.undoState))) return
    const files = entry.files.filter(file => file.undoState === 'available' && !file.outsideWorkspace &&
      (path === undefined || file.relativePath === path))
    if (files.length) undoRequest.value = { entry, files, single: path !== undefined }
  }

  async function confirmUndo() {
    const request = undoRequest.value
    if (!request || undoing.value || request.entry.running) return
    const { conversationId, runId, messageId } = request.entry
    const key = conversationId + ':' + messageId
    if (entries.value[key] !== request.entry) throw new Error('文件清单已更新，请重新选择。')
    undoing.value = true
    try {
      const { RunResultService } = await import('@/api')
      if (request !== undoRequest.value) return
      const issue = await RunResultService.UndoRunFiles(conversationId, runId, request.files.map(file => file.relativePath))
      if (issue) return issue
      undoRequest.value = null
      return null
    } finally {
      // 失败也要重读，可能是清理失败或该记录已经过期。
      if (entries.value[key]?.runId === runId) await load(conversationId, runId, messageId, true, false)
      undoing.value = false
    }
  }

  function reconcileLive(base: MessageOutputsEntry, files: RunFileDTO[]): Record<string, FileChangeSummary> {
    const liveFiles = { ...base.liveFiles }
    const persistent = new Map(files.map(file => [fileChangeKey(file), file]))
    for (const [key, live] of Object.entries(liveFiles)) {
      const saved = persistent.get(key)
      if (saved) {
        liveFiles[key] = {
          ...live,
          diffState: saved.diffState ?? live.diffState,
          added: saved.added ?? live.added,
          removed: saved.removed ?? live.removed,
          recorded: true,
          undoState: saved.undoState,
          createdAt: saved.createdAt,
        }
        delete base.unrecorded[key]
      }
    }
    for (const key of Object.keys(base.unrecorded)) {
      if (persistent.has(key)) delete base.unrecorded[key]
    }
    return liveFiles
  }

  async function load(conversationId: string, runId: string, messageId: string, force = false, running?: boolean): Promise<void> {
    if (!conversationId || !runId || !messageId) return
    const key = `${conversationId}:${messageId}`
    if (force) {
      const timer = refreshTimers.get(key)
      if (timer !== undefined) window.clearTimeout(timer)
      refreshTimers.delete(key)
    }
    const current = entries.value[key]
    if (running === true && sameTerminalSource(terminalSources.get(messageId), conversationId, runId, messageId)) {
      terminalSources.delete(messageId)
    }
    if (!force && sameRun(current, conversationId, runId) && (current.loading || current.loaded)) {
      if (running !== undefined) current.running = running
      return
    }
    if (refreshing.has(key)) {
      if (force) refreshAgain.add(key)
      if (running !== undefined && sameRun(current, conversationId, runId)) current.running = running
      return
    }
    const token = {}
    requests.set(key, token)
    const base = sameRun(current, conversationId, runId) ? current : emptyEntry(conversationId, runId, messageId)
    const nextRunning = running ?? base.running
    cacheEntry(key, { ...base, conversationId, runId, messageId, running: nextRunning, loading: true, error: '' })
    if (!sameRun(entries.value[key], conversationId, runId)) return
    refreshing.add(key)
    try {
      const { RunResultService } = await import('@/api')
      const result = await RunResultService.GetRunOutputs(conversationId, runId)
      if (requests.get(key) !== token || !sameRun(entries.value[key], conversationId, runId)) return
      const latest = entries.value[key]
      const files = result?.files ?? []
      cacheEntry(key, {
        ...latest,
        files,
        artifacts: result?.artifacts ?? [],
        liveFiles: reconcileLive(latest, files),
        loading: false,
        loaded: true,
        error: '',
        running: latest.running,
      })
      if (running === false || running === undefined && !latest.running) {
        rememberTerminal(conversationId, runId, messageId)
      }
    } catch (cause: unknown) {
      if (requests.get(key) !== token || !sameRun(entries.value[key], conversationId, runId)) return
      const latest = entries.value[key]
      cacheEntry(key, {
        ...latest,
        loading: false,
        loaded: false,
        error: cause instanceof Error ? cause.message : String(cause),
      })
    } finally {
      if (requests.get(key) !== token) return
      refreshing.delete(key)
      if (refreshAgain.delete(key)) {
        scheduleRefresh(conversationId, runId, messageId, 0)
      }
    }
  }

  function scheduleRefresh(conversationId: string, runId: string, messageId: string, delay = 200): void {
    if (!conversationId || !runId || !messageId) return
    const key = `${conversationId}:${messageId}`
    if (refreshTimers.has(key)) return
    refreshTimers.set(key, window.setTimeout(() => {
      refreshTimers.delete(key)
      void load(conversationId, runId, messageId, true)
    }, delay))
  }

  function applyLiveChange(event: StreamEvent): void {
    const payload = event.payload as Partial<RunFileChangedPayload> | undefined
    if (!event.conversationId || !event.runId || !event.messageId || !Number.isSafeInteger(event.seq) || event.seq <= 0 ||
        !payload || typeof payload.path !== 'string' || !payload.path || typeof payload.source !== 'string' ||
        (payload.source !== 'file_write' && payload.source !== 'document_render') || typeof payload.state !== 'string' ||
        typeof payload.recorded !== 'boolean') return
    if (payload.recorded && (!Number.isSafeInteger(payload.added) || !Number.isSafeInteger(payload.removed) ||
        (payload.added ?? -1) < 0 || (payload.removed ?? -1) < 0)) return
    const normalizedPath = payload.path.replace(/\\/g, '/')
    if (normalizedPath.startsWith('/') || /^[A-Za-z]:\//.test(normalizedPath) || normalizedPath.split('/').includes('..')) return
    const key = `${event.conversationId}:${event.messageId}`
    if (sameTerminalSource(terminalSources.get(event.messageId), event.conversationId, event.runId, event.messageId)) return
    const current = entries.value[key]
    if (current && (current.conversationId !== event.conversationId || current.runId !== event.runId)) return
    if (event.seq <= (current?.lastFileEventSeq ?? 0)) return
    const base = current ?? emptyEntry(event.conversationId, event.runId, event.messageId)
    const fileKey = fileChangeKey({ source: payload.source, relativePath: normalizedPath })
    const previous = base.liveFiles[fileKey]
    const callRefs = [...(previous?.callRefs ?? [])]
    if (previous?.batchId && previous.callId &&
        !callRefs.some(ref => ref.batchId === previous.batchId && ref.callId === previous.callId)) {
      callRefs.push({ batchId: previous.batchId, callId: previous.callId })
    }
    if (payload.batchId && payload.callId &&
        !callRefs.some(ref => ref.batchId === payload.batchId && ref.callId === payload.callId)) {
      callRefs.push({ batchId: payload.batchId, callId: payload.callId })
    }
    const summary: FileChangeSummary = {
      relativePath: normalizedPath,
      source: payload.source,
      diffState: payload.recorded ? payload.state : 'unrecorded',
      added: payload.recorded ? payload.added ?? 0 : 0,
      removed: payload.recorded ? payload.removed ?? 0 : 0,
      recorded: payload.recorded,
      outsideWorkspace: false,
      batchId: previous?.batchId || payload.batchId || undefined,
      callId: previous?.callId || payload.callId || undefined,
      callRefs: callRefs.length ? callRefs : undefined,
      seq: event.seq,
    }
    const liveFiles = { ...base.liveFiles, [fileKey]: summary }
    const unrecorded = { ...base.unrecorded }
    if (payload.recorded) delete unrecorded[fileKey]
    else unrecorded[fileKey] = summary
    cacheEntry(key, {
      ...base,
      running: true,
      liveFiles,
      unrecorded,
      lastFileEventSeq: event.seq,
    })
    scheduleRefresh(event.conversationId, event.runId, event.messageId)
  }

  function reconcile(conversationId: string, runId: string, messageId: string): Promise<void> {
    return load(conversationId, runId, messageId, true, false)
  }

  function touch(conversationId: string, messageId: string): void {
    cache.touch(`${conversationId}:${messageId}`)
  }

  function setPinned(conversationId: string, messageId: string, value: boolean): void {
    const key = `${conversationId}:${messageId}`
    if (value) pinned.add(key)
    else pinned.delete(key)
    cache.pin(key, value)
    if (!value) {
      const entry = entries.value[key]
      if (entry && !entry.running) cache.delete(key)
    }
  }

  function forgetConversation(conversationId: string): void {
    if (undoRequest.value?.entry.conversationId === conversationId) undoRequest.value = null
    const prefix = `${conversationId}:`
    for (const key of cache.keys()) {
      if (key.startsWith(prefix)) cache.delete(key)
    }
  }

  registerMemoryDiagnostics('messageOutputs', () => ({
    entries: cache.size,
    bytes: cache.bytes,
    evictions: cache.evictions,
    pinned: pinned.size,
    refreshTimers: refreshTimers.size,
    refreshing: refreshing.size,
    terminalSources: terminalSources.size,
    maxEntries: cache.budget.maxEntries,
    maxBytes: cache.budget.maxBytes,
  }))

  return {
    entries, load, reconcile, applyLiveChange, scheduleRefresh, forgetConversation, setPinned, touch,
    undoRequest, undoing, requestUndo, confirmUndo,
  }
})
