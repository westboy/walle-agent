import { ChatService, type AttachmentInfo } from '@/api'
import { LONG_TEXT_CHAR_LIMIT, LONG_TEXT_LINE_LIMIT } from './longText'

export type DraftAttachment = {
  key: number
  name: string
  size: number
  info?: AttachmentInfo
  historical?: boolean
  error?: string
}

export type PastedText = {
  id: number
  text: string
}

// 不限制文件选择器后缀：类型与大小由后端统一校验并决定内联或工作区交付。
export const acceptAttachments = ''
export const MAX_ATTACHMENTS_PER_MESSAGE = 20
let nextKey = 0

type FileTransfer = { files: ArrayLike<File>; getData?: (type: string) => string }

export function pastedTextStats(text: string): { lines: number; chars: number } {
  const normalized = text.replace(/\r\n?/g, '\n').replace(/\n+$/, '')
  return { lines: normalized ? normalized.split('\n').length : 0, chars: Array.from(text).length }
}

export function pastedMessageContent(items: PastedText[], draft: string): string {
  const pasted = items.map(item => item.text).filter(text => text.trim()).join('\n\n')
  return [pasted, draft.trim()].filter(part => part.trim()).join('\n\n').trim()
}

export function isLongText(text: string): boolean {
  const stats = pastedTextStats(text)
  return stats.chars >= LONG_TEXT_CHAR_LIMIT || stats.lines >= LONG_TEXT_LINE_LIMIT
}

export function receiveFiles(event: {
  clipboardData?: FileTransfer | null
  dataTransfer?: FileTransfer | null
  preventDefault: () => void
}, add: (files: File[]) => void, addPasted?: (text: string) => void) {
  const files = (event.clipboardData ?? event.dataTransfer)?.files
  if (files?.length) {
    event.preventDefault()
    add(Array.from(files))
    return
  }
  const text = event.clipboardData?.getData?.('text/plain') ?? ''
  if (!addPasted || !isLongText(text)) return
  event.preventDefault()
  addPasted(text)
}

export function attachmentIssue(items: DraftAttachment[], support: string, ordinary: boolean, workspaceBound = true) {
  if (!items.length) return ''
  if (!ordinary) return '附件仅用于普通对话，请退出当前任务入口或移除附件'
  if (items.some(item => !item.info && !item.error)) return '正在处理附件…'
  if (!workspaceBound && items.some(item => item.info?.delivery === 'workspace')) {
    return '部分附件需交付到工作区由工具读取，请先绑定会话工作区'
  }
  if (!items.some(item => item.info?.width)) return ''
  if (support === 'unsupported') return '当前模型不支持图片'
  return support === 'supported' ? '' : '当前模型的图片能力未确认'
}

// 单个文件的解析错误只留在文件卡上，但同样阻止发送。
export function attachmentBlocked(items: DraftAttachment[]): boolean {
  return items.some(item => !!item.error)
}

export function attachmentKindLabel(file: AttachmentInfo): string {
  if (file.width > 0) return '图片'
  if (file.delivery === 'workspace') return '文件 · 存工作区'
  const ext = file.name.toLowerCase().split('.').pop() ?? ''
  return ext === 'txt' || ext === 'md' || ext === 'markdown' ? '文本' : '文档'
}

export function fileBytes(file: File): Promise<string> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader()
    reader.onload = () => resolve(String(reader.result).split(',')[1] ?? '')
    reader.onerror = () => reject(new Error('无法读取文件'))
    reader.readAsDataURL(file)
  })
}

export function formatBytes(size: number) {
  return size < 1024 ? size + ' B' : size < 1048576 ? Math.ceil(size / 1024) + ' KB' : (size / 1048576).toFixed(1) + ' MB'
}

// 历史附件只加入草稿引用，不读取字节、不创建新附件记录。
export function reuseAttachment(items: DraftAttachment[], file: AttachmentInfo): DraftAttachment {
  if (items.length >= MAX_ATTACHMENTS_PER_MESSAGE) throw new Error(`每条消息最多添加 ${MAX_ATTACHMENTS_PER_MESSAGE} 个附件`)
  if (items.some(item => item.info?.id === file.id)) throw new Error('附件已在草稿中')
  if (items.reduce((sum, item) => sum + item.size, file.size) > 20 * 1048576) throw new Error('附件合计不能超过 20 MiB')
  const item: DraftAttachment = { key: ++nextKey, name: file.name, size: file.size, info: file, historical: true }
  items.push(item)
  return item
}

// 捕获原会话的列表和 ID，切换会话、移除或重挂载都不能改变异步结果的归属。
export async function stageFile(items: DraftAttachment[], conversationId: string, file: Pick<File, 'name' | 'size'>, read: () => Promise<string>) {
  if (items.length >= MAX_ATTACHMENTS_PER_MESSAGE) throw new Error(`每条消息最多添加 ${MAX_ATTACHMENTS_PER_MESSAGE} 个附件`)
  if (file.size > 8 * 1048576) throw new Error('单个附件不能超过 8 MiB')
  if (items.reduce((sum, item) => sum + item.size, file.size) > 20 * 1048576) throw new Error('附件合计不能超过 20 MiB')
  const key = ++nextKey
  items.push({ key, name: file.name, size: file.size })
  const current = () => items.find(item => item.key === key)
  try {
    const bytes = await read()
    if (!current()) return
    const info = await ChatService.StageAttachment(conversationId, file.name, bytes)
    const item = current()
    if (item) item.info = info
    else await ChatService.DiscardAttachment(conversationId, info.id)
  } catch (cause) {
    const item = current()
    if (item) item.error = cause instanceof Error ? cause.message : '附件读取失败'
    else throw cause
  }
}
