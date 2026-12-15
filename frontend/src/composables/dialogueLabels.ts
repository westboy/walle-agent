import type { MessageDTO } from '@/api'

export function dialogueDisplayTitle(title?: string): string {
  const value = title?.trim()
  if (!value || value === '新会话') return '新对话'
  return value
}

// 气泡和导航预览共用同一份可见文本。普通对话的内容不参与计划识别。
export function messageDisplayText(message: MessageDTO, separator = ''): string {
  if (message.autoContinuation) return '自动续作'
  if (message.goalSystemTurn && (message.goalTurn ?? 0) > 1) return `目标进度 · 第 ${message.goalTurn} 轮`
  if (message.planImplementationVersion) return `确认并实施计划 v${message.planImplementationVersion}`
  if (message.planGenerationId) return '实施计划'
  const text = message.parts.filter(part => part.type === 'text').map(part => part.content).join(separator)
  const files = message.attachments
  if (text || !files?.length) return text
  if (files.every(f => f.width > 0)) return '图片 · ' + files.length + ' 张'
  return files.length === 1 ? files[0].name : '附件 · ' + files.length + ' 个'
}
