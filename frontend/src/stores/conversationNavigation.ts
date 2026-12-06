interface ConversationRow {
  id: string
  projectId?: string
  pinned: boolean
  updatedAt: string
}

export function conversationTime(value: string): number {
  return Date.parse(value) || 0
}

// 项目归属独立于目录绑定，会话只有所属项目打开时才进入导航。
export function orderedVisibleConversations<T extends ConversationRow>(
  rows: readonly T[],
  openProjectIds: ReadonlySet<string>,
): T[] {
  return [...new Map(rows.map((row) => [row.id, row])).values()]
    .filter((row) => !row.projectId || openProjectIds.has(row.projectId))
    .sort((a, b) => Number(b.pinned) - Number(a.pinned) || conversationTime(b.updatedAt) - conversationTime(a.updatedAt))
}

// 只覆盖列表请求发出后已确认的本地修改，保留服务器的其余行。
export function mergeListChanges<T extends { id: string }>(
  rows: readonly T[],
  changes: ReadonlyMap<string, T | null>,
): T[] {
  const merged = new Map(rows.map((row) => [row.id, row]))
  for (const [id, row] of changes) {
    if (row === null) merged.delete(id)
    else merged.set(id, row)
  }
  return [...merged.values()]
}
