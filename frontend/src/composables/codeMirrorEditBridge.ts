/* CodeMirror 编辑菜单桥：只保存结构化适配器，不导入 CodeMirror 运行时。
 * 应用菜单因此可保持首屏轻量，编辑器命令仍统一走 EditorView 事务。 */
import type { EditCommand } from './useEditMenu'

export interface CodeMirrorEditAdapter {
  contentDOM: HTMLElement
  readOnly: boolean
  hasSelection: boolean
  canUndo: boolean
  canRedo: boolean
  focus: () => void
  execute: (command: EditCommand) => void | Promise<void>
}

const adapters = new WeakMap<HTMLElement, CodeMirrorEditAdapter>()
const listeners = new Set<() => void>()
let activeAdapter: CodeMirrorEditAdapter | null = null

function notifyEditStateChanged(): void {
  for (const listener of listeners) listener()
}

/** 只读编辑器可能不取得 DOM 焦点，记住最近指针或键盘交互的目标。 */
export function getActiveCodeMirrorEditAdapter(): CodeMirrorEditAdapter | null {
  return activeAdapter
}

/** 编辑器更新选区、历史或只读状态后调用，供应用菜单刷新可用性。 */
export function notifyCodeMirrorEditStateChanged(): void {
  notifyEditStateChanged()
}

export function subscribeCodeMirrorEditState(listener: () => void): () => void {
  listeners.add(listener)
  return () => listeners.delete(listener)
}

export function registerCodeMirrorEditAdapter(adapter: CodeMirrorEditAdapter): () => void {
  adapters.set(adapter.contentDOM, adapter)
  const onFocus = (): void => {
    activeAdapter = adapter
    notifyEditStateChanged()
  }
  const onPointerDown = (): void => {
    activeAdapter = adapter
    notifyEditStateChanged()
  }
  const onBlur = (event: FocusEvent): void => {
    if (activeAdapter === adapter && !adapter.contentDOM.contains(event.relatedTarget as Node | null)) {
      activeAdapter = null
    }
    notifyEditStateChanged()
  }
  adapter.contentDOM.addEventListener('focus', onFocus)
  adapter.contentDOM.addEventListener('pointerdown', onPointerDown)
  adapter.contentDOM.addEventListener('blur', onBlur)
  notifyEditStateChanged()
  return () => {
    adapter.contentDOM.removeEventListener('focus', onFocus)
    adapter.contentDOM.removeEventListener('pointerdown', onPointerDown)
    adapter.contentDOM.removeEventListener('blur', onBlur)
    if (adapters.get(adapter.contentDOM) === adapter) adapters.delete(adapter.contentDOM)
    if (activeAdapter === adapter) activeAdapter = null
    notifyEditStateChanged()
  }
}

/** 从 contentDOM 或其内部行节点定位适配器，兼容鼠标与键盘焦点。 */
export function findCodeMirrorEditAdapter(value: unknown): CodeMirrorEditAdapter | null {
  if (!value || typeof value !== 'object') return null
  let node = value as Node | null
  while (node) {
    if (node.nodeType === 1) {
      const adapter = adapters.get(node as HTMLElement)
      if (adapter) return adapter
    }
    node = node.parentNode
  }
  return null
}

export function resolveCodeMirrorEditAdapter(active: unknown, fallback: unknown): CodeMirrorEditAdapter | null {
  return findCodeMirrorEditAdapter(active) ?? findCodeMirrorEditAdapter(fallback)
}

export function canRunCodeMirrorEditCommand(command: EditCommand, adapter: CodeMirrorEditAdapter | null): boolean {
  if (!adapter) return false
  if (adapter.readOnly && command !== 'copy' && command !== 'select-all') return false
  if (command === 'undo') return adapter.canUndo
  if (command === 'redo') return adapter.canRedo
  if ((command === 'cut' || command === 'copy') && !adapter.hasSelection) return false
  return true
}
