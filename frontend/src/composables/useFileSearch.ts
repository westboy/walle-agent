import { onBeforeUnmount, ref, watch, type Ref } from 'vue'
import { FileService, type FileEntryDTO } from '@/api'
import { useConversationStore } from '@/stores/conversation'

export function useFileSearch(query: Ref<string>) {
  const conversationStore = useConversationStore()
  const results = ref<FileEntryDTO[]>([])
  const loading = ref(false)
  let timer: ReturnType<typeof setTimeout> | undefined
  let requestId = 0

  watch([query, () => conversationStore.activeId], ([value]) => {
    if (timer) clearTimeout(timer)
    const keyword = String(value ?? '').trim()
    const conversationId = conversationStore.activeId
    const conversation = conversationStore.conversations.find((item) => item.id === conversationId)
    const currentRequest = ++requestId
    if (!keyword || !conversationId || conversation?.workspaceMode === 'unbound' || conversation?.workspaceError) {
      results.value = []
      loading.value = false
      return
    }

    loading.value = true
    timer = setTimeout(async () => {
      try {
        const items = await FileService.SearchFiles(conversationId, keyword)
        if (currentRequest === requestId && conversationId === conversationStore.activeId) results.value = items
      } catch {
        if (currentRequest === requestId && conversationId === conversationStore.activeId) results.value = []
      } finally {
        if (currentRequest === requestId) loading.value = false
      }
    }, 150)
  }, { immediate: true })

  onBeforeUnmount(() => {
    if (timer) clearTimeout(timer)
    requestId++
  })

  return { results, loading }
}
