/* CodeMirror 6 懒加载客户端：仅编辑器实际挂载时进入浏览器 bundle。 */
<template>
  <div ref="host" class="code-editor-client" />
</template>

<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { StateEffect } from '@codemirror/state'
import { keymap } from '@codemirror/view'
import { searchKeymap } from '@codemirror/search'
import { redoDepth, undoDepth } from '@codemirror/commands'
import { executeCodeMirrorCommand, useCodeMirror, type CodeMirrorController } from '@/composables/useCodeMirror'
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
}>()
const emit = defineEmits<{
  (e: 'update:modelValue', value: string): void
  (e: 'ready'): void
}>()

const host = ref<HTMLElement>()
let controller: CodeMirrorController | null = null
let unregisterAdapter: (() => void) | null = null

function applyReadOnlyFocus(readOnly: boolean | undefined): void {
  const content = controller?.view.contentDOM
  if (!readOnly || !content) return
  // EditorView.editable.of(false) 会移除 contenteditable；补回 tabindex 以支持只读复制和全选。
  content.tabIndex = 0
  content.setAttribute('contenteditable', 'false')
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
</style>
