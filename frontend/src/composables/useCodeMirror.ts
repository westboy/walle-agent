/* CodeMirror 6 控制器：集中处理受控文档、语言竞态、只读与换行 compartment。
 * 外部文档同步不进入撤销历史；追加分页使用插入事务以保留滚动与选区。 */
import { Annotation, Compartment, EditorState, Prec, Text, Transaction } from '@codemirror/state'
import {
  EditorView,
  drawSelection,
  dropCursor,
  highlightActiveLine,
  highlightActiveLineGutter,
  keymap,
  lineNumbers,
} from '@codemirror/view'
import {
  defaultKeymap,
  deleteCharForward,
  history,
  historyKeymap,
  indentWithTab,
  redo,
  selectAll,
  undo,
} from '@codemirror/commands'
import {
  bracketMatching,
  foldGutter,
  foldKeymap,
  indentOnInput,
  type LanguageSupport,
} from '@codemirror/language'
import { search } from '@codemirror/search'
import { walleEditorTheme, walleSyntaxHighlighting } from '@/theme/codemirror'
import { codeMirrorLanguageForContent, loadCodeMirrorLanguage } from './codeMirrorLanguage'
import type { EditCommand } from './useEditMenu'

export interface CodeMirrorOptions {
  parent: HTMLElement
  doc: string
  language?: string
  readOnly?: boolean
  lineWrapping?: boolean
  ariaLabel?: string
  onChange?: (doc: string) => void
  onUpdate?: () => void
  loadLanguage?: (language: string) => Promise<LanguageSupport | null>
}

export interface CodeMirrorController {
  view: EditorView
  setDocument: (doc: string) => void
  setLanguage: (language: string) => Promise<void>
  setReadOnly: (readOnly: boolean) => void
  setLineWrapping: (lineWrapping: boolean) => void
  focus: () => void
  destroy: () => void
}

const externalDocument = Annotation.define<boolean>()

function lineSeparatorOf(doc: string): string {
  return doc.match(/\r\n|\r|\n/)?.[0] ?? '\n'
}

function clampPosition(position: number, length: number): number {
  return Math.max(0, Math.min(position, length))
}

function readClipboardText(): Promise<string> {
  if (!navigator.clipboard?.readText) return Promise.reject(new Error('无法读取剪贴板，请使用键盘快捷键粘贴'))
  return navigator.clipboard.readText().catch(() => {
    throw new Error('无法读取剪贴板，请检查剪贴板权限或使用键盘快捷键粘贴')
  })
}

async function writeClipboardText(text: string): Promise<void> {
  if (!navigator.clipboard?.writeText) throw new Error('无法访问剪贴板，请使用键盘快捷键')
  await navigator.clipboard.writeText(text)
}

/** 应用编辑菜单与 CodeMirror 共用同一命令实现，避免 execCommand 绕过状态与历史。 */
export async function executeCodeMirrorCommand(view: EditorView, command: EditCommand): Promise<void> {
  view.focus()
  if (view.state.readOnly && command !== 'copy' && command !== 'select-all') {
    throw new Error('当前编辑操作不可用')
  }
  if (command === 'undo') {
    undo(view)
    return
  }
  if (command === 'redo') {
    redo(view)
    return
  }
  if (command === 'select-all') {
    selectAll(view)
    return
  }
  if (command === 'delete') {
    deleteCharForward(view)
    return
  }
  if (command === 'copy' || command === 'cut') {
    const text = view.state.selection.ranges.map((range) => view.state.sliceDoc(range.from, range.to)).join('\n')
    if (!text) throw new Error('请先选择要复制的文本')
    await writeClipboardText(text)
    if (command === 'cut') {
      view.dispatch(view.state.replaceSelection(''))
    }
    return
  }
  const text = await readClipboardText()
  if (text) view.dispatch({ ...view.state.replaceSelection(text), scrollIntoView: true })
}

export function useCodeMirror(options: CodeMirrorOptions): CodeMirrorController {
  const languageCompartment = new Compartment()
  const readOnlyCompartment = new Compartment()
  const lineWrappingCompartment = new Compartment()
  const lineSeparatorCompartment = new Compartment()
  let requestedLanguage = options.language ?? ''
  let languageGeneration = 0
  let applyingExternal = false
  let destroyed = false

  const initialSeparator = lineSeparatorOf(options.doc)
  const initialDoc = Text.of(options.doc.split(/\r\n|\r|\n/))
  const view = new EditorView({
    parent: options.parent,
    doc: initialDoc,
    extensions: [
      lineNumbers(),
      highlightActiveLineGutter(),
      foldGutter(),
      history(),
      drawSelection(),
      dropCursor(),
      EditorState.allowMultipleSelections.of(true),
      EditorState.tabSize.of(2),
      indentOnInput(),
      bracketMatching(),
      highlightActiveLine(),
      search({ top: true }),
      walleSyntaxHighlighting,
      walleEditorTheme,
      EditorView.contentAttributes.of({
        'aria-label': options.ariaLabel ?? '代码编辑器',
        spellcheck: 'false',
        autocorrect: 'off',
        autocapitalize: 'off',
      }),
      lineSeparatorCompartment.of(EditorState.lineSeparator.of(initialSeparator)),
      languageCompartment.of([]),
      readOnlyCompartment.of([
        EditorState.readOnly.of(options.readOnly ?? false),
        EditorView.editable.of(!(options.readOnly ?? false)),
      ]),
      lineWrappingCompartment.of(options.lineWrapping === false ? [] : EditorView.lineWrapping),
      Prec.highest(keymap.of([
        // 返回 false 而不吞事件，让 App 的 Ctrl/Cmd+K、Ctrl/Cmd+B 继续生效。
        { key: 'Mod-k', run: () => false },
        { key: 'Mod-b', run: () => false },
        indentWithTab,
      ])),
      keymap.of([...defaultKeymap, ...historyKeymap, ...foldKeymap]),
      EditorView.updateListener.of((update) => {
        options.onUpdate?.()
        if (!update.docChanged || applyingExternal) return
        const doc = update.state.sliceDoc()
        options.onChange?.(doc)
        const wasLimited = codeMirrorLanguageForContent(requestedLanguage, update.startState.sliceDoc()) === ''
        const isLimited = codeMirrorLanguageForContent(requestedLanguage, doc) === ''
        if (requestedLanguage && wasLimited !== isLimited) {
          queueMicrotask(() => {
            if (!destroyed) void setLanguage(requestedLanguage)
          })
        }
      }),
    ],
  })

  async function setLanguage(language: string): Promise<void> {
    requestedLanguage = language
    const generation = ++languageGeneration
    const effective = codeMirrorLanguageForContent(language, view.state.sliceDoc())
    if (!effective) {
      view.dispatch({ effects: languageCompartment.reconfigure([]) })
      return
    }
    let support: LanguageSupport | null = null
    try {
      support = await (options.loadLanguage ?? loadCodeMirrorLanguage)(effective)
    } catch {
      support = null
    }
    if (destroyed || generation !== languageGeneration) return
    view.dispatch({ effects: languageCompartment.reconfigure(support ? [support] : []) })
  }

  function setDocument(doc: string): void {
    if (destroyed) return
    const current = view.state.sliceDoc()
    if (doc === current) return
    const state = view.state
    const selection = state.selection.main
    const scrollTop = view.scrollDOM.scrollTop
    const append = doc.startsWith(current)
    const changes = append
      ? { from: current.length, insert: doc.slice(current.length) }
      : { from: 0, to: current.length, insert: doc }

    applyingExternal = true
    try {
      view.dispatch({
        changes,
        selection: {
          anchor: clampPosition(selection.anchor, doc.length),
          head: clampPosition(selection.head, doc.length),
        },
        effects: lineSeparatorCompartment.reconfigure(EditorState.lineSeparator.of(lineSeparatorOf(doc))),
        annotations: [
          externalDocument.of(true),
          Transaction.addToHistory.of(false),
          Transaction.remote.of(true),
        ],
      })
    } finally {
      applyingExternal = false
    }
    view.scrollDOM.scrollTop = scrollTop
  }

  function setReadOnly(readOnly: boolean): void {
    if (destroyed || view.state.readOnly === readOnly) return
    view.dispatch({
      effects: readOnlyCompartment.reconfigure([
        EditorState.readOnly.of(readOnly),
        EditorView.editable.of(!readOnly),
      ]),
    })
  }

  function setLineWrapping(lineWrapping: boolean): void {
    if (destroyed) return
    view.dispatch({
      effects: lineWrappingCompartment.reconfigure(lineWrapping ? EditorView.lineWrapping : []),
    })
  }

  function destroy(): void {
    if (destroyed) return
    destroyed = true
    languageGeneration += 1
    view.destroy()
  }

  void setLanguage(requestedLanguage)

  return {
    view,
    setDocument,
    setLanguage,
    setReadOnly,
    setLineWrapping,
    focus: () => view.focus(),
    destroy,
  }
}
