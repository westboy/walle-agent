/* SVG 预览消毒：只允许静态图形和本地引用。原始 SVG 不注入宿主 DOM，
 * 消毒结果仅作为 blob 交给 <img>，脚本、事件、外链和嵌入内容均被移除。 */
import DOMPurify from 'dompurify'

const FORBIDDEN_TAGS = new Set([
  'script', 'foreignobject', 'iframe', 'object', 'embed', 'audio', 'video',
  'image', 'feimage', 'animate', 'animatemotion', 'animatetransform', 'set', 'discard',
])

export type SvgPreviewResult = {
  markup: string
  removedUnsafe: boolean
  error: string
}

/** 拒绝会发起外部请求或执行代码的 CSS；仅允许 url(#local) 这类图形引用。 */
export function isSafeSvgCss(value: string): boolean {
  // CSS 注释会在解析时移除，先归一化以免 u/**/rl(...) 绕过 URL 检查。
  const normalized = value.replace(/\/\*[\s\S]*?\*\//g, '')
  if (/@|\\|expression\s*\(|javascript\s*:|behavior\s*:|-moz-binding|image-set\s*\(|src\s*\(/i.test(normalized)) return false
  const references = [...normalized.matchAll(/url\s*\(\s*(['"]?)(.*?)\1\s*\)/gi)]
  return references.every((match) => match[2].trim().startsWith('#'))
}

/** SVG 引用只允许文档内片段，禁止网页、文件与数据 URL。 */
export function isSafeSvgReference(value: string): boolean {
  const trimmed = value.trim()
  return trimmed.startsWith('#') && !/javascript\s*:|data\s*:/i.test(trimmed)
}

/** 统一判断 SVG 属性是否可能执行代码或触发外部资源读取。 */
export function isUnsafeSvgAttribute(name: string, value: string): boolean {
  const normalizedName = name.toLowerCase()
  if (normalizedName.startsWith('on') || normalizedName === 'srcset' || normalizedName === 'xml:base') return true
  if (normalizedName === 'href' || normalizedName === 'xlink:href' || normalizedName === 'src') {
    return !isSafeSvgReference(value)
  }
  if (normalizedName === 'style' || normalizedName === 'fill' || normalizedName === 'stroke' || normalizedName === 'filter' ||
    normalizedName === 'clip-path' || normalizedName === 'mask' || normalizedName === 'cursor' || normalizedName.startsWith('marker')) {
    return !isSafeSvgCss(value)
  }
  return false
}

function sanitizeTree(root: ParentNode): boolean {
  let removedUnsafe = false
  const elements = Array.from(root.querySelectorAll('*'))
  if (root.nodeType === 1) elements.unshift(root as Element)
  for (const element of elements) {
    const tag = element.localName.toLowerCase()
    if (FORBIDDEN_TAGS.has(tag)) {
      element.remove()
      removedUnsafe = true
      continue
    }
    if (tag === 'style' && !isSafeSvgCss(element.textContent ?? '')) {
      element.remove()
      removedUnsafe = true
      continue
    }
    for (const attribute of Array.from(element.attributes)) {
      if (isUnsafeSvgAttribute(attribute.name, attribute.value)) {
        element.removeAttribute(attribute.name)
        removedUnsafe = true
      }
    }
  }
  return removedUnsafe
}

/** 在浏览器内生成可交给 <img> 的静态 SVG；无 DOM 或消毒失败时明确失败，不返回原文。 */
export function sanitizeSvgPreview(source: string): SvgPreviewResult {
  if (/<!DOCTYPE|<!ENTITY/i.test(source)) {
    return { markup: '', removedUnsafe: false, error: 'SVG 包含不支持的文档类型或实体声明' }
  }
  if (typeof DOMParser === 'undefined' || typeof XMLSerializer === 'undefined' || typeof document === 'undefined' || typeof DOMPurify.sanitize !== 'function') {
    return { markup: '', removedUnsafe: false, error: '当前环境无法安全预览 SVG' }
  }
  const parsed = new DOMParser().parseFromString(source, 'image/svg+xml')
  if (parsed.querySelector('parsererror') || parsed.documentElement.localName.toLowerCase() !== 'svg') {
    return { markup: '', removedUnsafe: false, error: 'SVG 文件格式无效' }
  }

  let removedUnsafe = sanitizeTree(parsed)
  const serialized = new XMLSerializer().serializeToString(parsed.documentElement)
  const fragment = DOMPurify.sanitize(serialized, {
    RETURN_DOM_FRAGMENT: true,
    USE_PROFILES: { svg: true, svgFilters: true },
    FORBID_TAGS: [...FORBIDDEN_TAGS],
    ALLOW_DATA_ATTR: false,
  }) as DocumentFragment
  removedUnsafe = sanitizeTree(fragment) || removedUnsafe

  const container = document.createElement('div')
  container.append(fragment)
  const svg = container.querySelector('svg')
  if (!svg) return { markup: '', removedUnsafe, error: 'SVG 预览消毒失败' }
  svg.setAttribute('xmlns', 'http://www.w3.org/2000/svg')
  return { markup: new XMLSerializer().serializeToString(svg), removedUnsafe, error: '' }
}
