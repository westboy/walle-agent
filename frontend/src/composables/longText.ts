// 长文本预览：工具参数、结果与错误共用的截断规则，阈值与用户消息长文本保持一致。
export const LONG_TEXT_CHAR_LIMIT = 800
export const LONG_TEXT_LINE_LIMIT = 12

export interface LongTextPreview {
  preview: string
  truncated: boolean
  lines: number
  chars: number
}

function clipLines(lines: string[]): string {
  const picked: string[] = []
  let length = 0
  for (const line of lines) {
    if (picked.length >= LONG_TEXT_LINE_LIMIT) break
    const next = length + (picked.length ? 1 : 0) + line.length
    if (next > LONG_TEXT_CHAR_LIMIT) break
    picked.push(line)
    length = next
  }
  if (picked.length) return picked.join('\n')
  // 单行超长文本没有可用的整行预览，退回到按字符截断。
  return Array.from(lines[0] ?? '').slice(0, LONG_TEXT_CHAR_LIMIT).join('')
}

// 超过阈值才截断，返回的预览始终是原文的前缀，展开后显示完整原文。
export function longTextPreview(text: string): LongTextPreview {
  const normalized = text.replace(/\r\n?/g, '\n').replace(/\n+$/, '')
  const lines = normalized ? normalized.split('\n') : []
  const chars = Array.from(text).length
  const truncated = chars >= LONG_TEXT_CHAR_LIMIT || lines.length >= LONG_TEXT_LINE_LIMIT
  if (!truncated) return { preview: text, truncated, lines: lines.length, chars }
  return { preview: clipLines(lines), truncated, lines: lines.length, chars }
}
