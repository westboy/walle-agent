import { describe, expect, it } from 'vitest'
import { createScrollTail } from './scrollTail'

describe('展开区滚动跟随', () => {
  it('默认跟随最新内容', () => {
    const tail = createScrollTail()
    expect(tail.following).toBe(true)
    expect(tail.targetScrollTop(900)).toBe(900)
  })

  it('用户上翻后停止跟随，回到底部再恢复', () => {
    const tail = createScrollTail()
    tail.sync(100, 300, 900)
    expect(tail.following).toBe(false)
    expect(tail.targetScrollTop(1200)).toBeUndefined()

    tail.sync(900, 300, 1200)
    expect(tail.following).toBe(true)
    expect(tail.targetScrollTop(1500)).toBe(1500)
  })

  it('内容不足一屏时视为贴在底部', () => {
    const tail = createScrollTail()
    tail.sync(0, 300, 200)
    expect(tail.following).toBe(true)
    expect(tail.targetScrollTop(200)).toBe(200)
  })

  it('重新展开后恢复默认跟随', () => {
    const tail = createScrollTail()
    tail.sync(0, 300, 900)
    expect(tail.following).toBe(false)

    tail.reset()
    expect(tail.following).toBe(true)
    expect(tail.targetScrollTop(900)).toBe(900)
  })

  it('底部阈值内的滚动仍算跟随', () => {
    const tail = createScrollTail()
    tail.sync(590, 300, 900)
    expect(tail.following).toBe(true)
  })
})
