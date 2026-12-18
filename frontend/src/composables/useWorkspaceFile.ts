import { useFileStore } from '@/stores/file'
import { useWorkspaceStore } from '@/stores/workspace'

export function isMarkdownFile(path: string): boolean {
  return /\.(md|markdown|mdx)$/i.test(path)
}

// 按文档所在目录解析相对链接。实际读取仍由 FileService 按会话根复核。
export function markdownFileLink(currentPath: string, href: string) {
  const [raw, fragment = ''] = href.split('#', 2)
  try {
    const path = decodeURIComponent(raw.split('?')[0]).replaceAll('\\', '/')
    const anchor = decodeURIComponent(fragment)
    if (!path) return { path: currentPath, anchor, directory: false }
    if (path.startsWith('/') || path.includes(':') || path.includes('\0')) return null
    const parts = currentPath.split('/').slice(0, -1)
    for (const part of path.split('/')) {
      if (!part || part === '.') continue
      if (part === '..') {
        if (!parts.length) return null
        parts.pop()
      } else parts.push(part)
    }
    return { path: parts.join('/'), anchor, directory: path.endsWith('/') }
  } catch {
    return null
  }
}

export async function openWorkspaceFile(path: string): Promise<void> {
  const workspaceStore = useWorkspaceStore()
  const fileStore = useFileStore()
  workspaceStore.openFile(path)
  await fileStore.revealFile(path)
}

export async function openWorkspaceFileReference(reference: string): Promise<void> {
  await useFileStore().openFileReference(reference)
}
