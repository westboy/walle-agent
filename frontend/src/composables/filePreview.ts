export type FilePreviewKind = 'markdown' | 'image' | 'svg' | 'css' | 'text'

const IMAGE_EXTENSIONS = new Set(['png', 'jpg', 'jpeg', 'gif', 'webp', 'bmp'])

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
