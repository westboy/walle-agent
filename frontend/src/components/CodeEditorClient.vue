/* CodeMirror 6 懒加载客户端：仅编辑器实际挂载时进入浏览器 bundle。 */
<template>
  <div class="code-editor-client">
    <div ref="host" class="code-editor-host" />
    <CodeEditorContextMenu
      :open="menuOpen"
      :x="menuPosition.x"
      :y="menuPosition.y"
      :error="menuError"
      @add="onMenuAdd"
      @copy="onMenuCopy"
      @select-all="onMenuSelectAll"
      @close="closeMenu"
    />
  </div>
</template>

<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { StateEffect } from '@codemirror/state'
import { keymap } from '@codemirror/view'
import { searchKeymap } from '@codemirror/search'
import { redoDepth, undoDepth } from '@codemirror/commands'
import { executeCodeMirrorCommand, useCodeMirror, type CodeMirrorController } from '@/composables/useCodeMirror'
import { readCodeEditorSelection, type CodeEditorSelection } from '@/composables/codeEditorSelection'
import CodeEditorContextMenu from './CodeEditorContextMenu.vue'
import {
  registerCodeMirrorEditAdapter,
  notifyCodeMirrorEditStateChanged,
  type CodeMirrorEditAdapter,
} from '@/composables/codeMirrorEditBridge'

const props = defineProps<{
  modelValue: string
  language?: string
  readonly?: boolean
  lineWrapping?: boolean
  ariaLabel?: string
  allowAddToChat?: boolean
  chatContext?: string
}>()
const emit = defineEmits<{
  (e: 'update:modelValue', value: string): void
  (e: 'ready'): void
  (e: 'add-to-chat', selection: CodeEditorSelection): void
}>()

const host = ref<HTMLElement>()
let controller: CodeMirrorController | null = null
let unregisterAdapter: (() => void) | null = null
const menuOpen = ref(false)
const menuPosition = ref({ x: 0, y: 0 })
const menuSelection = ref<CodeEditorSelection | null>(null)
const menuError = ref('')

function applyReadOnlyFocus(readOnly: boolean | undefined): void {
  const content = controller?.view.contentDOM
  if (!readOnly || !content) return
  // EditorView.editable.of(false) 会移除 contenteditable；补回 tabindex 以支持只读复制和全选。
  content.tabIndex = 0
  content.setAttribute('contenteditable', 'false')
}

function closeMenu(): void {
  menuOpen.value = false
  menuSelection.value = null
  menuError.value = ''
}

function onContextMenu(event: MouseEvent): void {
  if (!props.allowAddToChat || !controller) return
  const selection = readCodeEditorSelection(controller.view.state)
  // 无选区时保留 WebView 原生菜单，避免缩小既有复制、打印等能力。
  if (!selection) return
  event.preventDefault()
  menuSelection.value = {
    ...selection,
    source: props.chatContext ?? '',
    language: props.language ?? '',
  }
  menuError.value = ''
  const coords = controller.view.coordsAtPos(controller.view.state.selection.main.from)
  const viewportWidth = document.documentElement.clientWidth || window.innerWidth
  const viewportHeight = document.documentElement.clientHeight || window.innerHeight
  const x = event.clientX || coords?.left || 8
  const y = event.clientY || coords?.top || 8
  menuPosition.value = {
    x: Math.max(8, Math.min(x, viewportWidth - 196 - 8)),
    y: Math.max(8, Math.min(y, viewportHeight - 132 - 8)),
  }
  menuOpen.value = true
}

function onMenuAdd(): void {
  const selection = menuSelection.value
  closeMenu()
  if (selection) emit('add-to-chat', selection)
}

async function onMenuCopy(): Promise<void> {
  if (!controller) return
  menuError.value = ''
  try {
    await executeCodeMirrorCommand(controller.view, 'copy')
    closeMenu()
  } catch (error) {
    menuError.value = error instanceof Error ? error.message : '复制失败，请使用键盘快捷键'
  }
}

function onMenuSelectAll(): void {
  closeMenu()
  if (controller) void executeCodeMirrorCommand(controller.view, 'select-all')
}

onMounted(() => {
  if (!host.value) return
  const current = useCodeMirror({
    parent: host.value,
    doc: props.modelValue,
    language: props.language,
    readOnly: props.readonly,
    lineWrapping: props.lineWrapping,
    ariaLabel: props.ariaLabel,
    onChange: (value) => emit('update:modelValue', value),
    onUpdate: notifyCodeMirrorEditStateChanged,
  })
  controller = current
  current.view.contentDOM.addEventListener('contextmenu', onContextMenu)
  // search() 只提供搜索状态与面板，快捷键由 searchKeymap 单独装配。
  current.view.dispatch({ effects: StateEffect.appendConfig.of(keymap.of(searchKeymap)) })
  applyReadOnlyFocus(props.readonly)
  const adapter: CodeMirrorEditAdapter = {
    contentDOM: current.view.contentDOM,
    get readOnly() { return current.view.state.readOnly },
    get hasSelection() { return current.view.state.selection.ranges.some((range) => !range.empty) },
    get canUndo() { return !current.view.state.readOnly && undoDepth(current.view.state) > 0 },
    get canRedo() { return !current.view.state.readOnly && redoDepth(current.view.state) > 0 },
    focus: () => current.focus(),
    execute: (command) => executeCodeMirrorCommand(current.view, command),
  }
  unregisterAdapter = registerCodeMirrorEditAdapter(adapter)
  emit('ready')
})

watch(() => props.modelValue, (value) => controller?.setDocument(value))
watch(() => props.language, (value) => { void controller?.setLanguage(value ?? '') })
watch(() => props.readonly, (value) => {
  controller?.setReadOnly(value ?? false)
  applyReadOnlyFocus(value)
})
watch(() => props.lineWrapping, (value) => controller?.setLineWrapping(value ?? true))

onBeforeUnmount(() => {
  if (controller) controller.view.contentDOM.removeEventListener('contextmenu', onContextMenu)
  closeMenu()
  unregisterAdapter?.()
  unregisterAdapter = null
  controller?.destroy()
  controller = null
})

defineExpose({ focus: () => controller?.focus() })
</script>

<style scoped>
.code-editor-client {
  width: 100%;
  height: 100%;
  min-height: 0;
  overflow: hidden;
}
.code-editor-host {
  width: 100%;
  height: 100%;
  min-height: 0;
  overflow: hidden;
}
</style>
