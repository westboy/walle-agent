import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { effectScope, ref } from 'vue'
import { ChatService, type ConversationPageDTO } from '@/api'
import { useConversationSearch } from './useConversationSearch'

vi.mock('@/api', () => ({
  ChatService: { ListConversationPage: vi.fn() },
}))

vi.mock('@/stores/conversation', () => ({
  useConversationStore: () => ({
    visibleConversations: [{ id: 'loaded', title: '已加载对话' }],
  }),
}))

function deferred<T>() {
  let resolve!: (value: T) => void
  const promise = new Promise<T>((done) => { resolve = done })
  return { promise, resolve }
}

describe('useConversationSearch', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    vi.clearAllMocks()
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  it('空查询只展示已加载可见对话，不请求服务端', () => {
    const scope = effectScope()
    const search = scope.run(() => useConversationSearch(ref('')))!
    expect(search.results.value.map((item) => item.id)).toEqual(['loaded'])
    expect(ChatService.ListConversationPage).not.toHaveBeenCalled()
    scope.stop()
  })

  it('防抖后按服务端结果更新，并标记上限', async () => {
    const scope = effectScope()
    const query = ref('历史')
    const search = scope.run(() => useConversationSearch(query))!
    vi.mocked(ChatService.ListConversationPage).mockResolvedValue({
      items: [{ id: 'remote', title: '远程历史' }], nextCursor: 'next', hasMore: true,
    } as ConversationPageDTO)

    await vi.advanceTimersByTimeAsync(149)
    expect(ChatService.ListConversationPage).not.toHaveBeenCalled()
    await vi.advanceTimersByTimeAsync(1)
    expect(ChatService.ListConversationPage).toHaveBeenCalledWith({ scope: 'search', query: '历史', limit: 50 })
    expect(search.results.value.map((item) => item.id)).toEqual(['remote'])
    expect(search.truncated.value).toBe(true)
    scope.stop()
  })

  it('旧查询迟到响应不能覆盖新查询', async () => {
    const scope = effectScope()
    const query = ref('旧')
    const search = scope.run(() => useConversationSearch(query))!
    const oldRequest = deferred<ConversationPageDTO>()
    const newRequest = deferred<ConversationPageDTO>()
    vi.mocked(ChatService.ListConversationPage)
      .mockReturnValueOnce(oldRequest.promise as ReturnType<typeof ChatService.ListConversationPage>)
      .mockReturnValueOnce(newRequest.promise as ReturnType<typeof ChatService.ListConversationPage>)

    await vi.advanceTimersByTimeAsync(150)
    query.value = '新'
    await vi.advanceTimersByTimeAsync(150)
    newRequest.resolve({ items: [{ id: 'new', title: '新结果' }], nextCursor: '', hasMore: false } as ConversationPageDTO)
    await Promise.resolve()
    oldRequest.resolve({ items: [{ id: 'old', title: '旧结果' }], nextCursor: '', hasMore: false } as ConversationPageDTO)
    await Promise.resolve()

    expect(search.results.value.map((item) => item.id)).toEqual(['new'])
    scope.stop()
  })
})
