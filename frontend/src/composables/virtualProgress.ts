export interface VirtualProgressItem {
  id: string
  estimatedHeight: number
}

export interface VirtualProgressEntry<T extends VirtualProgressItem> {
  item: T
  index: number
  offset: number
  height: number
}

export interface VirtualProgressWindow<T extends VirtualProgressItem> {
  entries: VirtualProgressEntry<T>[]
  totalHeight: number
  visibleStart: number
  visibleEnd: number
  offsets: number[]
}

export interface IndexedVirtualProgressWindow<T extends VirtualProgressItem> {
  entries: VirtualProgressEntry<T>[]
  totalHeight: number
  visibleStart: number
  visibleEnd: number
}

export function progressItemHeight<T extends VirtualProgressItem>(item: T, heights: ReadonlyMap<string, number>): number {
  return Math.max(1, heights.get(item.id) ?? item.estimatedHeight)
}

/**
 * 滚动期间复用的动态高度索引。Fenwick 树支持单块高度更新和前缀偏移查询，
 * 避免每次 scroll 都重新遍历全部进度块。
 */
export class VirtualProgressIndex<T extends VirtualProgressItem> {
  private items: readonly T[]
  private readonly measuredHeights: Map<string, number>
  private readonly indexes = new Map<string, number>()
  private tree: number[] = []
  private count = 0

  constructor(items: readonly T[], heights: ReadonlyMap<string, number>) {
    this.items = []
    this.measuredHeights = new Map(heights)
    this.setItems(items)
  }

  get totalHeight(): number {
    return this.prefix(this.count)
  }

  setItems(items: readonly T[]): void {
    if (items === this.items) return
    const previous = this.items
    const previousCount = this.count
    let prefix = 0
    while (prefix < previousCount && prefix < items.length && previous[prefix] === items[prefix]) prefix++

    // 流式更新通常只追加或替换尾块：保留已有树节点，不为全部历史块重新读取估值。
    if (prefix === previousCount && items.length >= previousCount) {
      this.items = items
      this.count = items.length
      for (let index = prefix; index < this.count; index++) this.indexes.set(items[index].id, index)
      if (items.length === previousCount) return
      const nextTree = new Array<number>(this.count + 1).fill(0)
      for (let index = 1; index <= previousCount; index++) nextTree[index] = this.tree[index]
      for (let index = prefix; index < this.count; index++) {
        const height = progressItemHeight(items[index], this.measuredHeights)
        let cursor = index + 1
        while (cursor <= this.count) {
          nextTree[cursor] += height
          cursor += cursor & -cursor
        }
      }
      this.tree = nextTree
      return
    }

    if (items.length === previousCount && prefix >= previousCount - 1) {
      const lastIndex = previousCount - 1
      const previousHeight = progressItemHeight(previous[lastIndex], this.measuredHeights)
      const previousId = previous[lastIndex].id
      const nextId = items[lastIndex].id
      this.items = items
      if (previousId !== nextId) {
        this.indexes.delete(previousId)
        this.measuredHeights.delete(previousId)
        this.indexes.set(nextId, lastIndex)
      }
      const nextHeight = progressItemHeight(items[lastIndex], this.measuredHeights)
      this.updateTreeAt(lastIndex, nextHeight - previousHeight)
      return
    }

    this.items = items
    this.count = items.length
    this.indexes.clear()
    const ids = new Set<string>()
    for (let index = 0; index < this.count; index++) {
      const id = items[index].id
      ids.add(id)
      this.indexes.set(id, index)
    }
    for (const id of this.measuredHeights.keys()) {
      if (!ids.has(id)) this.measuredHeights.delete(id)
    }
    this.tree = new Array<number>(this.count + 1).fill(0)
    for (let index = 0; index < this.count; index++) {
      this.tree[index + 1] = progressItemHeight(items[index], this.measuredHeights)
    }
    // 线性建树，避免每次布局更新都执行 O(n log n) 的逐点累加。
    for (let index = 1; index <= this.count; index++) {
      const parent = index + (index & -index)
      if (parent <= this.count) this.tree[parent] += this.tree[index]
    }
  }

  indexOf(id: string): number | undefined {
    return this.indexes.get(id)
  }

  setHeight(id: string, height: number): void {
    const index = this.indexes.get(id)
    if (index === undefined) return
    const next = Math.max(1, Math.round(height))
    const previous = progressItemHeight(this.items[index], this.measuredHeights)
    if (next === previous) return
    this.measuredHeights.set(id, next)
    this.updateTreeAt(index, next - previous)
  }

  private updateTreeAt(index: number, delta: number): void {
    if (!delta) return
    let cursor = index + 1
    while (cursor <= this.count) {
      this.tree[cursor] += delta
      cursor += cursor & -cursor
    }
  }

  offsetAt(index: number): number {
    return this.prefix(Math.max(0, Math.min(this.count, index)))
  }

  window(
    scrollOffset: number,
    viewportHeight: number,
    overscan = 6,
    maxRendered = 120,
  ): IndexedVirtualProgressWindow<T> {
    if (!this.count) return { entries: [], totalHeight: 0, visibleStart: 0, visibleEnd: 0 }
    const target = Math.max(0, scrollOffset)
    const visibleStart = this.findIndexAtOffset(target)
    const viewportBottom = target + Math.max(1, viewportHeight)
    let visibleEnd = visibleStart + 1
    while (visibleEnd < this.count && this.offsetAt(visibleEnd) < viewportBottom) visibleEnd++

    let start = Math.max(0, visibleStart - overscan)
    let end = Math.min(this.count, visibleEnd + overscan)
    if (end - start > maxRendered) {
      start = Math.max(0, Math.min(start, visibleStart))
      end = Math.min(this.count, start + maxRendered)
    }
    const entries: VirtualProgressEntry<T>[] = []
    for (let index = start; index < end; index++) {
      const offset = this.offsetAt(index)
      entries.push({
        item: this.items[index],
        index,
        offset,
        height: this.offsetAt(index + 1) - offset,
      })
    }
    return { entries, totalHeight: this.totalHeight, visibleStart, visibleEnd }
  }

  private prefix(count: number): number {
    let sum = 0
    let cursor = count
    while (cursor > 0) {
      sum += this.tree[cursor]
      cursor -= cursor & -cursor
    }
    return sum
  }

  private findIndexAtOffset(target: number): number {
    let index = 0
    let sum = 0
    let step = 1
    while (step * 2 <= this.count) step *= 2
    for (; step > 0; step >>= 1) {
      const next = index + step
      if (next <= this.count && sum + this.tree[next] <= target) {
        index = next
        sum += this.tree[next]
      }
    }
    return Math.min(index, this.count - 1)
  }
}

/** 动态高度虚拟窗口的纯计算部分；组件只负责测量、滚动和渲染。 */
export function computeVirtualProgressWindow<T extends VirtualProgressItem>(
  items: readonly T[],
  heights: ReadonlyMap<string, number>,
  scrollOffset: number,
  viewportHeight: number,
  overscan = 6,
  maxRendered = 120,
): VirtualProgressWindow<T> {
  const offsets = new Array<number>(items.length + 1)
  offsets[0] = 0
  for (let index = 0; index < items.length; index++) {
    offsets[index + 1] = offsets[index] + progressItemHeight(items[index], heights)
  }
  const totalHeight = offsets.at(-1) ?? 0
  if (!items.length) return { entries: [], totalHeight, visibleStart: 0, visibleEnd: 0, offsets }

  const target = Math.max(0, scrollOffset)
  let low = 0
  let high = items.length - 1
  while (low < high) {
    const middle = Math.ceil((low + high) / 2)
    if (offsets[middle] <= target) low = middle
    else high = middle - 1
  }
  const visibleStart = low
  const viewportBottom = target + Math.max(1, viewportHeight)
  let visibleEnd = visibleStart + 1
  while (visibleEnd < items.length && offsets[visibleEnd] < viewportBottom) visibleEnd++

  let start = Math.max(0, visibleStart - overscan)
  let end = Math.min(items.length, visibleEnd + overscan)
  if (end - start > maxRendered) {
    start = Math.max(0, Math.min(start, visibleStart))
    end = Math.min(items.length, start + maxRendered)
  }
  const entries: VirtualProgressEntry<T>[] = []
  for (let index = start; index < end; index++) {
    entries.push({ item: items[index], index, offset: offsets[index], height: offsets[index + 1] - offsets[index] })
  }
  return { entries, totalHeight, visibleStart, visibleEnd, offsets }
}
