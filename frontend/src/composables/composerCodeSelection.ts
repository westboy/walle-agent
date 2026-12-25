export interface ComposerCodeSelection {
  text: string
  source?: string
  language?: string
  startLine?: number
  endLine?: number
}

function selectionLocation(selection: ComposerCodeSelection): string {
  const start = selection.startLine
  const end = selection.endLine
  if (!Number.isFinite(start) || !Number.isFinite(end) || (start ?? 0) < 1 || (end ?? 0) < 1) return ''
  const first = Math.min(start!, end!)
  const last = Math.max(start!, end!)
  return first === last ? `:${first}` : `:${first}-${last}`
}

function selectionSource(selection: ComposerCodeSelection): string {
  return (selection.source ?? '').replace(/\s+/g, ' ').trim()
}

function selectionLanguage(selection: ComposerCodeSelection): string {
  const language = (selection.language ?? '').trim()
  return /^[A-Za-z0-9_+#.-]+$/.test(language) ? language : ''
}

function codeFence(text: string): string {
  const longest = Math.max(0, ...Array.from(text.matchAll(/`+/g), match => match[0].length))
  return '`'.repeat(Math.max(3, longest + 1))
}

/** 将编辑器选区转为带来源与行号的 Markdown 代码块，避免模型丢失文件上下文。 */
export function formatComposerCodeSelection(selection: ComposerCodeSelection): string {
  const text = selection.text.replace(/\r\n?/g, '\n')
  if (!text.trim()) return ''
  const source = selectionSource(selection)
  const location = selectionLocation(selection)
  const header = source ? `来源：${source}${location}` : `选中代码${location}`
  const fence = codeFence(text)
  const language = selectionLanguage(selection)
  const body = text.endsWith('\n') ? text : `${text}\n`
  return `${header}\n${fence}${language}\n${body}${fence}`
}

/** 追加到当前会话草稿；保留用户已写内容，并避免同一次选区被重复插入。 */
export function appendComposerCodeSelection(draft: string, selection: ComposerCodeSelection): string {
  const addition = formatComposerCodeSelection(selection)
  if (!addition) return draft
  if (draft.includes(addition)) return draft
  const current = draft.trimEnd()
  return current ? `${current}\n\n${addition}` : addition
}
