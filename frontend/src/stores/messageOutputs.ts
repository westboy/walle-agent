import { defineStore } from 'pinia'
import { ref } from 'vue'
import type { RunArtifactDTO, RunFileDTO } from '@/api'
import { undoBlocker } from '../composables/messageOutputs'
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
}

export const useMessageOutputsStore = defineStore('messageOutputs', () => {
  const workspaceStore = useWorkspaceStore()
  const entries = ref<Record<string, MessageOutputsEntry>>({})
  const requests = new Map<string, number>()
  const undoRequest = ref<{ entry: MessageOutputsEntry; files: RunFileDTO[]; single: boolean } | null>(null)
  const undoing = ref(false)

  function requestUndo(entry: MessageOutputsEntry, path?: string) {
    if (workspaceStore.selectedRootId !== 'primary' || undoing.value || entry.loading || entry.error) return
    if (path === undefined && entry.files.some(file => undoBlocker(file.undoState))) return
    const files = entry.files.filter(file => file.undoState === 'available' && !file.outsideWorkspace &&
      (path === undefined || file.relativePath === path))
    if (files.length) undoRequest.value = { entry, files, single: path !== undefined }
  }

  async function confirmUndo() {
    const request = undoRequest.value
    if (!request || undoing.value) return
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
      if (entries.value[key]?.runId === runId) await load(conversationId, runId, messageId, true)
      undoing.value = false
    }
  }

  async function load(conversationId: string, runId: string, messageId: string, force = false): Promise<void> {
    if (!conversationId || !runId || !messageId) return
    const key = `${conversationId}:${messageId}`
    const current = entries.value[key]
    if (!force && current?.conversationId === conversationId && current.runId === runId &&
        (current.loading || current.loaded)) return
    const request = (requests.get(key) ?? 0) + 1
    requests.set(key, request)
    entries.value[key] = {
      conversationId,
      runId,
      messageId,
      files: current?.files ?? [],
      artifacts: current?.artifacts ?? [],
      loading: true,
      loaded: false,
      error: '',
    }
    try {
      const { RunResultService } = await import('@/api')
      const result = await RunResultService.GetRunOutputs(conversationId, runId)
      if (requests.get(key) !== request) return
      entries.value[key] = {
        conversationId,
        runId,
        messageId,
        files: result?.files ?? [],
        artifacts: result?.artifacts ?? [],
        loading: false,
        loaded: true,
        error: '',
      }
    } catch (cause: unknown) {
      if (requests.get(key) !== request) return
      entries.value[key] = {
        conversationId,
        runId,
        messageId,
        files: current?.files ?? [],
        artifacts: current?.artifacts ?? [],
        loading: false,
        loaded: false,
        error: cause instanceof Error ? cause.message : String(cause),
      }
    }
  }

  function forgetConversation(conversationId: string): void {
    if (undoRequest.value?.entry.conversationId === conversationId) undoRequest.value = null
    const prefix = `${conversationId}:`
    for (const key of Object.keys(entries.value)) {
      if (!key.startsWith(prefix)) continue
      requests.delete(key)
      delete entries.value[key]
    }
  }

  return { entries, load, forgetConversation, undoRequest, undoing, requestUndo, confirmUndo }
})
