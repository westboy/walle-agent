import { describe, expect, it } from 'vitest'
import { computeVirtualProgressWindow, VirtualProgressIndex, type VirtualProgressItem } from './virtualProgress'

function items(count: number): VirtualProgressItem[] {
  return Array.from({ length: count }, (_, index) => ({ id: `block-${index}`, estimatedHeight: 40 }))
}

describe('长消息执行进度虚拟窗口', () => {
  it('只返回视口与 overscan 范围内的块', () => {
    const result = computeVirtualProgressWindow(items(2_132), new Map(), 4_000, 600, 6, 120)
    expect(result.entries.length).toBeLessThanOrEqual(120)
    expect(result.entries[0].index).toBe(94)
    expect(result.entries.at(-1)?.index).toBe(120)
    expect(result.totalHeight).toBe(2_132 * 40)
  })

  it('动态高度参与偏移计算并保持总量一致', () => {
    const heights = new Map([['block-0', 200], ['block-1', 80]])
    const result = computeVirtualProgressWindow(items(3), heights, 0, 600, 0, 120)
    expect(result.offsets).toEqual([0, 200, 280, 320])
    expect(result.totalHeight).toBe(320)
  })

  it('滚动查询复用前缀和，不随查询次数重建全部偏移', () => {
    let lengthReads = 0
    const source = new Proxy(items(10_000), {
      get(target, property, receiver) {
        if (property === 'length') lengthReads++
        return Reflect.get(target, property, receiver)
      },
    })
    const index = new VirtualProgressIndex(source, new Map())
    lengthReads = 0

    for (let step = 0; step < 50; step++) {
      const window = index.window(step * 1_000, 600, 6, 120)
      expect(window.entries.length).toBeLessThanOrEqual(120)
    }

    expect(lengthReads).toBe(0)
    expect(index.totalHeight).toBe(400_000)
    index.setHeight('block-5000', 100)
    expect(index.totalHeight).toBe(400_060)
    expect(index.offsetAt(5000)).toBe(200_000)
  })

  it('追加或替换尾部块时复用已有高度，不重算全部估值', () => {
    let heightReads = 0
    const source = Array.from({ length: 10_000 }, (_, index) => ({
      id: `block-${index}`,
      get estimatedHeight(): number { heightReads++; return 40 },
    }))
    const index = new VirtualProgressIndex(source, new Map())
    heightReads = 0

    const appended = [...source, { id: 'tail', estimatedHeight: 40 }]
    index.setItems(appended)
    expect(heightReads).toBeLessThanOrEqual(1)
    expect(index.totalHeight).toBe(400_040)

    heightReads = 0
    const replaced = [...appended.slice(0, -1), { id: 'tail', estimatedHeight: 80 }]
    index.setItems(replaced)
    expect(heightReads).toBeLessThanOrEqual(1)
    expect(index.totalHeight).toBe(400_080)
    expect(index.window(400_000, 600, 0, 10).entries.at(-1)?.height).toBe(80)
  })

  it('索引窗口与纯函数在动态高度下给出一致结果', () => {
    const source = items(500)
    const heights = new Map<string, number>()
    for (let index = 0; index < source.length; index += 7) heights.set(source[index].id, 40 + index % 120)
    const index = new VirtualProgressIndex(source, heights)

    for (const scroll of [0, 1_000, 9_999, 25_000, 100_000]) {
      const indexed = index.window(scroll, 600, 6, 120)
      const pure = computeVirtualProgressWindow(source, heights, scroll, 600, 6, 120)
      expect(indexed.totalHeight).toBe(pure.totalHeight)
      expect(indexed.visibleStart).toBe(pure.visibleStart)
      expect(indexed.visibleEnd).toBe(pure.visibleEnd)
      expect(indexed.entries.map(entry => entry.index)).toEqual(pure.entries.map(entry => entry.index))
      expect(indexed.entries.map(entry => entry.offset)).toEqual(pure.entries.map(entry => entry.offset))
    }
  })

  it('滚动到尾部时仍限制最大挂载数量', () => {
    const result = computeVirtualProgressWindow(items(2_132), new Map(), 2_132 * 40, 600, 6, 120)
    expect(result.entries.length).toBeLessThanOrEqual(120)
    expect(result.entries.at(-1)?.item.id).toBe('block-2131')
  })
})

describe('VirtualProgressIndex 增量更新', () => {
  it('顺序追加、尾部替换与中段变更始终和纯函数一致', () => {
    let source = items(20)
    const heights = new Map<string, number>()
    const index = new VirtualProgressIndex(source, heights)
    const assertMatches = () => {
      for (const scroll of [0, 1_000, 9_999, 100_000]) {
        const indexed = index.window(scroll, 600, 6, 120)
        const pure = computeVirtualProgressWindow(source, heights, scroll, 600, 6, 120)
        expect(indexed.totalHeight).toBe(pure.totalHeight)
        expect(indexed.visibleStart).toBe(pure.visibleStart)
        expect(indexed.visibleEnd).toBe(pure.visibleEnd)
        expect(indexed.entries.map(entry => [entry.index, entry.offset, entry.height]))
          .toEqual(pure.entries.map(entry => [entry.index, entry.offset, entry.height]))
      }
    }

    source = [...source, { id: 'append', estimatedHeight: 40 }]
    index.setItems(source)
    assertMatches()

    source = [...source.slice(0, -1), { id: 'append', estimatedHeight: 80 }]
    index.setItems(source)
    assertMatches()

    source = [...source.slice(0, 5), { id: 'middle', estimatedHeight: 60 }, ...source.slice(5)]
    index.setItems(source)
    assertMatches()

    source = source.filter(item => item.id !== 'block-10')
    index.setItems(source)
    assertMatches()

    heights.set('middle', 120)
    index.setHeight('middle', 120)
    assertMatches()
  })
})
