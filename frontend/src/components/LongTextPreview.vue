<!-- LongTextPreview：长文本先显示预览，按需展开全文；参数、结果与错误共用。 -->
<template>
  <div class="long-text-preview">
    <pre tabindex="0">{{ expanded ? text : preview.preview }}</pre>
    <button
      v-if="preview.truncated"
      type="button"
      class="long-text-toggle"
      :aria-expanded="expanded"
      @click="expanded = !expanded"
    >
      {{ expanded ? '收起' : `展开全部（${measure}）` }}
    </button>
  </div>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { longTextPreview } from '@/composables/longText'

const props = defineProps<{ text: string }>()
const expanded = ref(false)
const preview = computed(() => longTextPreview(props.text))
// 行数优先；单行超长文本没有行可数，改用字符数说明展开后的量级。
const measure = computed(() => preview.value.lines > 1 ? `${preview.value.lines} 行` : `${preview.value.chars} 字符`)
</script>

<style scoped>
.long-text-preview { min-width: 0; }
.long-text-preview pre {
  max-height: 240px;
  margin: 0;
  overflow: auto;
  padding: var(--w-space-1);
  font: inherit;
  font-family: var(--w-font-mono);
  white-space: pre;
}
.long-text-toggle {
  min-height: 24px;
  margin-top: var(--w-space-1);
  padding: var(--w-space-1) 0;
  border: 0;
  border-radius: var(--w-radius-sm);
  background: transparent;
  color: var(--w-color-link);
  font: inherit;
  text-align: left;
  cursor: pointer;
}
.long-text-toggle:focus-visible { outline: 1px solid var(--w-color-primary); outline-offset: -1px; }
</style>
