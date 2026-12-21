/* useConversationSearch：命令面板的会话搜索，始终以服务端分页结果为准。 */
import { onScopeDispose, ref, watch, type Ref } from 'vue'
import { ChatService, type ConversationSummaryDTO } from '@/api'
import { useConversationStore } from '@/stores/conversation'
import { CONVERSATION_PAGE_SIZE } from '@/stores/conversationNavigation'

const conversationSearchLimit = 50
const conversationSearchDebounceMs = 150

export function useConversationSearch(query: Ref<string>) {
  const conversationStore = useConversationStore()
  const results = ref<ConversationSummaryDTO[]>([])
  const loading = ref(false)
  const truncated = ref(false)
  const error = ref('')
  let timer: ReturnType<typeof setTimeout> | undefined
  let requestId = 0

  watch(query, (value) => {
    if (timer) clearTimeout(timer)
    const keyword = String(value ?? '').trim()
    const currentRequest = ++requestId
    results.value = keyword ? [] : conversationStore.visibleConversations.slice(0, CONVERSATION_PAGE_SIZE)
    loading.value = false
    truncated.value = false
    error.value = ''
    if (!keyword) return

    loading.value = true
    timer = setTimeout(async () => {
      try {
        const page = await ChatService.ListConversationPage({ scope: 'search', query: keyword, limit: conversationSearchLimit })
        if (currentRequest !== requestId) return
        results.value = page.items
        truncated.value = page.hasMore
        error.value = ''
      } catch {
        if (currentRequest !== requestId) return
        results.value = []
        truncated.value = false
        error.value = '未能搜索对话，请重试。'
      } finally {
        if (currentRequest === requestId) loading.value = false
      }
    }, conversationSearchDebounceMs)
  }, { immediate: true })

  onScopeDispose(() => {
    if (timer) clearTimeout(timer)
    requestId++
  })

  return { results, loading, truncated, error }
}
