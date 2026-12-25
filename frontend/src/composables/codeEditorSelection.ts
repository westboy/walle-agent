import type { EditorState } from '@codemirror/state'

export interface CodeEditorSelection {
  text: string
  startLine: number
  endLine: number
  source?: string
  language?: string
}

/** 读取主选区及真实行号；选区结束于下一行行首时仍归属于最后选中的一行。 */
export function readCodeEditorSelection(state: EditorState): Omit<CodeEditorSelection, 'source' | 'language'> | null {
  const range = state.selection.main
  if (range.empty) return null
  const text = state.sliceDoc(range.from, range.to)
  if (!text) return null
  const startLine = state.doc.lineAt(range.from).number
  const endPosition = range.to > range.from && state.doc.lineAt(range.to).from === range.to
    ? range.to - 1
    : range.to
  const endLine = state.doc.lineAt(endPosition).number
  return { text, startLine, endLine }
}
