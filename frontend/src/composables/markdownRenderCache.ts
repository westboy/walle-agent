import { BoundedLRU, MEMORY_BUDGETS } from './memoryBudget'

const MARKDOWN_RENDERER_VERSION = 'v1'
interface CachedMarkdown {
  sourceType: 'chat' | 'file'
  source: string
  html: string
}
const cache = new BoundedLRU<CachedMarkdown>({
  budget: MEMORY_BUDGETS.markdown,
  estimateBytes: value => (value.source.length + value.html.length) * 2 + 32,
})

function cacheKey(sourceType: 'chat' | 'file', source: string): string {
  let first = 2166136261
  let second = 2246822519
  for (let index = 0; index < source.length; index++) {
    const code = source.charCodeAt(index)
    first = Math.imul(first ^ code, 16777619)
    second = Math.imul(second ^ code, 3266489917)
  }
  return `${sourceType}:${source.length}:${first >>> 0}:${second >>> 0}`
}

/** 只缓存已封存的历史 Markdown；流式正文每次都必须重新渲染。 */
export function renderMarkdownCached(
  source: string,
  sourceType: 'chat' | 'file',
  cacheable: boolean,
  render: () => string,
): string {
  if (!cacheable) return render()
  const key = cacheKey(sourceType, source)
  const cached = cache.get(key)
  if (cached?.sourceType === sourceType && cached.source === source) return cached.html
  const html = render()
  cache.set(key, { sourceType, source, html })
  return html
}

export function markdownCacheDiagnostics(): Record<string, unknown> {
  return {
    rendererVersion: MARKDOWN_RENDERER_VERSION,
    entries: cache.size,
    bytes: cache.bytes,
    evictions: cache.evictions,
    maxEntries: cache.budget.maxEntries,
    maxBytes: cache.budget.maxBytes,
  }
}

export function clearMarkdownRenderCache(): void {
  cache.clear()
}
