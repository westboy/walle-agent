/* markdownLinks：统一分类 Markdown 链接，避免不可信内容驱动主 WebView 导航。 */
export type MarkdownLinkKind = 'external' | 'fragment' | 'relative' | 'unsafe'

export interface MarkdownLinkTarget {
  kind: MarkdownLinkKind
  href: string
  url?: string
}

const SCHEME = /^([a-z][a-z\d+.-]*):/i

/** 仅允许 http(s) 与协议相对链接作为外部网页，其余显式协议一律拒绝。 */
export function classifyMarkdownLink(href: string): MarkdownLinkTarget {
  const value = href.trim()
  if (!value) return { kind: 'unsafe', href }
  if (value.startsWith('#')) return { kind: 'fragment', href: value }
  if (/^https?:\/\//i.test(value) || value.startsWith('//')) {
    try {
      const url = new URL(value.startsWith('//') ? `https:${value}` : value)
      if (url.protocol === 'http:' || url.protocol === 'https:') {
        return { kind: 'external', href: value, url: url.href }
      }
    } catch {
      return { kind: 'unsafe', href: value }
    }
  }
  if (SCHEME.test(value)) return { kind: 'unsafe', href: value }
  return { kind: 'relative', href: value }
}
