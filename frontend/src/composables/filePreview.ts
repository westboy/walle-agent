export type FilePreviewKind = 'markdown' | 'image' | 'svg' | 'css' | 'text'

const IMAGE_EXTENSIONS = new Set(['png', 'jpg', 'jpeg', 'gif', 'webp', 'bmp'])

/** 小体积代码/纯文本可自动读完；与既有语法高亮阈值保持一致，避免大文件阻塞预览。 */
export const TEXT_PREVIEW_FULL_LOAD_MAX_BYTES = 256 * 1024

function extension(path: string): string {
  const name = path.replaceAll('\\', '/').split('/').pop()?.toLowerCase() ?? ''
  const dot = name.lastIndexOf('.')
  return dot >= 0 ? name.slice(dot + 1) : ''
}

/** 文件预览只按路径选择容器；真实图片格式仍由后端按内容校验。 */
export function filePreviewKind(path: string): FilePreviewKind {
  const ext = extension(path)
  if (ext === 'md' || ext === 'markdown' || ext === 'mdx') return 'markdown'
  if (ext === 'svg') return 'svg'
  if (IMAGE_EXTENSIONS.has(ext)) return 'image'
  if (ext === 'css') return 'css'
  return 'text'
}

/** Markdown 文档与资源保持既有加载边界；小体积代码/纯文本自动续页至完整。 */
export function shouldAutoLoadTextFile(path: string, totalSize: number): boolean {
  const kind = filePreviewKind(path)
  return (kind === 'text' || kind === 'css') &&
    Number.isFinite(totalSize) &&
    totalSize > 0 &&
    totalSize <= TEXT_PREVIEW_FULL_LOAD_MAX_BYTES
}

export function decodeBase64Bytes(encoded: string): Uint8Array {
  const binary = atob(encoded)
  const bytes = new Uint8Array(binary.length)
  for (let index = 0; index < binary.length; index += 1) bytes[index] = binary.charCodeAt(index)
  return bytes
}

export function decodeBase64Text(encoded: string): string {
  return new TextDecoder().decode(decodeBase64Bytes(encoded))
}

export function fileAssetDataUrl(contentType: string, data: string): string {
  return `data:${contentType};base64,${data}`
}

/** 将回复中的文件代码引用归一为工作区相对路径，并去掉常见的行号后缀。 */
export function normalizeFileReference(reference: string): string {
  let path = reference.trim().replaceAll('\\', '/')
  path = path.replace(/:\d+(?::\d+)?$/, '')
  path = path.replace(/^\.\//, '')
  if (!path || path.startsWith('/') || /^[A-Za-z]:\//.test(path) || path.includes('\0')) return ''
  if (path.split('/').includes('..')) return ''
  return path.replace(/^\/+|\/+$/g, '')
}
