import type { RunArtifactDTO, RunFileDTO } from '@/api'

export interface DocumentPresentation {
  label: string
  icon: string
}

export type MessageOutputItem =
  | (DocumentPresentation & {
    id: string
    kind: 'file'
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
  return /^\d{4}-\d{2}-\d{2}[ T]\d{2}:\d{2}/.test(value) ? value.slice(0, 16).replace('T', ' ') : value
}

export function messageOutputItems(files: RunFileDTO[], artifacts: RunArtifactDTO[]): MessageOutputItem[] {
  const uniqueFiles = new Map<string, RunFileDTO>()
  for (const file of files) {
    if (!uniqueFiles.has(file.relativePath)) uniqueFiles.set(file.relativePath, file)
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
