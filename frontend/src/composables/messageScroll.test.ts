import { describe, expect, it } from 'vitest'
import { messageAtBottom, restoreMessageScrollTop, shouldFollowMessageTail } from './messageScroll'

describe('message scroll positioning', () => {
  it('opens a conversation at the latest message when no position was saved', () => {
    expect(restoreMessageScrollTop(null, 5000, 800)).toBe(4200)
  })

  it('restores and clamps a saved position to the current content height', () => {
    expect(restoreMessageScrollTop(1200, 5000, 800)).toBe(1200)
    expect(restoreMessageScrollTop(9000, 5000, 800)).toBe(4200)
    expect(restoreMessageScrollTop(-10, 5000, 800)).toBe(0)
  })

  it('treats short content and the bottom threshold as pinned to the tail', () => {
    expect(messageAtBottom(0, 800, 700)).toBe(true)
    expect(messageAtBottom(4192, 800, 5000)).toBe(true)
    expect(messageAtBottom(4100, 800, 5000)).toBe(false)
  })

  it('only follows new content in the same conversation when the tail was visible', () => {
    expect(shouldFollowMessageTail(false, true, false)).toBe(true)
    expect(shouldFollowMessageTail(false, false, true)).toBe(true)
    expect(shouldFollowMessageTail(false, false, false)).toBe(false)
    expect(shouldFollowMessageTail(true, true, true)).toBe(false)
  })
})
