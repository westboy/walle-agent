// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest'
import {
  findCodeMirrorEditAdapter,
  getActiveCodeMirrorEditAdapter,
  registerCodeMirrorEditAdapter,
  subscribeCodeMirrorEditState,
  notifyCodeMirrorEditStateChanged,
  type CodeMirrorEditAdapter,
} from './codeMirrorEditBridge'
import {
  canRunEditCommand,
  executeEditCommand,
  findEditableTarget,
  type EditableTarget,
} from './useEditMenu'

let unregister: (() => void) | null = null

afterEach(() => {
  unregister?.()
  unregister = null
  document.body.replaceChildren()
})

function adapter(overrides: Partial<CodeMirrorEditAdapter> = {}): CodeMirrorEditAdapter {
  const contentDOM = document.createElement('div')
  contentDOM.textContent = 'editor'
  contentDOM.tabIndex = 0
  document.body.append(contentDOM)
  return {
    contentDOM,
    readOnly: false,
    hasSelection: true,
    canUndo: true,
    canRedo: false,
    focus: vi.fn(),
    execute: vi.fn().mockResolvedValue(undefined),
    ...overrides,
  }
}

describe('CodeMirror 编辑菜单桥', () => {
  it('从 contentDOM 内部节点定位适配器并刷新菜单状态', () => {
    const target = adapter()
    const child = document.createElement('span')
    target.contentDOM.append(child)
    unregister = registerCodeMirrorEditAdapter(target)
    const listener = vi.fn()
    const unsubscribe = subscribeCodeMirrorEditState(listener)

    expect(findCodeMirrorEditAdapter(child)).toBe(target)
    target.contentDOM.dispatchEvent(new Event('pointerdown'))
    expect(getActiveCodeMirrorEditAdapter()).toBe(target)
    listener.mockClear()
    expect(findEditableTarget(child)).toBe(child)
    expect(canRunEditCommand('copy', child as unknown as EditableTarget)).toBe(true)
    expect(canRunEditCommand('redo', child as unknown as EditableTarget)).toBe(false)
    notifyCodeMirrorEditStateChanged()
    expect(listener).toHaveBeenCalledOnce()
    unsubscribe()
  })

  it('菜单命令交给适配器，不调用原生 execCommand', async () => {
    const target = adapter()
    unregister = registerCodeMirrorEditAdapter(target)
    const execCommand = vi.fn()
    Object.defineProperty(document, 'execCommand', { value: execCommand, configurable: true })

    await executeEditCommand('copy', target.contentDOM as unknown as EditableTarget)

    expect(target.focus).toHaveBeenCalledOnce()
    expect(target.execute).toHaveBeenCalledExactlyOnceWith('copy')
    expect(execCommand).not.toHaveBeenCalled()
    Reflect.deleteProperty(document, 'execCommand')
  })

  it('只读编辑器仅允许复制和全选', async () => {
    const target = adapter({ readOnly: true })
    unregister = registerCodeMirrorEditAdapter(target)
    expect(canRunEditCommand('copy', target.contentDOM as unknown as EditableTarget)).toBe(true)
    expect(canRunEditCommand('select-all', target.contentDOM as unknown as EditableTarget)).toBe(true)
    expect(canRunEditCommand('paste', target.contentDOM as unknown as EditableTarget)).toBe(false)
    await expect(executeEditCommand('paste', target.contentDOM as unknown as EditableTarget)).rejects.toThrow('当前编辑操作不可用')
    expect(target.execute).not.toHaveBeenCalled()
  })

  it('注销后不再识别旧编辑器', () => {
    const target = adapter()
    const dispose = registerCodeMirrorEditAdapter(target)
    expect(findCodeMirrorEditAdapter(target.contentDOM)).toBe(target)
    dispose()
    expect(findCodeMirrorEditAdapter(target.contentDOM)).toBeNull()
  })
})
