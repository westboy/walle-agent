import { Dialogs, FileService } from '@/api'
import type { RunArtifactDTO, RunFileDTO } from '@/api'

export interface FileChangeSummary {
  relativePath: string
  source: string
  diffState: string
  added: number
  removed: number
  recorded: boolean
  outsideWorkspace: boolean
  batchId?: string
  callId?: string
  // 同一路径可能被多次写入；保留全部调用归属，避免后续调用重复显示为工具行。
  callRefs?: Array<{ batchId: string; callId: string }>
  seq?: number
  undoState?: string
  createdAt?: string
}

export function fileChangeKey(file: Pick<FileChangeSummary, 'source' | 'relativePath'>): string {
  return `${file.source}:${file.relativePath}`
}

export function fileChangeVersion(file: FileChangeSummary): string {
  const identity = file.seq !== undefined ? `live:${file.seq}` : `saved:${file.createdAt ?? ''}`
  return [identity, file.diffState, file.added, file.removed].join(':')
}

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

// 工作区文本变更只出现一次。document_render 交付物和固定版本产物继续使用独立卡片入口。
export function isReviewFile(file: Pick<RunFileDTO, 'source' | 'relativePath' | 'outsideWorkspace'>): boolean {
  return !file.outsideWorkspace && file.source === 'file_write' &&
    !/\.(pdf|docx?|odt|xlsx?|xlsm|ods|csv|tsv|pptx?|odp|png|jpe?g|webp|gif|bmp|ico|avif|zip|rar|7z|tar|gz|mp[34]|wav|mov|webm)$/i.test(file.relativePath)
}

export function hasPatch(file: Pick<RunFileDTO, 'diffState'>): boolean {
  return file.diffState === 'added' || file.diffState === 'modified'
}

export function fileChangeLabel(file: FileChangeSummary): string {
  if (!file.recorded) return file.source === 'document_render' ? '文件已生成，但变更记录暂不可用' : '文件已写入，但变更记录暂不可用'
  if (file.source === 'document_render') return '已生成'
  switch (file.diffState) {
    case 'added': return '已新增'
    case 'modified': return '已修改'
    case 'unchanged': return '内容未变化'
    case 'binary': return '二进制文件，不提供文本差异'
    case 'too_large': return '文件超过快照大小限制'
    case 'excluded':
    case 'diverged': return '本轮未保存差异，可打开当前文件核对'
    default: return '文件已写入'
  }
}

// 标题已说明的状态不再用副标题逐字重复；未登记的统一解释由消息底部汇总降级提示展示一次。
export function fileChangeNotice(file: FileChangeSummary): string {
  if (!file.recorded) return ''
  switch (file.diffState) {
    case 'diverged': return '两次写入之间文件发生了其他变化，无法合并为本轮差异。'
    default: return hasPatch(file) || file.diffState === 'unchanged' || file.diffState === 'binary' ||
      file.diffState === 'too_large' || file.diffState === 'excluded' || file.source === 'document_render'
      ? '' : '本轮未保存该文件的差异快照。'
  }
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
    case 'conflict': return '写入后文件又被修改，不能撤销。'
    case 'missing': return '文件已移动或删除，不能撤销。'
    case 'unverified': return '无法核验文件，不能撤销。'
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

const SYSTEM_OPEN_EXT_RE = /\.(docx|xlsx|pdf|pptx|odt|ods|odp)$/i
const SESSION_NOT_READY = '会话尚未就绪'
const OPEN_FAILED = '无法打开文件：请确认已安装对应文档程序，或在右侧文件树中定位后手动打开。'
const REVEAL_FAILED = '打开所在文件夹失败：请确认文件未被移动或删除。'
const EXPORT_FAILED = '导出失败：请检查目标目录权限、磁盘空间或文件是否被占用。'
const EXPORT_FILTERS: Record<string, { DisplayName: string; Pattern: string }> = {
  docx: { DisplayName: 'Word 文档', Pattern: '*.docx' },
  xlsx: { DisplayName: 'Excel 工作簿', Pattern: '*.xlsx' },
  pdf: { DisplayName: 'PDF 文件', Pattern: '*.pdf' },
}

export type FileOutputItem = Extract<MessageOutputItem, { kind: 'file' }>

export interface DeliverableActionDeps {
  conversationId: string
  openFile?: (conversationId: string, path: string) => Promise<void>
  revealFile?: (conversationId: string, path: string) => Promise<void>
  // 另存为与定位两个动作都注入；取消对话框由 saveFileDialog 返回空串表示。
  saveFileDialog?: (options: { Title?: string; Filename?: string; Filters?: Array<{ DisplayName?: string; Pattern?: string }> }) => Promise<string>
  exportFile?: (conversationId: string, path: string, targetPath: string) => Promise<void>
}

/** 二进制 Office/PDF 不在右侧文本预览里打开，改由系统默认程序打开。 */
export function usesExternalOpen(file: Pick<RunFileDTO, 'relativePath' | 'outsideWorkspace'>): boolean {
  return !file.outsideWorkspace && SYSTEM_OPEN_EXT_RE.test(file.relativePath)
}

/** 二进制交付物及 document_render 文件都提供取出途径，产物版本与项目外文件不适用。 */
export function canShowOutputSideAction(item: MessageOutputItem): boolean {
  return item.kind === 'file' && !item.outsideWorkspace &&
    (usesExternalOpen(item.file) || item.file.source === 'document_render')
}

function defaultOpenFile(conversationId: string, path: string): Promise<void> {
  return FileService.OpenWorkspaceFile(conversationId, path)
}

function defaultRevealFile(conversationId: string, path: string): Promise<void> {
  return FileService.RevealWorkspaceFile(conversationId, path)
}

function defaultSaveFileDialog(options: { Title?: string; Filename?: string; Filters?: Array<{ DisplayName?: string; Pattern?: string }> }): Promise<string> {
  return Dialogs.SaveFile(options)
}

function defaultExportFile(conversationId: string, path: string, targetPath: string): Promise<void> {
  return FileService.ExportWorkspaceFile(conversationId, path, targetPath)
}

/** 返回 null 表示成功；非 null 表示需要展示给用户的简短中文错误。 */
export async function openMessageOutputFile(
  item: FileOutputItem,
  deps: DeliverableActionDeps,
  fallbackOpen: (path: string) => void,
): Promise<string | null> {
  const conversationId = deps.conversationId
  if (!conversationId) return SESSION_NOT_READY
  if (!usesExternalOpen(item.file)) {
    fallbackOpen(item.path)
    return null
  }
  try {
    await (deps.openFile ?? defaultOpenFile)(conversationId, item.path)
    return null
  } catch {
    return OPEN_FAILED
  }
}

/** 在系统文件管理器中显示文件（与“另存为”并列的次动作）。 */
export async function revealMessageOutputFile(item: FileOutputItem, deps: DeliverableActionDeps): Promise<string | null> {
  const conversationId = deps.conversationId
  if (!conversationId) return SESSION_NOT_READY
  try {
    await (deps.revealFile ?? defaultRevealFile)(conversationId, item.path)
    return null
  } catch {
    return REVEAL_FAILED
  }
}

/** 经 Dialogs.SaveFile 原生对话框导出。用户取消对话框返回 { exported: false, error: null }。 */
export async function exportMessageOutputFile(
  item: FileOutputItem,
  deps: DeliverableActionDeps,
): Promise<{ exported: boolean; error: string | null }> {
  // 原生对话框可能等待较久，会话与源路径必须固定为点击时的快照。
  const conversationId = deps.conversationId
  const sourcePath = item.path
  const fileName = sourcePath.split('/').pop() || item.title
  if (!conversationId) return { exported: false, error: SESSION_NOT_READY }
  const filter = EXPORT_FILTERS[extensionOf(sourcePath)]
  let target: string
  try {
    target = await (deps.saveFileDialog ?? defaultSaveFileDialog)({
      Title: '导出文件',
      Filename: fileName,
      Filters: filter ? [filter] : [],
    })
  } catch {
    return { exported: false, error: EXPORT_FAILED }
  }
  if (!target) return { exported: false, error: null }
  try {
    await (deps.exportFile ?? defaultExportFile)(conversationId, sourcePath, target)
    return { exported: true, error: null }
  } catch {
    return { exported: false, error: EXPORT_FAILED }
  }
}
