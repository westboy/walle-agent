<template>
  <section ref="rootEl" class="thinking-disclosure">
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
      <div class="thinking-body" :class="{ 'has-bottom-fade': showBottomFade }">
        <pre ref="contentEl" tabindex="0" @scroll="onScroll">{{ displayText }}</pre>
      </div>
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref, useId, watch } from 'vue'
import { messageAtBottom } from '@/composables/messageScroll'
import { createScrollTail } from '@/composables/scrollTail'
import { normalizeThinkingText } from '@/composables/thinkingText'
import Icon from './Icon.vue'

const props = defineProps<{
  text: string
  running?: boolean
}>()
const panelId = useId()
const expanded = ref(false)
const rootEl = ref<HTMLElement>()
const contentEl = ref<HTMLElement>()
const limit = 6_000
const truncated = computed(() => !!props.running && props.text.length > limit)
const displayText = computed(() => {
  const text = truncated.value ? props.text.slice(-limit) : props.text
  // 模型推理常带行首空白；展示时统一左对齐，同时保留换行和行内空格。
  return normalizeThinkingText(text)
})
const scrollTail = createScrollTail()
const showBottomFade = ref(false)
let resizeObserver: ResizeObserver | undefined

function scrollToLatest(): void {
  const el = contentEl.value
  if (!el) return
  const top = scrollTail.targetScrollTop(el.scrollHeight)
  if (top !== undefined) el.scrollTop = top
}

// 固定高度内下方仍有内容时才显示底部遮罩，滚到底部即收起，避免遮住最后一行。
function updateBottomFade(): void {
  const el = contentEl.value
  if (!el) {
    showBottomFade.value = false
    return
  }
  const overflow = el.scrollHeight > el.clientHeight + 2
  showBottomFade.value = overflow && !messageAtBottom(el.scrollTop, el.clientHeight, el.scrollHeight)
}

function onScroll(): void {
  const el = contentEl.value
  if (!el) return
  scrollTail.sync(el.scrollTop, el.clientHeight, el.scrollHeight)
  updateBottomFade()
}

// 展开时把思考块尾部滚入执行块视野；块内正文的固定高度由自己的滚动条承担。
function revealInBlock(): void {
  const container = rootEl.value?.closest<HTMLElement>('.execution-block-scroll')
  const content = contentEl.value
  if (!container || !content) return
  const overflow = content.getBoundingClientRect().bottom - container.getBoundingClientRect().bottom
  if (overflow > 0) container.scrollTop += overflow
}

// 列宽变化会改变换行后的内容高度，需要重新判定遮罩是否还需要。
function observeContent(): void {
  resizeObserver?.disconnect()
  resizeObserver = undefined
  const el = contentEl.value
  if (!el || typeof ResizeObserver === 'undefined') return
  resizeObserver = new ResizeObserver(() => updateBottomFade())
  resizeObserver.observe(el)
}

// 展开和流式思考增长时停在最新内容；用户上翻后不再拉回，滚回底部再恢复。
watch(expanded, (value) => {
  if (!value) {
    showBottomFade.value = false
    observeContent()
    return
  }
  scrollTail.reset()
  scrollToLatest()
  updateBottomFade()
  revealInBlock()
  observeContent()
}, { flush: 'post' })

watch(displayText, () => {
  if (!expanded.value) return
  scrollToLatest()
  updateBottomFade()
}, { flush: 'post' })

onBeforeUnmount(() => resizeObserver?.disconnect())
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
.thinking-body { position: relative; }
.thinking-body pre {
  max-height: 240px;
  margin: 0;
  overflow: auto;
  color: var(--w-color-text-2);
  font-family: var(--w-font-family);
  font-size: var(--w-font-size);
  line-height: 1.6;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}
/* 底部渐隐遮罩：右侧让出滚动条宽度，避免盖住滚动条 */
.thinking-body::after {
  content: '';
  position: absolute;
  left: 0;
  right: var(--w-scrollbar-size);
  bottom: 0;
  height: 32px;
  pointer-events: none;
  background: linear-gradient(to bottom, transparent, var(--w-chat-bg));
  opacity: 0;
}
.thinking-body.has-bottom-fade::after { opacity: 1; }
.thinking-note { margin: 0 0 var(--w-space-1); color: var(--w-color-text-2); font-size: var(--w-font-size-sm); }
</style>
