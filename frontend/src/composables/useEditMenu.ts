import {
  canRunCodeMirrorEditCommand,
  findCodeMirrorEditAdapter,
  getActiveCodeMirrorEditAdapter,
} from './codeMirrorEditBridge'

export type EditCommand = 'undo' | 'redo' | 'cut' | 'copy' | 'paste' | 'delete' | 'select-all'

export interface EditableTarget {
  tagName: string
  value?: string
  selectionStart?: number | null
  selectionEnd?: number | null
  disabled?: boolean
  readOnly?: boolean
  isContentEditable?: boolean
  ownerDocument: Document
  focus: () => void
  contains: (node: Node | null) => boolean
  select?: () => void
  setRangeText?: (text: string, start: number, end: number, selectionMode?: 'start' | 'end' | 'preserve') => void
  dispatchEvent?: (event: Event) => boolean
}

export interface EditMenuOption {
  key: string
  label?: string
  shortcut?: string
  disabled?: boolean
  type?: 'divider'
}

const editCommands: EditCommand[] = ['undo', 'redo', 'cut', 'copy', 'paste', 'delete', 'select-all']

export function isEditCommand(key: string | number): key is EditCommand {
  return typeof key === 'string' && editCommands.includes(key as EditCommand)
}

export function findEditableTarget(value: unknown): EditableTarget | null {
  if (!value || typeof value !== 'object') return null
  // 只读 CodeMirror 的 contentDOM 不是 contenteditable，仍需支持复制与全选。
  if (findCodeMirrorEditAdapter(value)) return value as EditableTarget
  const target = value as EditableTarget
  const tagName = target.tagName?.toUpperCase()
  if (tagName === 'INPUT' || tagName === 'TEXTAREA') {
    return target.disabled ? null : target
  }
  return target.isContentEditable === true && !target.disabled ? target : null
}

export function resolveEditableTarget(active: unknown, fallback: unknown): EditableTarget | null {
  const focused = findEditableTarget(active)
  if (focused) return focused
  const activeEditor = getActiveCodeMirrorEditAdapter()
  if (activeEditor) return activeEditor.contentDOM as unknown as EditableTarget
  return findEditableTarget(fallback)
}

export function hasEditableSelection(target: EditableTarget): boolean {
  const adapter = findCodeMirrorEditAdapter(target)
  if (adapter) return adapter.hasSelection
  if (typeof target.selectionStart === 'number' && typeof target.selectionEnd === 'number') {
    return target.selectionEnd > target.selectionStart
  }
  const selection = target.ownerDocument.getSelection?.()
  return !!selection && selection.rangeCount > 0 && !selection.isCollapsed
}

export function canRunEditCommand(command: EditCommand, target: EditableTarget | null): boolean {
  if (!target) return false
  const adapter = findCodeMirrorEditAdapter(target)
  if (adapter) return canRunCodeMirrorEditCommand(command, adapter)
  if (target.readOnly && command !== 'copy' && command !== 'select-all') return false
  if ((command === 'cut' || command === 'copy') && !hasEditableSelection(target)) return false
  return true
}

export function editMenuItems(isMac: boolean, target: EditableTarget | null): EditMenuOption[] {
  const modifier = isMac ? '⌘' : 'Ctrl+'
  const item = (key: EditCommand, label: string, shortcut?: string): EditMenuOption => ({
    key,
    label,
    shortcut,
    disabled: !canRunEditCommand(key, target),
  })
  return [
    item('undo', '撤销', `${modifier}Z`),
    item('redo', '重做', isMac ? '⇧⌘Z' : 'Ctrl+Y'),
    { key: 'history-divider', type: 'divider' },
    item('cut', '剪切', `${modifier}X`),
    item('copy', '复制', `${modifier}C`),
    item('paste', '粘贴', `${modifier}V`),
    item('delete', '删除'),
    { key: 'clipboard-divider', type: 'divider' },
    item('select-all', '全选', `${modifier}A`),
  ]
}

function selectedText(target: EditableTarget): string {
  if (typeof target.selectionStart === 'number' && typeof target.selectionEnd === 'number') {
    return (target.value ?? '').slice(target.selectionStart, target.selectionEnd)
  }
  return target.ownerDocument.getSelection?.()?.toString() ?? ''
}

function notifyInput(target: EditableTarget): void {
  const event = target.ownerDocument.createEvent('Event')
  event.initEvent('input', true, true)
  target.dispatchEvent?.(event)
}

function replaceSelection(target: EditableTarget, text: string): void {
  if (
    typeof target.selectionStart === 'number' &&
    typeof target.selectionEnd === 'number' &&
    target.setRangeText
  ) {
    const start = target.selectionStart
    target.setRangeText(text, start, target.selectionEnd, 'end')
    notifyInput(target)
    return
  }

  const selection = target.ownerDocument.getSelection?.()
  if (!selection || selection.rangeCount === 0) throw new Error('当前区域没有可编辑的选区')
  const range = selection.getRangeAt(0)
  if (!target.contains(range.commonAncestorContainer)) throw new Error('当前区域没有可编辑的选区')
  range.deleteContents()
  if (text) {
    const node = target.ownerDocument.createTextNode(text)
    range.insertNode(node)
    range.setStartAfter(node)
    range.collapse(true)
    selection.removeAllRanges()
    selection.addRange(range)
  }
  notifyInput(target)
}

async function writeClipboardText(text: string): Promise<void> {
  if (!navigator.clipboard?.writeText) throw new Error('无法访问剪贴板，请使用键盘快捷键')
  await navigator.clipboard.writeText(text)
}

async function readClipboardText(): Promise<string> {
  if (!navigator.clipboard?.readText) throw new Error('无法读取剪贴板，请使用键盘快捷键粘贴')
  try {
    return await navigator.clipboard.readText()
  } catch {
    throw new Error('无法读取剪贴板，请检查剪贴板权限或使用键盘快捷键粘贴')
  }
}

export async function executeEditCommand(command: EditCommand, target: EditableTarget | null): Promise<void> {
  if (!target) throw new Error('请先聚焦输入框或可编辑区域')
  if (!canRunEditCommand(command, target)) throw new Error('当前编辑操作不可用')

  const adapter = findCodeMirrorEditAdapter(target)
  if (adapter) {
    adapter.focus()
    await adapter.execute(command)
    return
  }

  target.focus()
  try {
    if (target.ownerDocument.execCommand(command)) return
  } catch {
    // WebView 可能禁用旧式编辑命令，继续使用 Clipboard API。
  }

  if (command === 'copy' || command === 'cut') {
    const text = selectedText(target)
    if (!text) throw new Error('请先选择要复制的文本')
    await writeClipboardText(text)
    if (command === 'cut') replaceSelection(target, '')
    return
  }
  if (command === 'paste') {
    const text = await readClipboardText()
    if (!text) return
    try {
      if (target.ownerDocument.execCommand('insertText', false, text)) return
    } catch {
      // 手动插入仍会触发 input，保持 Vue 绑定与浏览器行为一致。
    }
    replaceSelection(target, text)
    return
  }
  if (command === 'delete') {
    replaceSelection(target, '')
    return
  }
  if (command === 'select-all') {
    if (target.select) target.select()
    else target.ownerDocument.getSelection()?.selectAllChildren(target as unknown as Node)
    return
  }
  throw new Error('当前环境不支持此编辑操作，请使用键盘快捷键')
}
