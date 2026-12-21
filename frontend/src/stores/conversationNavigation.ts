interface ConversationRow {
  id: string
  projectId?: string
  pinned: boolean
  updatedAt: string
}

export const CONVERSATION_PAGE_SIZE = 10

export function conversationGroupKey(row: Pick<ConversationRow, 'projectId'>): string {
  return row.projectId ? `project:${row.projectId}` : 'dialogues'
}

export function conversationTime(value: string): number {
  return Date.parse(value) || 0
}

// 与后端游标顺序一致，时间相同时按 ID 倒序，避免分页边界抖动。
export function compareConversationRows(a: ConversationRow, b: ConversationRow): number {
  return Number(b.pinned) - Number(a.pinned)
    || conversationTime(b.updatedAt) - conversationTime(a.updatedAt)
    || b.id.localeCompare(a.id)
}

// 项目归属独立于目录绑定，会话只有所属项目打开时才进入导航。
export function orderedVisibleConversations<T extends ConversationRow>(
  rows: readonly T[],
  openProjectIds: ReadonlySet<string>,
): T[] {
  return [...new Map(rows.map((row) => [row.id, row])).values()]
    .filter((row) => !row.projectId || openProjectIds.has(row.projectId))
    .sort(compareConversationRows)
}

// 侧栏每个分组只展示首屏条数；当前选中会话是唯一允许额外保留的例外。
export function sidebarConversationItems<T extends ConversationRow>(
  rows: readonly T[],
  activeId: string | null,
  limit = CONVERSATION_PAGE_SIZE,
): T[] {
  const ordered = [...rows].sort(compareConversationRows)
  const visible = ordered.slice(0, Math.max(0, limit))
  if (!activeId) return visible
  const active = ordered.find((row) => row.id === activeId)
  if (active && !visible.some((row) => row.id === activeId)) visible.push(active)
  return visible
}

// 项目归属与目录绑定独立；分组只负责侧栏展示，不改变持久状态。
export function groupConversationsForNavigation<T extends ConversationRow, P extends { id: string }>(
  rows: readonly T[],
  projects: readonly P[],
): { projects: { project: P; items: T[] }[]; dialogues: T[] } {
  const byProject = new Map<string, T[]>()
  const dialogues: T[] = []
  for (const row of rows) {
    if (!row.projectId) {
      dialogues.push(row)
      continue
    }
    const items = byProject.get(row.projectId) ?? []
    items.push(row)
    byProject.set(row.projectId, items)
  }
  return {
    projects: projects.map((project) => ({ project, items: byProject.get(project.id) ?? [] })),
    dialogues,
  }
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
