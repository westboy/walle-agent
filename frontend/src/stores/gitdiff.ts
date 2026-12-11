import { defineStore } from 'pinia'
import { computed, ref, watch } from 'vue'
import { FileService, type GitChangeDTO, type GitChangesDTO, type GitDiffDTO } from '@/api'
import { useConversationStore } from './conversation'

export const useGitDiffStore = defineStore('gitdiff', () => {
  const conversationStore = useConversationStore()
  const conversationId = computed(() => conversationStore.activeId)
  const activeConversation = computed(() =>
    conversationStore.conversations.find((entry) => entry.id === conversationId.value),
  )
  const rootKey = computed(() => activeConversation.value?.effectiveWorkspace || activeConversation.value?.workspacePath || 'unbound')
  const workspaceError = computed(() => activeConversation.value?.workspaceError ?? '')
  const snapshot = ref<GitChangesDTO | null>(null)
  const selected = ref<GitChangeDTO | null>(null)
  const diff = ref<GitDiffDTO | null>(null)
  const loading = ref(false)
  const diffLoading = ref(false)
  const error = ref('')
  let generation = 0
  let diffRequest = 0

  watch([conversationId, rootKey, workspaceError], () => {
    generation += 1
    diffRequest += 1
    snapshot.value = null
    selected.value = null
    diff.value = null
    error.value = ''
    loading.value = false
    diffLoading.value = false
    if (conversationId.value && !workspaceError.value) void load()
  }, { immediate: true })

  async function load(): Promise<void> {
    const id = conversationId.value
    if (!id || workspaceError.value) return
    const requestGeneration = generation
    const root = rootKey.value
    const scopeError = workspaceError.value
    loading.value = true
    error.value = ''
    try {
      const result = await FileService.GitChanges(id)
      if (requestGeneration !== generation || id !== conversationId.value || root !== rootKey.value || scopeError !== workspaceError.value) return
      snapshot.value = result
    } catch (cause: unknown) {
      if (requestGeneration === generation && id === conversationId.value) {
        error.value = cause instanceof Error ? cause.message : String(cause)
      }
    } finally {
      if (requestGeneration === generation) loading.value = false
    }
  }

  async function select(change: GitChangeDTO): Promise<void> {
    selected.value = change
    diff.value = null
    error.value = ''
    await readPage(1, false)
  }

  async function readPage(offset: number, append: boolean): Promise<void> {
    const id = conversationId.value
    const change = selected.value
    if (!id || !change) return
    const request = ++diffRequest
    const requestGeneration = generation
    diffLoading.value = true
    error.value = ''
    try {
      const result = await FileService.ReadDiff(id, change.category, change.path, offset, 500)
      if (request !== diffRequest || requestGeneration !== generation || id !== conversationId.value || selected.value !== change) return
      if (append && diff.value && diff.value.version !== result.version) {
        error.value = '文件内容已变化，请刷新后重新查看。'
        return
      }
      diff.value = append && diff.value
        ? { ...result, content: diff.value.content + (diff.value.content && result.content && !diff.value.content.endsWith('\n') ? '\n' : '') + result.content, offset: diff.value.offset, truncated: result.truncated, nextOffset: result.nextOffset }
        : result
    } catch (cause: unknown) {
      if (request === diffRequest && requestGeneration === generation && id === conversationId.value) {
        error.value = cause instanceof Error ? cause.message : String(cause)
      }
    } finally {
      if (request === diffRequest && requestGeneration === generation) diffLoading.value = false
    }
  }

  async function loadMore(): Promise<void> {
    if (!diff.value?.truncated || diffLoading.value) return
    await readPage(diff.value.nextOffset, true)
  }

  async function refresh(): Promise<void> {
    await load()
    if (selected.value) await readPage(1, false)
  }

  return { snapshot, selected, diff, loading, diffLoading, error, load, select, loadMore, refresh }
})
