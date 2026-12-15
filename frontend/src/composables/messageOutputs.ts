import type { RunArtifactDTO, RunFileDTO } from '@/api'

export interface DocumentPresentation {
  label: string
  icon: string
}

export type MessageOutputItem =
  | (DocumentPresentation & {
    id: string
    kind: 'file'
    file: RunFileDTO
    title: string
    path: string
    createdAt: string
    timeLabel: string
    outsideWorkspace: boolean
  })
  | (DocumentPresentation & {
    id: string
    kind: 'artifact'
    title: string
    artifactId: string
    version: number
    createdAt: string
    timeLabel: string
  })

const CODE_EXTENSIONS = new Set([
  'js', 'jsx', 'ts', 'tsx', 'json', 'css', 'scss', 'less', 'html', 'htm', 'vue', 'svelte',
  'go', 'py', 'java', 'kt', 'c', 'h', 'cpp', 'hpp', 'cs', 'rs', 'swift',
  'sh', 'bash', 'zsh', 'ps1', 'sql', 'yaml', 'yml', 'toml', 'ini', 'xml',
])

const EXTENSION_PRESENTATIONS: Record<string, DocumentPresentation> = {
  md: { label: 'Markdown', icon: 'file-markdown' },
  markdown: { label: 'Markdown', icon: 'file-markdown' },
  mdx: { label: 'MDX', icon: 'file-markdown' },
  txt: { label: 'Text', icon: 'file-text' },
  log: { label: 'Log', icon: 'file-text' },
  pdf: { label: 'PDF', icon: 'file-pdf' },
  doc: { label: 'Word', icon: 'file-text' },
  docx: { label: 'Word', icon: 'file-text' },
  odt: { label: 'Word', icon: 'file-text' },
  rtf: { label: 'RTF', icon: 'file-text' },
  xls: { label: 'Sheet', icon: 'file-table' },
  xlsx: { label: 'Sheet', icon: 'file-table' },
  csv: { label: 'CSV', icon: 'file-table' },
  ods: { label: 'Sheet', icon: 'file-table' },
  ppt: { label: 'Slides', icon: 'file-presentation' },
  pptx: { label: 'Slides', icon: 'file-presentation' },
  odp: { label: 'Slides', icon: 'file-presentation' },
  svg: { label: 'SVG', icon: 'file-image' },
  png: { label: 'Image', icon: 'file-image' },
  jpg: { label: 'Image', icon: 'file-image' },
  jpeg: { label: 'Image', icon: 'file-image' },
  gif: { label: 'Image', icon: 'file-image' },
  webp: { label: 'Image', icon: 'file-image' },
  zip: { label: 'Archive', icon: 'package' },
  rar: { label: 'Archive', icon: 'package' },
  '7z': { label: 'Archive', icon: 'package' },
  tar: { label: 'Archive', icon: 'package' },
  gz: { label: 'Archive', icon: 'package' },
}

function extensionOf(name: string): string {
  const base = name.split(/[?#]/)[0].split('/').pop() ?? ''
  const dot = base.lastIndexOf('.')
  return dot >= 0 ? base.slice(dot + 1).toLowerCase() : ''
}

export function documentPresentation(name = '', artifactType = ''): DocumentPresentation {
  switch (artifactType.toLowerCase()) {
    case 'markdown': return { label: 'Markdown', icon: 'file-markdown' }
    case 'code': return { label: 'Code', icon: 'file-code' }
    case 'html': return { label: 'HTML', icon: 'file-code' }
    case 'svg': return { label: 'SVG', icon: 'file-image' }
  }
  const extension = extensionOf(name)
  if (CODE_EXTENSIONS.has(extension)) return { label: extension.toUpperCase(), icon: 'file-code' }
  return EXTENSION_PRESENTATIONS[extension] ?? { label: extension ? extension.toUpperCase() : '文件', icon: 'file' }
}

export function outputTimeLabel(value: string): string {
  if (!value || /^\d{4}-\d{2}-\d{2}$/.test(value)) return value
  const date = new Date(value)
  if (Number.isNaN(date.getTime())) return value
  const pad = (part: number) => String(part).padStart(2, '0')
  return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())} ${pad(date.getHours())}:${pad(date.getMinutes())}`
}

// 工作区文本变更只出现一次。导出文件和固定版本产物继续使用独立预览入口。
export function isReviewFile(file: RunFileDTO): boolean {
  return !file.outsideWorkspace && file.source === 'file_write' &&
    !/\.(pdf|docx?|odt|xlsx?|xlsm|ods|csv|tsv|pptx?|odp|png|jpe?g|webp|gif|bmp|ico|avif|zip|rar|7z|tar|gz|mp[34]|wav|mov|webm)$/i.test(file.relativePath)
}

export function hasPatch(file: RunFileDTO): boolean {
  return file.diffState === 'added' || file.diffState === 'modified'
}

export function undoLabel(state?: string): string {
  switch (state) {
    case 'undone': return '已撤销'
    case 'expired': return '撤销已过期'
    case 'conflict': return '文件已变化'
    case 'missing': return '文件已移走或删除'
    case 'unverified': return '无法核验'
    default: return ''
  }
}

export function undoBlocker(state?: string): string {
  switch (state) {
    case 'conflict': return '写入后文件又有修改，无法确认修改来源。已保留当前文件，不能自动撤销。'
    case 'missing': return '当前路径找不到文件，无法撤销。'
    case 'unverified': return '无法安全核对文件，请检查工作区、文件类型和访问权限。'
    default: return ''
  }
}

export function messageOutputItems(files: RunFileDTO[], artifacts: RunArtifactDTO[]): MessageOutputItem[] {
  const uniqueFiles = new Map<string, RunFileDTO>()
  for (const file of files) {
    if (!uniqueFiles.has(file.relativePath) || file.diffState) uniqueFiles.set(file.relativePath, file)
  }
  const latestArtifacts = new Map<string, RunArtifactDTO>()
  for (const artifact of artifacts) {
    const current = latestArtifacts.get(artifact.artifactId)
    if (!current || artifact.version >= current.version) latestArtifacts.set(artifact.artifactId, artifact)
  }
  const items: MessageOutputItem[] = []
  for (const file of uniqueFiles.values()) {
    const presentation = documentPresentation(file.relativePath)
    items.push({
      id: `file:${file.relativePath}`,
      kind: 'file',
      file,
      title: file.relativePath,
      path: file.relativePath,
      outsideWorkspace: file.outsideWorkspace,
      createdAt: file.createdAt,
      timeLabel: outputTimeLabel(file.createdAt),
      ...presentation,
    })
  }
  for (const artifact of latestArtifacts.values()) {
    const title = artifact.title || '未命名产物'
    const presentation = documentPresentation(title, artifact.type)
    items.push({
      id: `artifact:${artifact.artifactId}:${artifact.version}`,
      kind: 'artifact',
      title,
      artifactId: artifact.artifactId,
      version: artifact.version,
      createdAt: artifact.createdAt,
      timeLabel: outputTimeLabel(artifact.createdAt),
      ...presentation,
    })
  }
  return items.sort((left, right) => left.createdAt.localeCompare(right.createdAt))
}
