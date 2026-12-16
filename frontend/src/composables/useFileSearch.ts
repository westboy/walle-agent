import { onBeforeUnmount, ref, watch, type Ref } from 'vue'
import { FileService, type FileEntryDTO } from '@/api'
import { useConversationStore } from '@/stores/conversation'
import { useFileStore } from '@/stores/file'

export function useFileSearch(query: Ref<string>) {
  const conversationStore = useConversationStore()
  const fileStore = useFileStore()
  const results = ref<FileEntryDTO[]>([])
  const loading = ref(false)
  const truncated = ref(false)
  const stopReason = ref('')
  const error = ref('')
  let timer: ReturnType<typeof setTimeout> | undefined
  let requestId = 0

  watch([query, () => fileStore.scopeKey], ([value]) => {
    if (timer) clearTimeout(timer)
    const keyword = String(value ?? '').trim()
    const conversationId = conversationStore.activeId
    const conversation = conversationStore.conversations.find((item) => item.id === conversationId)
    const rootID = fileStore.activeRootId
    const currentRequest = ++requestId
    results.value = []
    truncated.value = false
    stopReason.value = ''
    error.value = ''
    if (!keyword || !conversationId || conversation?.workspaceMode === 'unbound' || conversation?.workspaceError) {
      results.value = []
      loading.value = false
      truncated.value = false
      stopReason.value = ''
      error.value = ''
      return
    }

    loading.value = true
    timer = setTimeout(async () => {
      try {
        const result = rootID === 'primary'
          ? await FileService.SearchFiles(conversationId, keyword)
          : await FileService.SearchFilesAtRoot(conversationId, rootID, keyword)
        if (currentRequest === requestId && conversationId === conversationStore.activeId && rootID === fileStore.activeRootId) {
          results.value = result?.entries ?? []
          truncated.value = result?.truncated ?? false
          stopReason.value = result?.stopReason ?? ''
          error.value = ''
        }
      } catch {
        if (currentRequest === requestId && conversationId === conversationStore.activeId) {
          results.value = []
          truncated.value = false
          stopReason.value = ''
          error.value = '未能搜索工作区文件，请重试。'
        }
      } finally {
        if (currentRequest === requestId) loading.value = false
      }
    }, 150)
  }, { immediate: true })

  onBeforeUnmount(() => {
    if (timer) clearTimeout(timer)
    requestId++
  })

  return { results, loading, truncated, stopReason, error }
}
