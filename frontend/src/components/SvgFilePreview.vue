<template>
  <div class="svg-preview">
    <p v-if="notice" class="svg-notice">已移除 SVG 中的脚本、事件、外部引用与嵌入内容。</p>
    <FileMediaPreview v-if="src" :src="src" :name="name" content-type="image/svg+xml" />
    <p v-else-if="error" class="svg-error" role="alert">{{ error }}</p>
    <p v-else class="svg-loading">正在准备安全预览…</p>
  </div>
</template>

<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { sanitizeSvgPreview } from '@/composables/svgPreview'
import FileMediaPreview from './FileMediaPreview.vue'

const props = defineProps<{ source: string; name: string }>()
const src = ref('')
const error = ref('')
const notice = ref(false)
let objectUrl = ''

function clearObjectUrl(): void {
  if (objectUrl) URL.revokeObjectURL(objectUrl)
  objectUrl = ''
}

function prepare(): void {
  clearObjectUrl()
  src.value = ''
  error.value = ''
  notice.value = false
  let result: ReturnType<typeof sanitizeSvgPreview>
  try {
    result = sanitizeSvgPreview(props.source)
  } catch {
    error.value = 'SVG 预览消毒失败'
    return
  }
  if (result.error) {
    error.value = result.error
    return
  }
  notice.value = result.removedUnsafe
  try {
    objectUrl = URL.createObjectURL(new Blob([result.markup], { type: 'image/svg+xml' }))
    src.value = objectUrl
  } catch {
    error.value = '无法创建 SVG 安全预览'
  }
}

onMounted(prepare)
watch(() => props.source, prepare)
onBeforeUnmount(clearObjectUrl)
</script>

<style scoped>
.svg-preview { display: flex; flex-direction: column; gap: var(--w-space-2); min-width: 0; }
.svg-notice, .svg-error, .svg-loading { margin: 0; font-size: var(--w-font-size-xs); line-height: var(--w-line-height); }
.svg-notice {
  margin: 0;
  padding: var(--w-space-2) var(--w-space-3);
  border: 1px solid color-mix(in srgb, var(--w-color-warning) 20%, var(--w-color-border));
  border-radius: var(--w-radius-sm);
  background: color-mix(in srgb, var(--w-color-warning) 7%, var(--w-color-surface));
  color: var(--w-color-warning-text);
  font-size: var(--w-font-size-xs);
  line-height: var(--w-line-height);
}
.svg-error { color: var(--w-color-danger-text); }
.svg-loading { color: var(--w-color-text-3); }
</style>
