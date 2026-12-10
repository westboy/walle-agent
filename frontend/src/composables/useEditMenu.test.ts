import { afterEach, describe, expect, it, vi } from 'vitest'
import {
  canRunEditCommand,
  editMenuItems,
  executeEditCommand,
  findEditableTarget,
  hasEditableSelection,
  isEditCommand,
  resolveEditableTarget,
  type EditableTarget,
} from './useEditMenu'

function inputTarget(overrides: Partial<EditableTarget> = {}): EditableTarget {
  const value = overrides.value ?? 'hello'
  const target: EditableTarget = {
    tagName: 'INPUT',
    value,
    selectionStart: 0,
    selectionEnd: 0,
    disabled: false,
    readOnly: false,
    focus: vi.fn(),
    contains: () => false,
    select: vi.fn(),
    setRangeText: vi.fn(function (this: EditableTarget, text: string, start: number, end: number) {
      const current = this.value ?? ''
      this.value = current.slice(0, start) + text + current.slice(end)
      this.selectionStart = start + text.length
      this.selectionEnd = start + text.length
    }),
    ownerDocument: {
      execCommand: vi.fn(() => true),
      getSelection: () => null,
      createEvent: () => ({ initEvent: vi.fn() }),
    } as unknown as Document,
    ...overrides,
  }
  return target
}

afterEach(() => {
  vi.unstubAllGlobals()
})

describe('application edit menu', () => {
  it('recognizes editable controls and contenteditable regions but rejects disabled controls', () => {
    expect(findEditableTarget(inputTarget())?.tagName).toBe('INPUT')
    expect(findEditableTarget(inputTarget({ tagName: 'TEXTAREA' }))?.tagName).toBe('TEXTAREA')
    expect(findEditableTarget(inputTarget({ tagName: 'DIV', isContentEditable: true }))?.tagName).toBe('DIV')
    expect(findEditableTarget(inputTarget({ disabled: true }))).toBeNull()
    expect(findEditableTarget(inputTarget({ tagName: 'DIV', isContentEditable: false }))).toBeNull()
    expect(findEditableTarget(null)).toBeNull()
  })

  it('prefers the focused editor and otherwise falls back to the composer', () => {
    const focused = inputTarget({ value: 'focused' })
    const composer = inputTarget({ tagName: 'TEXTAREA', value: 'composer' })
    expect(resolveEditableTarget(focused, composer)).toBe(focused)
    expect(resolveEditableTarget(inputTarget({ tagName: 'DIV' }), composer)).toBe(composer)
    expect(resolveEditableTarget(null, null)).toBeNull()
  })

  it('detects a non-collapsed selection in text controls and contenteditable regions', () => {
    expect(hasEditableSelection(inputTarget({ selectionStart: 1, selectionEnd: 4 }))).toBe(true)
    expect(hasEditableSelection(inputTarget({ selectionStart: 2, selectionEnd: 2 }))).toBe(false)
    expect(hasEditableSelection(inputTarget({
      tagName: 'DIV',
      isContentEditable: true,
      selectionStart: null,
      selectionEnd: null,
      ownerDocument: {
        getSelection: () => ({ isCollapsed: false, rangeCount: 1, anchorNode: {} }),
      } as unknown as Document,
    }))).toBe(true)
  })

  it('disables mutating commands without an editable target or with a read-only target', () => {
    expect(canRunEditCommand('undo', null)).toBe(false)
    expect(canRunEditCommand('undo', inputTarget())).toBe(true)
    expect(canRunEditCommand('cut', inputTarget({ readOnly: true }))).toBe(false)
    expect(canRunEditCommand('copy', inputTarget({ readOnly: true, selectionStart: 0, selectionEnd: 2 }))).toBe(true)
    expect(canRunEditCommand('select-all', inputTarget({ readOnly: true }))).toBe(true)
    expect(canRunEditCommand('copy', inputTarget({ selectionStart: 1, selectionEnd: 1 }))).toBe(false)
    expect(canRunEditCommand('cut', inputTarget({ selectionStart: 1, selectionEnd: 1 }))).toBe(false)
  })

  it('builds the edit menu in native order with separators and platform shortcuts', () => {
    expect(isEditCommand('undo')).toBe(true)
    expect(isEditCommand('history-divider')).toBe(false)
    const windowsItems = editMenuItems(false, inputTarget({ selectionStart: 0, selectionEnd: 2 }))
    expect(windowsItems.map((item) => item.key)).toEqual([
      'undo', 'redo', 'history-divider',
      'cut', 'copy', 'paste', 'delete', 'clipboard-divider',
      'select-all',
    ])
    expect(windowsItems.find((item) => item.key === 'undo')).toMatchObject({ label: '撤销', shortcut: 'Ctrl+Z' })
    expect(windowsItems.find((item) => item.key === 'redo')).toMatchObject({ label: '重做', shortcut: 'Ctrl+Y' })
    expect(windowsItems.find((item) => item.key === 'cut')).toMatchObject({ disabled: false })
    expect(windowsItems.find((item) => item.key === 'history-divider')).toMatchObject({ type: 'divider' })

    const macItems = editMenuItems(true, inputTarget())
    expect(macItems.find((item) => item.key === 'undo')).toMatchObject({ shortcut: '⌘Z' })
    expect(macItems.find((item) => item.key === 'redo')).toMatchObject({ shortcut: '⇧⌘Z' })
  })

  it('focuses the saved editor and uses the native editing command when available', async () => {
    const target = inputTarget()
    await executeEditCommand('undo', target)

    expect(target.focus).toHaveBeenCalledOnce()
    expect(target.ownerDocument.execCommand).toHaveBeenCalledWith('undo')
  })

  it('rejects execution when no editable target is available', async () => {
    await expect(executeEditCommand('paste', null)).rejects.toThrow('请先聚焦输入框')
  })

  it('falls back to the Clipboard API for copy when the native command is unavailable', async () => {
    const writeText = vi.fn().mockResolvedValue(undefined)
    vi.stubGlobal('navigator', { clipboard: { writeText } })
    const target = inputTarget({ selectionStart: 1, selectionEnd: 4 })
    target.ownerDocument.execCommand = vi.fn(() => false)

    await executeEditCommand('copy', target)

    expect(writeText).toHaveBeenCalledWith('ell')
  })

  it('falls back to the Clipboard API and inserts pasted text into the saved editor', async () => {
    const readText = vi.fn().mockResolvedValue('A')
    vi.stubGlobal('navigator', { clipboard: { readText } })
    const target = inputTarget({ value: 'hello', selectionStart: 2, selectionEnd: 2 })
    target.ownerDocument.execCommand = vi.fn(() => false)

    await executeEditCommand('paste', target)

    expect(readText).toHaveBeenCalledOnce()
    expect(target.value).toBe('heAllo')
    expect(target.selectionStart).toBe(3)
    expect(target.selectionEnd).toBe(3)
  })
})
