/* Mermaid 渲染：Markdown 先输出安全占位符，节点插入 DOM 后再异步生成 SVG。
 * 图表源码与普通 Markdown 同样不可信：严格模式解析，SVG 注入前再次消毒，
 * 失败时保留源码，不阻塞正文，也不记录可能包含用户内容的错误。 */
import DOMPurify from 'dompurify'
import { isSafeSvgCss, isUnsafeSvgAttribute } from '@/composables/svgPreview'

type MermaidInstance = (typeof import('mermaid'))['default']

const MAX_MERMAID_TEXT_SIZE = 50_000
const FORBIDDEN_SVG_TAGS = new Set([
  'script', 'foreignobject', 'iframe', 'object', 'embed', 'audio', 'video',
  'image', 'feimage', 'animate', 'animatemotion', 'animatetransform', 'set', 'discard',
])
const sources = new WeakMap<HTMLElement, string>()
const renderTokens = new WeakMap<HTMLElement, number>()
let mermaidModule: Promise<MermaidInstance> | undefined
let diagramSequence = 0
let themeObserver: MutationObserver | undefined

function loadMermaid(): Promise<MermaidInstance> {
  if (!mermaidModule) {
    mermaidModule = import('mermaid')
      .then(({ default: mermaid }) => mermaid)
      .catch((error: unknown) => {
        mermaidModule = undefined
        throw error
      })
  }
  return mermaidModule
}

function configureMermaid(mermaid: MermaidInstance): void {
  mermaid.initialize({
    startOnLoad: false,
    securityLevel: 'strict',
    theme: document.documentElement.getAttribute('data-theme') === 'dark' ? 'dark' : 'default',
    suppressErrorRendering: true,
    maxTextSize: MAX_MERMAID_TEXT_SIZE,
    maxEdges: 500,
    logLevel: 'fatal',
    secure: ['securityLevel', 'startOnLoad', 'maxTextSize', 'maxEdges', 'suppressErrorRendering', 'theme', 'themeCSS', 'logLevel'],
  })
}

function sanitizeSvg(svg: string): string {
  const parsed = new DOMParser().parseFromString(svg, 'image/svg+xml')
  if (parsed.querySelector('parsererror') || parsed.documentElement.localName.toLowerCase() !== 'svg') return ''
  const elements = Array.from(parsed.querySelectorAll('*'))
  for (const element of elements) {
    const tag = element.localName.toLowerCase()
    if (FORBIDDEN_SVG_TAGS.has(tag)) {
      element.remove()
      continue
    }
    if (tag === 'style' && !isSafeSvgCss(element.textContent ?? '')) {
      element.remove()
      continue
    }
    for (const attribute of Array.from(element.attributes)) {
      if (isUnsafeSvgAttribute(attribute.name, attribute.value)) element.removeAttribute(attribute.name)
    }
  }
  return DOMPurify.sanitize(new XMLSerializer().serializeToString(parsed.documentElement), {
    USE_PROFILES: { svg: true, svgFilters: true },
    FORBID_TAGS: [...FORBIDDEN_SVG_TAGS],
    ALLOW_DATA_ATTR: false,
  })
}

async function renderPlaceholder(placeholder: HTMLElement, source: string): Promise<void> {
  const token = (renderTokens.get(placeholder) ?? 0) + 1
  renderTokens.set(placeholder, token)
  placeholder.classList.remove('w-mermaid-pending', 'w-mermaid-error', 'w-mermaid-rendered')
  placeholder.classList.add('w-mermaid-rendering')

  const isCurrent = () => renderTokens.get(placeholder) === token && placeholder.isConnected
  try {
    const mermaid = await loadMermaid()
    if (!isCurrent()) return
    configureMermaid(mermaid)
    await mermaid.parse(source)
    if (!isCurrent()) return
    const { svg } = await mermaid.render(`w-mermaid-${++diagramSequence}`, source)
    if (!isCurrent()) return

    const template = document.createElement('template')
    template.innerHTML = sanitizeSvg(svg)
    const element = template.content.firstElementChild
    if (!element || element.tagName.toLowerCase() !== 'svg') throw new Error('Mermaid 未返回 SVG')
    element.setAttribute('role', 'img')
    element.setAttribute('aria-label', 'Mermaid 图表')
    placeholder.replaceChildren(element)
    placeholder.classList.remove('w-mermaid-rendering')
    placeholder.classList.add('w-mermaid-rendered')
  } catch {
    if (!isCurrent()) return
    placeholder.classList.remove('w-mermaid-rendering')
    placeholder.classList.add('w-mermaid-error')
  }
}

function ensureThemeObserver(): void {
  if (themeObserver || typeof MutationObserver === 'undefined') return
  themeObserver = new MutationObserver(() => {
    document.querySelectorAll<HTMLElement>('.w-mermaid-rendered').forEach((placeholder) => {
      const source = sources.get(placeholder)
      if (source) void renderPlaceholder(placeholder, source)
    })
  })
  themeObserver.observe(document.documentElement, { attributes: true, attributeFilter: ['data-theme'] })
}

/** 扫描并渲染容器内尚未处理的 Mermaid 占位符。 */
export function hydrateMermaid(root: ParentNode): void {
  ensureThemeObserver()
  root.querySelectorAll<HTMLElement>('.w-mermaid-pending').forEach((placeholder) => {
    const source = placeholder.querySelector('code')?.textContent ?? ''
    if (!source.trim() || source.length > MAX_MERMAID_TEXT_SIZE) {
      placeholder.classList.remove('w-mermaid-pending')
      placeholder.classList.add('w-mermaid-error')
      return
    }
    sources.set(placeholder, source)
    void renderPlaceholder(placeholder, source)
  })
}
