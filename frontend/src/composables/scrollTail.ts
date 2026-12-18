import { messageAtBottom } from './messageScroll'

// 展开区的滚动跟随：默认停在最新内容；用户上翻后停止跟随，滚回底部再恢复。
export const SCROLL_TAIL_THRESHOLD = 12

export interface ScrollTail {
  readonly following: boolean
  /** 重新展开或切换内容后恢复默认跟随。 */
  reset(): void
  /** 按当前滚动位置更新是否仍贴在底部。 */
  sync(scrollTop: number, clientHeight: number, scrollHeight: number): void
  /** 内容增长后要滚动到的位置；不跟随时返回 undefined。 */
  targetScrollTop(scrollHeight: number): number | undefined
}

export function createScrollTail(threshold = SCROLL_TAIL_THRESHOLD): ScrollTail {
  let following = true
  return {
    get following() { return following },
    reset() { following = true },
    sync(scrollTop, clientHeight, scrollHeight) {
      following = messageAtBottom(scrollTop, clientHeight, scrollHeight, threshold)
    },
    targetScrollTop(scrollHeight) {
      return following ? scrollHeight : undefined
    },
  }
}
