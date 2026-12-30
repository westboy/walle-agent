/* markdownLinks：统一分类 Markdown 链接，避免不可信内容驱动主 WebView 导航。 */
export type MarkdownLinkKind = 'external' | 'fragment' | 'relative' | 'unsafe'

export interface MarkdownLinkTarget {
  kind: MarkdownLinkKind
  href: string
  url?: string
}

export interface MarkdownFileLink {
  path: string
  anchor: string
  directory: boolean
}

export type ChatMarkdownFileLink =
  | { kind: 'file'; path: string }
  | { kind: 'ignored' }
  | { kind: 'invalid' }

const SCHEME = /^([a-z][a-z\d+.-]*):/i
const CONTROL_CHARACTERS = /[\u0000-\u001f\u007f]/

/** 仅允许 http(s) 与协议相对链接作为外部网页，其余显式协议一律拒绝。 */
export function classifyMarkdownLink(href: string): MarkdownLinkTarget {
  const value = href.trim()
  if (!value || CONTROL_CHARACTERS.test(value)) return { kind: 'unsafe', href }
  if (value.startsWith('#')) return { kind: 'fragment', href: value }
  if (/^https?:\/\//i.test(value) || value.startsWith('//')) {
    try {
      const url = new URL(value.startsWith('//') ? `https:${value}` : value)
      if (url.protocol === 'http:' || url.protocol === 'https:') {
        if (url.username || url.password) return { kind: 'unsafe', href }
        return { kind: 'external', href: value, url: url.href }
      }
    } catch {
      return { kind: 'unsafe', href }
    }
  }
  if (SCHEME.test(value)) return { kind: 'unsafe', href }
  return { kind: 'relative', href: value }
}

/** 按文档所在目录解析相对链接；实际读取仍由 FileService 按会话根复核。 */
export function markdownFileLink(currentPath: string, href: string): MarkdownFileLink | null {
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

/** 聊天正文没有源文件路径，相对链接固定按当前工作区根解析。 */
export function chatMarkdownFileLink(href: string): ChatMarkdownFileLink {
  if (classifyMarkdownLink(href).kind !== 'relative') return { kind: 'ignored' }
  const target = markdownFileLink('', href)
  if (!target || target.directory || !target.path) return { kind: 'invalid' }
  return { kind: 'file', path: target.path }
}
