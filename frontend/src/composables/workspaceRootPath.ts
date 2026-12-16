export interface WorkspaceRootScope {
  conversationId: string
  rootId: string
  scopeKey: string
  absolutePath: string
}

export function resolveWorkspaceRootPath(rootPath: string, relativePath: string): string {
  if (!rootPath) throw new Error('当前工作区根不可用')
  const root = rootPath.replace(/[\\/]+$/, '')
  const relative = relativePath.replace(/^[\\/]+/, '')
  return relative ? `${root}/${relative}` : root
}
