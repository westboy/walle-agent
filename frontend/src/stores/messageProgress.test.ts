import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, disposePinia, setActivePinia, type Pinia } from 'pinia'
import { ChatService, type MessageProgressDTO, type StreamEvent } from '@/api'
import { useMessageProgressStore, type ProgressSource } from './messageProgress'

vi.mock('@/api', () => ({ ChatService: { GetMessageProgress: vi.fn() } }))

function source(index: number): ProgressSource {
  return { conversationId: index === 0 ? 'other' : 'c', runId: `r-${index}`, messageId: `m-${index}` }
}

function snapshot(value: ProgressSource): MessageProgressDTO {
  return { ...value, version: 1, revision: 1, finalized: true, parts: [] }
}

function streamEvent(value: ProgressSource, type: string, seq: number, payload: Record<string, unknown>): StreamEvent {
  return { ...value, type, seq, payload, timestamp: seq }
}

describe('消息进度缓存生命周期', () => {
  let pinia: Pinia
  let frame: FrameRequestCallback | undefined

  beforeEach(() => {
    pinia = createPinia()
    setActivePinia(pinia)
    vi.useFakeTimers()
    vi.stubGlobal('window', { setTimeout, clearTimeout })
    vi.stubGlobal('requestAnimationFrame', (callback: FrameRequestCallback) => {
      frame = callback
      return 1
    })
    vi.stubGlobal('cancelAnimationFrame', vi.fn())
    vi.mocked(ChatService.GetMessageProgress).mockResolvedValue(null)
  })

  afterEach(() => {
    frame = undefined
    vi.clearAllTimers()
    vi.useRealTimers()
    vi.unstubAllGlobals()
    disposePinia(pinia)
  })

  it('超过条目预算时淘汰最久未使用的终态进度', () => {
    const store = useMessageProgressStore()
    for (let index = 0; index < 21; index++) store.ingest(source(index), snapshot(source(index)))
    expect(store.view(source(0))).toBeUndefined()
    expect(store.view(source(20))).toBeDefined()
  })

  it('可见消息 pin 期间不被淘汰，取消 pin 后参与清理', () => {
    const store = useMessageProgressStore()
    store.setPinned('m-0', true)
    for (let index = 0; index < 21; index++) store.ingest(source(index), snapshot(source(index)))
    expect(store.view(source(0))).toBeDefined()
    store.setPinned('m-0', false)
    store.ingest(source(21), snapshot(source(21)))
    expect(store.view(source(0))).toBeUndefined()
  })

  it('终态进度延迟清理，切换会话立即失效', () => {
    const store = useMessageProgressStore()
    store.ingest(source(1), snapshot(source(1)))
    expect(store.view(source(1))).toBeDefined()
    vi.advanceTimersByTime(30_000)
    expect(store.view(source(1))).toBeUndefined()
    store.ingest(source(2), snapshot(source(2)))
    store.forgetConversation('c')
    expect(store.view(source(2))).toBeUndefined()
  })

  it('终态清理后迟到进度事件不会复活条目', () => {
    const store = useMessageProgressStore()
    const current = source(1)
    store.ingest(current, snapshot(current))
    vi.advanceTimersByTime(30_000)

    store.changed(streamEvent(current, 'conversation_progress_changed', 2, { revision: 2 }))
    store.delta(streamEvent(current, 'delta', 3, { segmentId: 'late', text: '迟到正文', offset: 0 }))
    frame?.(0)

    expect(store.view(current)).toBeUndefined()
  })

  it('单片段流式更新只读取该片段，不全量扫描历史 parts', () => {
    const store = useMessageProgressStore()
    const current = source(1)
    const parts = Array.from({ length: 200 }, (_, index) => ({
      id: `part-${index}`, kind: 'text', text: `text-${index}`, thinking: '', ordinal: index,
      revision: 1, committedLength: 0, sealed: false, breakBefore: false, calls: [],
    }))
    let unrelatedReads = 0
    const originalId = parts[0].id
    Object.defineProperty(parts[0], 'id', {
      configurable: true,
      get: () => {
        unrelatedReads++
        return originalId
      },
    })
    store.ingest(current, { ...snapshot(current), finalized: false, parts })
    unrelatedReads = 0

    store.delta(streamEvent(current, 'delta', 2, { segmentId: 'part-199', text: 'tail', offset: 0 }))
    frame?.(0)

    expect(unrelatedReads).toBe(0)
    expect(store.view(current)?.parts.at(-1)?.text).toBe('text-199tail')
  })

  it('首段持久化前连续增量会累计展示，不覆盖上一帧内容', () => {
    const store = useMessageProgressStore()
    const current = source(1)
    store.delta(streamEvent(current, 'delta', 1, { segmentId: 'new-segment', text: 'A', offset: 0 }))
    frame?.(0)
    expect(store.view(current)?.parts[0].text).toBe('A')

    store.delta(streamEvent(current, 'delta', 2, { segmentId: 'new-segment', text: 'B', offset: 1 }))
    frame?.(0)
    expect(store.view(current)?.parts[0].text).toBe('AB')
  })

  it('快照修订落后时保留已展示尾帧，后续增量继续累计', () => {
    const store = useMessageProgressStore()
    const current = source(1)
    store.delta(streamEvent(current, 'delta', 1, { segmentId: 'new-segment', text: 'A', offset: 0 }))
    frame?.(0)
    store.delta(streamEvent(current, 'delta', 2, { segmentId: 'new-segment', text: 'B', offset: 1 }))
    frame?.(0)

    store.ingest(current, {
      ...snapshot(current), finalized: false,
      parts: [{ id: 'new-segment', kind: 'text', text: 'A', thinking: '', ordinal: 1, revision: 1,
        committedLength: 1, sealed: false, breakBefore: false, calls: [] }],
    })
    expect(store.view(current)?.parts[0].text).toBe('AB')

    store.delta(streamEvent(current, 'delta', 3, { segmentId: 'new-segment', text: 'C', offset: 2 }))
    frame?.(0)
    expect(store.view(current)?.parts[0].text).toBe('ABC')
  })

  it('终态快照短于已展示内容时仍保留可见尾帧', () => {
    const store = useMessageProgressStore()
    const current = source(1)
    store.delta(streamEvent(current, 'delta', 1, { segmentId: 'new-segment', text: 'A', offset: 0 }))
    frame?.(0)
    store.delta(streamEvent(current, 'delta', 2, { segmentId: 'new-segment', text: 'B', offset: 1 }))
    frame?.(0)

    store.ingest(current, {
      ...snapshot(current),
      parts: [{ id: 'new-segment', kind: 'text', text: 'A', thinking: '', ordinal: 1, revision: 1,
        committedLength: 1, sealed: true, breakBefore: false, calls: [] }],
    })

    expect(store.view(current)?.parts[0].text).toBe('AB')
  })

  it('首屏增量后仍会回查缺失的历史进度，已加载终态则不重复请求', async () => {
    const store = useMessageProgressStore()
    const current = source(1)
    store.delta(streamEvent(current, 'delta', 1, { segmentId: 'new-segment', text: 'A', offset: 0 }))
    frame?.(0)
    vi.mocked(ChatService.GetMessageProgress).mockResolvedValue({
      ...snapshot(current), finalized: false,
      parts: [{ id: 'new-segment', kind: 'text', text: 'A', thinking: '', ordinal: 1, revision: 1,
        committedLength: 1, sealed: false, breakBefore: false, calls: [] }],
    })

    await store.ensure(current)
    expect(ChatService.GetMessageProgress).toHaveBeenCalledOnce()
    expect(store.view(current)?.parts[0].text).toBe('A')

    vi.mocked(ChatService.GetMessageProgress).mockClear()
    store.ingest(current, snapshot(current))
    await store.ensure(current)
    expect(ChatService.GetMessageProgress).not.toHaveBeenCalled()
  })

  it('不可见历史按需回查进度，会话释放后迟到回包不恢复缓存', async () => {
    const store = useMessageProgressStore()
    const current = source(1)
    let resolve!: (value: MessageProgressDTO) => void
    vi.mocked(ChatService.GetMessageProgress).mockReturnValue(new Promise<MessageProgressDTO>((done) => {
      resolve = done
    }) as unknown as ReturnType<typeof ChatService.GetMessageProgress>)

    const pending = store.ensure(current)
    store.forgetConversation('c')
    resolve(snapshot(current))
    await pending

    expect(store.view(current)).toBeUndefined()
  })
})
