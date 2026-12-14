import { ChatService, type AttachmentInfo } from '@/api'

export type DraftAttachment = {
  key: number
  name: string
  size: number
  info?: AttachmentInfo
  error?: string
}

export const acceptAttachments = '.png,.jpg,.jpeg,.webp,.txt,.md,.markdown'
let nextKey = 0

type FileTransfer = { files: ArrayLike<File> }
export function receiveFiles(event: {
  clipboardData?: FileTransfer | null
  dataTransfer?: FileTransfer | null
  preventDefault: () => void
}, add: (files: File[]) => void) {
  const files = (event.clipboardData ?? event.dataTransfer)?.files
  if (!files?.length) return
  event.preventDefault()
  add(Array.from(files))
}

export function attachmentIssue(items: DraftAttachment[], support: string, ordinary: boolean) {
  if (!items.length) return ''
  if (!ordinary) return '附件仅用于普通对话，请退出当前模式或移除附件'
  if (items.some(item => item.error)) return '请移除无法读取的附件'
  if (items.some(item => !item.info)) return '正在处理附件…'
  if (!items.some(item => item.info?.width)) return ''
  if (support === 'unsupported') return '当前模型不支持图片'
  return support === 'supported' ? '' : '当前模型的图片能力未确认'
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

// 捕获原会话的列表和 ID，切换会话、移除或重挂载都不能改变异步结果的归属。
export async function stageFile(items: DraftAttachment[], conversationId: string, file: Pick<File, 'name' | 'size'>, read: () => Promise<string>) {
  if (items.length >= 4) throw new Error('每条消息最多添加 4 个附件')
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
