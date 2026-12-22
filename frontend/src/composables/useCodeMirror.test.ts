// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { language } from '@codemirror/language'
import { json } from '@codemirror/lang-json'
import { python } from '@codemirror/lang-python'
import type { LanguageSupport } from '@codemirror/language'
import { CODE_HIGHLIGHT_LIMITS } from './useCodeHighlight'
import { executeCodeMirrorCommand, useCodeMirror, type CodeMirrorController } from './useCodeMirror'

let parent: HTMLDivElement
let controller: CodeMirrorController | null
const clipboardDescriptor = Object.getOwnPropertyDescriptor(navigator, 'clipboard')

beforeEach(() => {
  parent = document.createElement('div')
  document.body.append(parent)
  controller = null
})

afterEach(() => {
  controller?.destroy()
  parent.remove()
  if (clipboardDescriptor) Object.defineProperty(navigator, 'clipboard', clipboardDescriptor)
  else Reflect.deleteProperty(navigator, 'clipboard')
  vi.restoreAllMocks()
})

function deferred<T>() {
  let resolve!: (value: T) => void
  const promise = new Promise<T>((done) => { resolve = done })
  return { promise, resolve }
}

describe('CodeMirror 受控文档', () => {
  it('本地输入只回写一次，外部回写不重置光标', () => {
    const onChange = vi.fn()
    controller = useCodeMirror({ parent, doc: 'hello', onChange })
    controller.view.dispatch({ changes: { from: 5, insert: '!' }, selection: { anchor: 6 } })
    expect(onChange).toHaveBeenCalledExactlyOnceWith('hello!')

    controller.setDocument('hello!')
    expect(onChange).toHaveBeenCalledTimes(1)
    expect(controller.view.state.selection.main.head).toBe(6)
  })

  it('外部版本替换文档且不写入撤销历史', async () => {
    const current = useCodeMirror({ parent, doc: 'first' })
    controller = current
    current.setDocument('second version')
    expect(current.view.state.doc.toString()).toBe('second version')
    expect(current.view.state.selection.main.head).toBe(0)
    current.view.dispatch({ changes: { from: 0, insert: 'x' } })
    // 通过公开命令验证外部替换没有成为可撤销步骤。
    await executeCodeMirrorCommand(current.view, 'undo')
    expect(current.view.state.doc.toString()).toBe('second version')
  })

  it('分页追加保留滚动位置', () => {
    controller = useCodeMirror({ parent, doc: 'one\ntwo' })
    controller.view.scrollDOM.scrollTop = 120
    controller.setDocument('one\ntwo\nthree')
    expect(controller.view.state.doc.toString()).toBe('one\ntwo\nthree')
    expect(controller.view.scrollDOM.scrollTop).toBe(120)
  })

  it('只读状态同时约束编辑器 DOM 与菜单命令', async () => {
    controller = useCodeMirror({ parent, doc: 'read only', readOnly: true })
    expect(controller.view.state.readOnly).toBe(true)
    expect(controller.view.contentDOM.contentEditable).toBe('false')
    await expect(executeCodeMirrorCommand(controller.view, 'paste')).rejects.toThrow('当前编辑操作不可用')
    expect(controller.view.state.doc.toString()).toBe('read only')
  })

  it('保留 CRLF 与末尾换行，编辑后不丢字符', () => {
    const onChange = vi.fn()
    controller = useCodeMirror({ parent, doc: 'a\r\nb\r\n', onChange })
    expect(controller.view.state.sliceDoc()).toBe('a\r\nb\r\n')
    controller.view.dispatch({ changes: { from: controller.view.state.doc.length, insert: 'c' } })
    expect(onChange).toHaveBeenLastCalledWith('a\r\nb\r\nc')
    expect(controller.view.state.lineBreak).toBe('\r\n')
  })

  it('异步语言切换只应用最后一次请求', async () => {
    const py = deferred<LanguageSupport | null>()
    const js = deferred<LanguageSupport | null>()
    const loadLanguage = vi.fn((value: string) => value === 'python' ? py.promise : js.promise)
    controller = useCodeMirror({ parent, doc: 'const value = 1', loadLanguage })
    const first = controller.setLanguage('python')
    const second = controller.setLanguage('json')
    const jsonSupport = json()
    js.resolve(jsonSupport)
    await second
    py.resolve(python())
    await first
    expect(controller.view.state.facet(language)).toBe(jsonSupport.language)
  })

  it('超限内容关闭语法解析且不请求语言包', async () => {
    const loadLanguage = vi.fn().mockResolvedValue(null)
    controller = useCodeMirror({
      parent,
      doc: 'x'.repeat(CODE_HIGHLIGHT_LIMITS.maxLineChars + 1),
      language: 'typescript',
      loadLanguage,
    })
    await Promise.resolve()
    expect(loadLanguage).not.toHaveBeenCalled()
    expect(controller.view.state.facet(language)).toBeNull()
  })

  it('销毁后移除编辑器 DOM 且重复销毁安全', () => {
    controller = useCodeMirror({ parent, doc: 'text' })
    expect(parent.querySelector('.cm-editor')).not.toBeNull()
    controller.destroy()
    controller.destroy()
    expect(parent.querySelector('.cm-editor')).toBeNull()
  })

  it('菜单撤销重做与全选走编辑器事务', async () => {
    controller = useCodeMirror({ parent, doc: 'abc' })
    controller.view.dispatch({ changes: { from: 3, insert: 'd' } })
    await executeCodeMirrorCommand(controller.view, 'undo')
    expect(controller.view.state.doc.toString()).toBe('abc')
    await executeCodeMirrorCommand(controller.view, 'redo')
    expect(controller.view.state.doc.toString()).toBe('abcd')
    await executeCodeMirrorCommand(controller.view, 'select-all')
    expect(controller.view.state.selection.ranges[0]).toMatchObject({ from: 0, to: 4 })
  })
})
