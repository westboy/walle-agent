import { defineStore } from 'pinia'
import { computed, ref, watch } from 'vue'
import { FileService, RunResultService, type GitChangeDTO, type GitChangesDTO, type GitDiffDTO } from '@/api'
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
  const loading = ref(false)
  const error = ref('')
  let generation = 0

  function reset() {
    generation += 1
    snapshot.value = null
    error.value = ''
    loading.value = false
  }

  // 只清理上一个根的状态。是否查询 Git 由当前可见的实时视图决定。
  watch([conversationId, rootKey, workspaceError], reset, { flush: 'sync' })

  async function load(): Promise<void> {
    const id = conversationId.value
    if (!id || workspaceError.value) return
    const requestGeneration = ++generation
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

  return { snapshot, loading, error, load, reset }
})

// 每个展开的文件拥有独立分页状态。收起文件或切换会话、目录、标签时由组件销毁。
export function useDiffPage(id: string, change: GitChangeDTO, runId = '') {
  const diff = ref<GitDiffDTO | null>(null)
  const loading = ref(false)
  const error = ref('')
  let generation = 0
  function reset() {
    generation++
    diff.value = null
    loading.value = false
    error.value = ''
  }
  async function readPage(append = false): Promise<void> {
    if (!id || loading.value || (append && !diff.value?.truncated)) return
    const offset = append ? diff.value!.nextOffset : 1
    const request = ++generation
    loading.value = true
    error.value = ''
    try {
      const result = change.category === 'snapshot'
        ? await RunResultService.ReadRunDiff(id, runId, change.path, offset, 500)
        : await FileService.ReadDiff(id, change.category, change.path, offset, 500)
      if (request !== generation) return
      if (append && diff.value && diff.value.version !== result.version) {
        error.value = '文件内容已变化，请刷新后重新查看。'
        return
      }
      diff.value = append && diff.value
        ? { ...result, content: diff.value.content + '\n' + result.content, offset: diff.value.offset }
        : result
    } catch (cause: unknown) {
      if (request === generation) {
        error.value = cause instanceof Error ? cause.message : String(cause)
      }
    } finally {
      if (request === generation) loading.value = false
    }
  }

  return { diff, loading, error, readPage, reset }
}
