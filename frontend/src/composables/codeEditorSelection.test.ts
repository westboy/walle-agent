import { EditorState } from '@codemirror/state'
import { describe, expect, it } from 'vitest'
import { readCodeEditorSelection } from './codeEditorSelection'

describe('CodeMirror 选区读取', () => {
  it('返回主选区正文与起止行号', () => {
    const state = EditorState.create({ doc: 'first\nsecond\nthird', selection: { anchor: 6, head: 12 } })
    expect(readCodeEditorSelection(state)).toEqual({ text: 'second', startLine: 2, endLine: 2 })
  })

  it('选区结束于下一行行首时不会多算一行', () => {
    const state = EditorState.create({ doc: 'first\nsecond\nthird', selection: { anchor: 6, head: 13 } })
    expect(readCodeEditorSelection(state)).toEqual({ text: 'second\n', startLine: 2, endLine: 2 })
  })

  it('折叠选区不产生可添加内容', () => {
    const state = EditorState.create({ doc: 'first\nsecond', selection: { anchor: 2 } })
    expect(readCodeEditorSelection(state)).toBeNull()
  })
})
