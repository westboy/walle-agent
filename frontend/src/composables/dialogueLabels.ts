export function dialogueDisplayTitle(title?: string): string {
  const value = title?.trim()
  if (!value || value === '新会话') return '新对话'
  return value
}
