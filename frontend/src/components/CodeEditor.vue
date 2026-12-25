/* CodeEditor：轻量外壳。SSR 与异步 chunk 加载期间提供转义预览/原生文本框，
 * 客户端就绪后再显示 CodeMirror，避免编辑器核心进入首屏入口包。 */
<template>
  <div class="code-editor" :class="{ 'is-readonly': readonly }">
    <CodeEditorClient
      v-if="mounted"
      v-show="clientReady"
      ref="client"
      :model-value="modelValue"
      :language="language"
      :readonly="readonly"
      :line-wrapping="lineWrapping"
      :aria-label="ariaLabel"
      :allow-add-to-chat="allowAddToChat"
      :chat-context="chatContext"
      @update:model-value="(value) => emit('update:modelValue', value)"
      @add-to-chat="(selection) => emit('add-to-chat', selection)"
      @ready="clientReady = true"
    />
    <pre v-if="!clientReady && readonly" class="code-editor-fallback" :aria-label="ariaLabel"><code>{{ modelValue }}</code></pre>
    <textarea
      v-else-if="!clientReady"
      class="code-editor-fallback code-editor-textarea"
      :value="modelValue"
      :aria-label="ariaLabel"
      spellcheck="false"
      @input="(event) => emit('update:modelValue', (event.currentTarget as HTMLTextAreaElement).value)"
    />
  </div>
</template>

<script setup lang="ts">
import { defineAsyncComponent, onMounted, ref } from 'vue'
import type { CodeEditorSelection } from '@/composables/codeEditorSelection'

const CodeEditorClient = defineAsyncComponent(() => import('./CodeEditorClient.vue'))

const props = withDefaults(defineProps<{
  modelValue: string
  language?: string
  readonly?: boolean
  lineWrapping?: boolean
  ariaLabel?: string
  allowAddToChat?: boolean
  chatContext?: string
}>(), {
  lineWrapping: true,
  allowAddToChat: false,
})
const emit = defineEmits<{
  (e: 'update:modelValue', value: string): void
  (e: 'add-to-chat', selection: CodeEditorSelection): void
}>()

const mounted = ref(false)
const clientReady = ref(false)
const client = ref<{ focus: () => void } | null>(null)

onMounted(() => { mounted.value = true })

defineExpose({ focus: () => client.value?.focus() })
</script>

<style scoped>
.code-editor {
  position: relative;
  width: 100%;
  height: 100%;
  min-height: 0;
  overflow: hidden;
  background: var(--w-color-surface-2);
  border: 0;
  border-radius: 0;
}
.code-editor-fallback {
  width: 100%;
  height: 100%;
  min-height: 0;
  margin: 0;
  padding: 0;
  overflow: auto;
  background: var(--w-color-surface-2);
  color: var(--w-color-text);
  font-family: var(--w-font-mono);
  font-size: var(--w-font-size-sm);
  line-height: var(--w-line-height);
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}
.code-editor-textarea {
  display: block;
  resize: none;
  border: 0;
  outline: none;
}
</style>
