<template>
  <section class="thinking-disclosure">
    <button
      type="button"
      class="thinking-trigger"
      :aria-expanded="expanded"
      :aria-controls="panelId"
      @click="expanded = !expanded"
    >
      <Icon name="brain" class="thinking-icon" />
      <span class="thinking-title">思考</span>
      <Icon :name="expanded ? 'chevron-down' : 'chevron-right'" class="thinking-chevron" />
    </button>
    <div v-if="expanded" :id="panelId" class="thinking-content">
      <p v-if="truncated" class="thinking-note">流式显示最新片段，执行结束后可查看完整思考记录。</p>
      <pre ref="contentEl" tabindex="0" @scroll="onScroll">{{ displayText }}</pre>
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed, ref, useId, watch } from 'vue'
import { normalizeThinkingText } from '@/composables/thinkingText'
import { createScrollTail } from '@/composables/scrollTail'
import Icon from './Icon.vue'

const props = defineProps<{
  text: string
  running?: boolean
}>()
const panelId = useId()
const expanded = ref(false)
const limit = 6_000
const truncated = computed(() => !!props.running && props.text.length > limit)
const displayText = computed(() => {
  const text = truncated.value ? props.text.slice(-limit) : props.text
  // 模型推理常带行首空白；展示时统一左对齐，同时保留换行和行内空格。
  return normalizeThinkingText(text)
})
const contentEl = ref<HTMLElement>()
const scrollTail = createScrollTail()

function scrollToLatest(): void {
  const el = contentEl.value
  if (!el) return
  const top = scrollTail.targetScrollTop(el.scrollHeight)
  if (top !== undefined) el.scrollTop = top
}

function onScroll(): void {
  const el = contentEl.value
  if (el) scrollTail.sync(el.scrollTop, el.clientHeight, el.scrollHeight)
}

// 展开和流式思考增长时停在最新内容；用户上翻后不再拉回，滚回底部再恢复。
watch(expanded, (value) => {
  if (!value) return
  scrollTail.reset()
  scrollToLatest()
}, { flush: 'post' })

watch(displayText, () => {
  if (expanded.value) scrollToLatest()
}, { flush: 'post' })
</script>

<style scoped>
.thinking-disclosure { min-width: 0; }
.thinking-trigger {
  display: flex;
  align-items: center;
  gap: var(--w-space-2);
  width: 100%;
  min-height: 32px;
  padding: var(--w-space-1) 0;
  border: 0;
  border-radius: var(--w-radius-sm);
  background: transparent;
  color: var(--w-color-text-2);
  font: inherit;
  text-align: left;
  cursor: pointer;
}
.thinking-trigger:focus-visible { outline: 1px solid var(--w-color-primary); outline-offset: 2px; }
.thinking-icon { flex-shrink: 0; font-size: 16px; }
.thinking-title { font-size: var(--w-font-size); font-weight: 500; }
.thinking-chevron { margin-left: auto; flex-shrink: 0; font-size: 14px; }
.thinking-content { margin: var(--w-space-1) 0 var(--w-space-2) 24px; }
.thinking-content pre {
  max-height: 240px;
  margin: 0;
  overflow: auto;
  max-width: 75ch;
  color: var(--w-color-text-2);
  font-family: var(--w-font-family);
  font-size: var(--w-font-size);
  line-height: 1.6;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}
.thinking-note { margin: 0 0 var(--w-space-1); color: var(--w-color-text-2); font-size: var(--w-font-size-sm); }
</style>
