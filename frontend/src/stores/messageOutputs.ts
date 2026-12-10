import { defineStore } from 'pinia'
import { ref } from 'vue'
import type { RunArtifactDTO, RunFileDTO } from '@/api'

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
  const entries = ref<Record<string, MessageOutputsEntry>>({})
  const requests = new Map<string, number>()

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
    const prefix = `${conversationId}:`
    for (const key of Object.keys(entries.value)) {
      if (!key.startsWith(prefix)) continue
      requests.delete(key)
      delete entries.value[key]
    }
  }

  return { entries, load, forgetConversation }
})
