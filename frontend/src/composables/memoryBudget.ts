import type { ProgressPartDTO, StreamEvent } from '@/api'

export interface MemoryBudget {
  maxEntries: number
  maxBytes: number
}

/** 首轮内存预算集中在同一处，后续真机基线校准只调整数值，不改调用语义。 */
export const MEMORY_BUDGETS = {
  conversationDetails: { maxEntries: 20, maxBytes: 4 * 1024 * 1024 },
  messageProgress: { maxEntries: 20, maxBytes: 12 * 1024 * 1024 },
  runOutputs: { maxEntries: 20, maxBytes: 8 * 1024 * 1024 },
  markdown: { maxEntries: 200, maxBytes: 8 * 1024 * 1024 },
  notifications: { maxEntries: 100, maxBytes: 1024 * 1024 },
  earlyEvents: { maxEntries: 256, maxBytes: 1024 * 1024 },
  runMetrics: { maxEntries: 100, maxBytes: 2 * 1024 * 1024 },
} as const satisfies Record<string, MemoryBudget>

export type EvictionReason = 'capacity' | 'delete' | 'clear'

export interface BoundedLRUOptions<T> {
  budget: MemoryBudget
  estimateBytes?: (value: T) => number
  onEvict?: (key: string, value: T, reason: EvictionReason) => void
}

interface LRUEntry<T> {
  value: T
  bytes: number
  pinned: boolean
}

/**
 * 轻量有界 LRU：只保存条目与增量字节估算，不对完整业务对象执行 JSON.stringify。
 * pinned 条目用于当前可见消息和活跃 Run，预算超限时也不能误淘汰。
 */
export class BoundedLRU<T> {
  private readonly entries = new Map<string, LRUEntry<T>>()
  private readonly options: BoundedLRUOptions<T>
  private totalBytes = 0
  private evictionCount = 0

  constructor(options: BoundedLRUOptions<T>) {
    this.options = options
  }

  get size(): number {
    return this.entries.size
  }

  get bytes(): number {
    return this.totalBytes
  }

  get evictions(): number {
    return this.evictionCount
  }

  get budget(): MemoryBudget {
    return this.options.budget
  }

  has(key: string): boolean {
    return this.entries.has(key)
  }

  peek(key: string): T | undefined {
    return this.entries.get(key)?.value
  }

  get(key: string, touch = true): T | undefined {
    const entry = this.entries.get(key)
    if (!entry) return undefined
    if (touch) this.touch(key)
    return entry.value
  }

  set(key: string, value: T, bytes?: number, pinned?: boolean): void {
    const previous = this.entries.get(key)
    const nextBytes = Math.max(0, Math.round(bytes ?? this.options.estimateBytes?.(value) ?? previous?.bytes ?? 0))
    const nextPinned = pinned ?? previous?.pinned ?? false
    if (previous) {
      this.totalBytes -= previous.bytes
      this.entries.delete(key)
    }
    this.entries.set(key, { value, bytes: nextBytes, pinned: nextPinned })
    this.totalBytes += nextBytes
    this.evictIfNeeded()
  }

  touch(key: string): void {
    const entry = this.entries.get(key)
    if (!entry) return
    this.entries.delete(key)
    this.entries.set(key, entry)
  }

  pin(key: string, pinned = true): boolean {
    const entry = this.entries.get(key)
    if (!entry) return false
    entry.pinned = pinned
    if (!pinned) this.evictIfNeeded()
    return true
  }

  isPinned(key: string): boolean {
    return this.entries.get(key)?.pinned ?? false
  }

  delete(key: string): boolean {
    const entry = this.entries.get(key)
    if (!entry) return false
    this.entries.delete(key)
    this.totalBytes -= entry.bytes
    this.evictionCount++
    this.options.onEvict?.(key, entry.value, 'delete')
    return true
  }

  clear(): void {
    const previous = [...this.entries]
    this.entries.clear()
    this.totalBytes = 0
    this.evictionCount += previous.length
    for (const [key, entry] of previous) this.options.onEvict?.(key, entry.value, 'clear')
  }

  keys(): string[] {
    return [...this.entries.keys()]
  }

  values(): T[] {
    return [...this.entries.values()].map(entry => entry.value)
  }

  entriesInLRUOrder(): Array<[string, T]> {
    return [...this.entries].map(([key, entry]) => [key, entry.value])
  }

  private evictIfNeeded(): void {
    while (this.entries.size > this.options.budget.maxEntries || this.totalBytes > this.options.budget.maxBytes) {
      let oldestKey: string | undefined
      for (const [key, entry] of this.entries) {
        if (!entry.pinned) {
          oldestKey = key
          break
        }
      }
      if (oldestKey === undefined) return
      this.delete(oldestKey)
    }
  }
}

export function estimateTextBytes(...values: Array<string | null | undefined>): number {
  let bytes = 0
  for (const value of values) bytes += (value?.length ?? 0) * 2
  return bytes
}

/** 进度条目的主要内存来自正文、思考和调用摘要；用固定开销避免递归完整 DTO。 */
export function estimateProgressPartsBytes(parts: ProgressPartDTO[]): number {
  let bytes = 16
  for (const part of parts) {
    bytes += 96 + estimateTextBytes(part.id, part.kind, part.text, part.thinking)
    bytes += part.calls.length * 160
    for (const call of part.calls) {
      bytes += estimateTextBytes(call.id, call.tool, call.label, call.status, call.reason)
    }
  }
  return bytes
}

/** 只统计有限深度的标量开销，用于通知和 earlyEvents 的字节预算。 */
export function estimateValueBytes(value: unknown, depth = 0, seen = new WeakSet<object>()): number {
  if (value === null || value === undefined) return 0
  if (typeof value === 'string') return value.length * 2 + 16
  if (typeof value === 'number') return 8
  if (typeof value === 'boolean') return 4
  if (typeof value !== 'object') return 8
  if (depth >= 4 || seen.has(value)) return 16
  seen.add(value)
  if (Array.isArray(value)) {
    let bytes = 32
    for (const item of value.slice(0, 256)) bytes += estimateValueBytes(item, depth + 1, seen)
    return bytes
  }
  let bytes = 32
  for (const [key, item] of Object.entries(value as Record<string, unknown>).slice(0, 64)) {
    bytes += estimateTextBytes(key) + estimateValueBytes(item, depth + 1, seen)
  }
  return bytes
}

export function estimateStreamEventBytes(event: StreamEvent): number {
  return 64 + estimateTextBytes(event.type, event.conversationId, event.runId, event.messageId) +
    estimateValueBytes(event.payload)
}
