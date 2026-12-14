import type { MessageDTO } from '@/api'

export function dialogueDisplayTitle(title?: string): string {
  const value = title?.trim()
  if (!value || value === '新会话') return '新对话'
  return value
}

// 气泡和导航预览共用同一份可见文本。普通对话的内容不参与计划识别。
export function messageDisplayText(message: MessageDTO, separator = ''): string {
  if (message.planImplementationVersion) return `确认并实施计划 v${message.planImplementationVersion}`
  if (message.planGenerationId) return '实施计划'
  return message.parts.filter(part => part.type === 'text').map(part => part.content).join(separator)
}
