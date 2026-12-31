import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { useChatQueueStore } from './chatQueue'

const api = vi.hoisted(() => ({
  GetChatQueue: vi.fn(),
  SubmitChatInput: vi.fn(),
  MoveChatQueueItem: vi.fn(),
  SetChatQueuePaused: vi.fn(),
}))

vi.mock('@/api', () => ({
  ChatService: {
    GetChatQueue: api.GetChatQueue,
    SubmitChatInput: api.SubmitChatInput,
    MoveChatQueueItem: api.MoveChatQueueItem,
    SetChatQueuePaused: api.SetChatQueuePaused,
  },
}))

describe('chatQueue store', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    vi.clearAllMocks()
  })

  it('丢弃迟到低修订快照，不让旧响应覆盖新状态', async () => {
    let resolveFirst!: (value: any) => void
    const first = new Promise((resolve) => { resolveFirst = resolve })
    api.GetChatQueue.mockImplementationOnce(() => first)
      .mockResolvedValueOnce({ conversationId: 'c1', revision: 5, paused: false, items: [{ id: 'new' }] })

    const store = useChatQueueStore()
    const slow = store.refresh('c1')
    const fast = store.refresh('c1')
    await fast
    resolveFirst({ conversationId: 'c1', revision: 3, paused: false, items: [{ id: 'old' }] })
    await slow

    expect(store.snapshotFor('c1')?.revision).toBe(5)
    expect(store.snapshotFor('c1')?.items[0]?.id).toBe('new')
  })

  it('后台刷新失败静默，不写反馈或全局错误', async () => {
    api.GetChatQueue.mockRejectedValue(new Error('SQLITE_BUSY'))
    const store = useChatQueueStore()
    await store.refresh('c1')
    expect(store.feedback.c1).toBeUndefined()
  })

  it('队列 CRUD 冲突显示服务端清洗后的中文说明并更新快照', async () => {
    const snap = { conversationId: 'c1', revision: 8, paused: true, items: [] }
    api.SetChatQueuePaused.mockResolvedValue({ ok: false, errorCode: 'queue_revision_conflict', message: '队列已更新，请刷新后重试。', snapshot: snap })
    const store = useChatQueueStore()
    const ok = await store.setPaused('c1', false)
    expect(ok).toBe(false)
    expect(store.feedback.c1).toBe('队列已更新，请刷新后重试。')
    expect(store.snapshotFor('c1')?.revision).toBe(8)
  })

  it('提交异常经中文清洗，不透传 SQL 或英文堆栈', async () => {
    api.SubmitChatInput.mockRejectedValue(new Error('sql: database is locked'))
    const store = useChatQueueStore()
    const res = await store.submit({ conversationId: 'c1', requestId: 'r1', content: 'hello', delivery: 'auto' } as any)
    expect(res).toBeNull()
    expect(store.feedback.c1).toBe('消息发送未能完成，请稍后重试。')
  })
})
