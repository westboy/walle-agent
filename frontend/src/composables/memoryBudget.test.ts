import { describe, expect, it } from 'vitest'
import { BoundedLRU, estimateStreamEventBytes } from './memoryBudget'
import type { StreamEvent } from '@/api'

describe('有界 LRU 内存预算', () => {
  it('按条目淘汰最久未使用项，touch 后保留最近项', () => {
    const cache = new BoundedLRU<string>({ budget: { maxEntries: 2, maxBytes: 1_000 } })
    cache.set('a', 'a')
    cache.set('b', 'b')
    expect(cache.get('a')).toBe('a')
    cache.set('c', 'c')
    expect(cache.keys()).toEqual(['a', 'c'])
    expect(cache.evictions).toBe(1)
  })

  it('按增量字节淘汰，不依赖完整对象序列化', () => {
    const cache = new BoundedLRU<string>({ budget: { maxEntries: 10, maxBytes: 10 } })
    cache.set('a', 'a', 6)
    cache.set('b', 'b', 6)
    expect(cache.keys()).toEqual(['b'])
    expect(cache.bytes).toBe(6)
  })

  it('pin 的可见或活跃条目不被误淘汰，取消 pin 后立即参与淘汰', () => {
    const cache = new BoundedLRU<string>({ budget: { maxEntries: 2, maxBytes: 100 } })
    cache.set('visible', 'visible', 10, true)
    cache.set('history-a', 'a')
    cache.set('history-b', 'b')
    expect(cache.keys()).toEqual(['visible', 'history-b'])
    cache.pin('visible', false)
    cache.set('history-c', 'c')
    expect(cache.has('visible')).toBe(false)
  })

  it('事件字节估算包含正文与 payload，但不会输出内容', () => {
    const event: StreamEvent = {
      type: 'delta', conversationId: 'c', runId: 'r', messageId: 'm', seq: 1, timestamp: 1,
      payload: { segmentId: 's', text: '正文' },
    }
    expect(estimateStreamEventBytes(event)).toBeGreaterThan(16)
  })
})
