import type { MessageDTO } from '@/api'

export function dialogueDisplayTitle(title?: string): string {
  const value = title?.trim()
  if (!value || value === '新会话') return '新对话'
  return value
}

function specialMessageText(message: MessageDTO): string | undefined {
  if (message.autoContinuation) return '自动续作'
  if (message.goalSystemTurn && (message.goalTurn ?? 0) > 1) return `目标进度 · 第 ${message.goalTurn} 轮`
  if (message.planImplementationVersion) return `确认并实施计划 v${message.planImplementationVersion}`
  if (message.planGenerationId) return '实施计划'
  return undefined
}

function attachmentPreview(message: MessageDTO): string {
  const files = message.attachments
  if (!files?.length) return ''
  if (files.every(f => f.width > 0)) return '图片 · ' + files.length + ' 张'
  return files.length === 1 ? files[0].name : '附件 · ' + files.length + ' 个'
}

// 气泡和导航预览共用同一份可见文本。普通对话的内容不参与计划识别。
export function messageDisplayText(message: MessageDTO, separator = ''): string {
  const special = specialMessageText(message)
  if (special) return special
  const text = message.parts.filter(part => part.type === 'text').map(part => part.content).join(separator)
  return text || attachmentPreview(message)
}

/**
 * 迷你导航只需要短预览：命中前缀长度后立即停止，避免为百万字历史消息拼接全文。
 * 保留有限扫描余量以忽略开头空白；正常内容不会因此读取后续片段。
 */
export function messagePreviewText(message: MessageDTO, separator = '', limit = 120): string {
  const special = specialMessageText(message)
  if (special) return special
  const boundedLimit = Math.max(0, Math.floor(limit))
  if (!boundedLimit) return ''
  const maxScan = Math.max(boundedLimit + 32, boundedLimit * 4)
  let text = ''
  let scanned = 0
  for (const part of message.parts ?? []) {
    if (part.type !== 'text' || !part.content) continue
    const remaining = maxScan - scanned
    if (remaining <= 0) break
    const content = part.content.slice(0, remaining)
    scanned += content.length
    if (text && separator) text += separator
    text += content
    if (text.length >= boundedLimit || scanned >= maxScan) break
  }
  return text ? text.slice(0, boundedLimit) : attachmentPreview(message)
}
