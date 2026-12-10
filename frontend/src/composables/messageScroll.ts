export const MESSAGE_BOTTOM_THRESHOLD = 8

export function messageAtBottom(
  scrollTop: number,
  clientHeight: number,
  scrollHeight: number,
  threshold = MESSAGE_BOTTOM_THRESHOLD,
): boolean {
  return scrollHeight <= clientHeight + threshold || scrollTop + clientHeight >= scrollHeight - threshold
}

export function restoreMessageScrollTop(saved: number | null, scrollHeight: number, clientHeight: number): number {
  const maxScrollTop = Math.max(0, scrollHeight - clientHeight)
  if (saved === null || !Number.isFinite(saved)) return maxScrollTop
  return Math.min(Math.max(0, saved), maxScrollTop)
}

export function shouldFollowMessageTail(
  conversationChanged: boolean,
  lastMessageChanged: boolean,
  atBottom: boolean,
): boolean {
  return !conversationChanged && (lastMessageChanged || atBottom)
}
